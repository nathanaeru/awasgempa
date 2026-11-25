// Package mongostore implements quake.Store on MongoDB (standalone, driver v2)
// together with the explicit schema migration and readiness probe.
//
// It never exposes driver errors: every failure is mapped to one of the quake
// sentinels (ErrNotFound, ErrUnavailable, ErrTimeout, ErrInvalidCatalogue) or
// to context.Canceled when the caller cancelled.
package mongostore

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"go.mongodb.org/mongo-driver/v2/x/mongo/driver/topology"

	"awasgempa/backend/internal/quake"
)

const (
	earthquakesColl = "earthquakes"
	schemaColl      = "backend_schema"
	schemaID        = "v1"
	schemaVersion   = int32(1)
	timeIDIndexName = "quake_time_id_v1"
	analyticsTZ     = "Asia/Jakarta"
)

// Store reads the legacy earthquakes collection. The zero value is unusable;
// build it with New.
type Store struct {
	db *mongo.Database
	eq *mongo.Collection
}

var _ quake.Store = (*Store)(nil)

// New wraps an already connected database handle.
func New(db *mongo.Database) *Store {
	return &Store{db: db, eq: db.Collection(earthquakesColl)}
}

// simple (binary) collation is requested explicitly on every read so a
// collection default can never change ordering or index usage.
func simpleCollation() *options.Collation { return &options.Collation{Locale: "simple"} }

// mapErr converts a driver or context error into a sanitized sentinel.
func mapErr(err error) error {
	var unavailable topology.ServerSelectionError
	switch {
	case err == nil:
		return nil
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.As(err, &unavailable), mongo.IsNetworkError(err):
		return quake.ErrUnavailable
	case errors.Is(err, context.DeadlineExceeded), mongo.IsTimeout(err):
		return quake.ErrTimeout
	}
	var se mongo.ServerError
	if errors.As(err, &se) && (se.HasErrorCode(50) || se.HasErrorCode(262)) {
		return quake.ErrTimeout
	}
	return quake.ErrUnavailable
}

func invalidDoc(reason string) error {
	return fmt.Errorf("%w: %s", quake.ErrInvalidCatalogue, reason)
}

// storedDoc mirrors the legacy BSON shape with pointers so a missing field is
// distinguishable from a zero value.
type storedDoc struct {
	EventID   string     `bson:"event_id"`
	Datetime  *time.Time `bson:"datetime"`
	Magnitude *float64   `bson:"magnitude"`
	DepthKM   *float64   `bson:"depth_km"`
	Region    any        `bson:"region"`
	Potential any        `bson:"potential"`
	Location  *struct {
		Type        string    `bson:"type"`
		Coordinates []float64 `bson:"coordinates"`
	} `bson:"location"`
}

type nearDoc struct {
	Doc  storedDoc `bson:",inline"`
	Dist *float64  `bson:"distance_m_raw"`
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

func (d storedDoc) toEarthquake() (quake.Earthquake, error) {
	var zero quake.Earthquake
	if !quake.ValidEventID(d.EventID) {
		return zero, invalidDoc("event_id")
	}
	if d.Datetime == nil || d.Datetime.IsZero() {
		return zero, invalidDoc("datetime")
	}
	if d.Magnitude == nil || !finite(*d.Magnitude) || *d.Magnitude < -3 || *d.Magnitude > 10 {
		return zero, invalidDoc("magnitude")
	}
	if d.DepthKM == nil || !finite(*d.DepthKM) || *d.DepthKM < 0 {
		return zero, invalidDoc("depth_km")
	}
	region := ""
	switch v := d.Region.(type) {
	case nil:
	case string:
		region = v
	default:
		return zero, invalidDoc("region")
	}
	var note *string
	switch v := d.Potential.(type) {
	case nil:
	case string:
		if strings.TrimSpace(v) != "" {
			s := v
			note = &s
		}
	default:
		return zero, invalidDoc("potential")
	}
	if d.Location == nil || d.Location.Type != "Point" || len(d.Location.Coordinates) != 2 {
		return zero, invalidDoc("location")
	}
	lon, lat := d.Location.Coordinates[0], d.Location.Coordinates[1]
	if !finite(lon) || !finite(lat) || lon < -180 || lon > 180 || lat < -90 || lat > 90 {
		return zero, invalidDoc("location")
	}
	return quake.Earthquake{
		EventID:    d.EventID,
		Datetime:   d.Datetime.UTC(),
		Magnitude:  *d.Magnitude,
		DepthKM:    *d.DepthKM,
		Region:     region,
		SourceNote: note,
		Location:   quake.Point{Type: "Point", Coordinates: [2]float64{lon, lat}},
	}, nil
}

var publicProjection = bson.D{
	{Key: "_id", Value: 0},
	{Key: "event_id", Value: 1},
	{Key: "datetime", Value: 1},
	{Key: "magnitude", Value: 1},
	{Key: "depth_km", Value: 1},
	{Key: "region", Value: 1},
	{Key: "potential", Value: 1},
	{Key: "location", Value: 1},
}

// buildFilter converts the typed filter into a BSON query. No user-supplied
// JSON is ever spliced: every value is a typed Go value.
func buildFilter(f quake.Filter) (bson.D, error) {
	var conds []bson.D
	if !f.From.IsZero() || !f.To.IsZero() {
		rng := bson.D{}
		if !f.From.IsZero() {
			rng = append(rng, bson.E{Key: "$gte", Value: f.From.UTC()})
		}
		if !f.To.IsZero() {
			rng = append(rng, bson.E{Key: "$lt", Value: f.To.UTC()})
		}
		conds = append(conds, bson.D{{Key: "datetime", Value: rng}})
	}
	if f.MinMagnitude != nil || f.MaxMagnitude != nil {
		rng := bson.D{}
		if f.MinMagnitude != nil {
			rng = append(rng, bson.E{Key: "$gte", Value: *f.MinMagnitude})
		}
		if f.MaxMagnitude != nil {
			rng = append(rng, bson.E{Key: "$lte", Value: *f.MaxMagnitude})
		}
		conds = append(conds, bson.D{{Key: "magnitude", Value: rng}})
	}
	if f.BBox != nil {
		b := *f.BBox // west, south, east, north (inclusive numeric ranges)
		conds = append(conds, bson.D{
			{Key: "location.coordinates.0", Value: bson.D{{Key: "$gte", Value: b[0]}, {Key: "$lte", Value: b[2]}}},
			{Key: "location.coordinates.1", Value: bson.D{{Key: "$gte", Value: b[1]}, {Key: "$lte", Value: b[3]}}},
		})
	}
	if f.RegionID != "" || f.Geometry != nil {
		g := f.Geometry
		if g == nil || (g.Type != "Polygon" && g.Type != "MultiPolygon") || g.Coordinates == nil {
			return nil, errors.New("mongostore: region filter requires trusted Polygon/MultiPolygon geometry")
		}
		conds = append(conds, bson.D{{Key: "location", Value: bson.D{
			{Key: "$geoWithin", Value: bson.D{{Key: "$geometry", Value: bson.D{
				{Key: "type", Value: g.Type},
				{Key: "coordinates", Value: g.Coordinates},
			}}}},
		}}})
	}
	return andOf(conds), nil
}

func andOf(conds []bson.D) bson.D {
	switch len(conds) {
	case 0:
		return bson.D{}
	case 1:
		return conds[0]
	}
	arr := make(bson.A, len(conds))
	for i, c := range conds {
		arr[i] = c
	}
	return bson.D{{Key: "$and", Value: arr}}
}
