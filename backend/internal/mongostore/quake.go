package mongostore

import (
	"context"
	"errors"
	"math"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"awasgempa/backend/internal/quake"
)

// List returns up to limit earthquakes ordered datetime DESC, event_id DESC,
// continuing strictly after key when given. The limit is the real DB limit;
// callers wanting a "has more" probe pass limit+1.
func (s *Store) List(ctx context.Context, f quake.Filter, after *quake.PageKey, limit int) ([]quake.Earthquake, error) {
	if limit < 1 {
		return nil, errors.New("mongostore: limit must be positive")
	}
	flt, err := buildFilter(f)
	if err != nil {
		return nil, err
	}
	conds := []bson.D{flt}
	if len(flt) == 0 {
		conds = nil
	}
	if after != nil {
		t := after.Datetime.UTC().Truncate(1e6) // BSON dates are milliseconds
		conds = append(conds, bson.D{{Key: "$or", Value: bson.A{
			bson.D{{Key: "datetime", Value: bson.D{{Key: "$lt", Value: t}}}},
			bson.D{
				{Key: "datetime", Value: t},
				{Key: "event_id", Value: bson.D{{Key: "$lt", Value: after.EventID}}},
			},
		}}})
	}
	opts := options.Find().
		SetCollation(simpleCollation()).
		SetSort(bson.D{{Key: "datetime", Value: -1}, {Key: "event_id", Value: -1}}).
		SetLimit(int64(limit)).
		SetProjection(publicProjection)
	cur, err := s.eq.Find(ctx, andOf(conds), opts)
	if err != nil {
		return nil, mapErr(err)
	}
	defer cur.Close(ctx)

	out := make([]quake.Earthquake, 0, min(limit, 256))
	for cur.Next(ctx) {
		var d storedDoc
		if err := bson.Unmarshal(cur.Current, &d); err != nil {
			return nil, invalidDoc("undecodable document")
		}
		e, err := d.toEarthquake()
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	if err := cur.Err(); err != nil {
		return nil, mapErr(err)
	}
	return out, nil
}

// ByID returns the document with exactly this event_id.
func (s *Store) ByID(ctx context.Context, id string) (quake.Earthquake, error) {
	var zero quake.Earthquake
	if !quake.ValidEventID(id) {
		return zero, quake.ErrNotFound
	}
	res := s.eq.FindOne(ctx, bson.D{{Key: "event_id", Value: id}},
		options.FindOne().SetCollation(simpleCollation()).SetProjection(publicProjection))
	var raw bson.Raw
	if err := res.Decode(&raw); err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return zero, quake.ErrNotFound
		}
		return zero, mapErr(err)
	}
	var d storedDoc
	if err := bson.Unmarshal(raw, &d); err != nil {
		return zero, invalidDoc("undecodable document")
	}
	return d.toEarthquake()
}

// Nearby runs $geoNear first (spherical, key "location", meters), then sorts
// by raw distance and event_id so equal distances are deterministic, limits,
// and only afterwards rounds the distance to integer meters.
func (s *Store) Nearby(ctx context.Context, f quake.Filter, p quake.Point, maxMeters float64, limit int) ([]quake.DistanceEvent, error) {
	if limit < 1 {
		return nil, errors.New("mongostore: limit must be positive")
	}
	if !finite(maxMeters) || maxMeters <= 0 {
		return nil, errors.New("mongostore: radius must be positive")
	}
	if !finite(p.Coordinates[0]) || !finite(p.Coordinates[1]) {
		return nil, errors.New("mongostore: invalid search point")
	}
	flt, err := buildFilter(f)
	if err != nil {
		return nil, err
	}
	project := bson.D{{Key: "distance_m_raw", Value: 1}}
	for _, e := range publicProjection {
		project = append(project, e)
	}
	pipeline := mongo.Pipeline{
		{{Key: "$geoNear", Value: bson.D{
			{Key: "near", Value: bson.D{
				{Key: "type", Value: "Point"},
				{Key: "coordinates", Value: bson.A{p.Coordinates[0], p.Coordinates[1]}},
			}},
			{Key: "distanceField", Value: "distance_m_raw"},
			{Key: "maxDistance", Value: maxMeters},
			{Key: "spherical", Value: true},
			{Key: "key", Value: "location"},
			{Key: "query", Value: flt},
		}}},
		{{Key: "$sort", Value: bson.D{{Key: "distance_m_raw", Value: 1}, {Key: "event_id", Value: 1}}}},
		{{Key: "$limit", Value: int64(limit)}},
		{{Key: "$project", Value: project}},
	}
	cur, err := s.eq.Aggregate(ctx, pipeline, options.Aggregate().SetCollation(simpleCollation()))
	if err != nil {
		return nil, mapErr(err)
	}
	defer cur.Close(ctx)

	out := make([]quake.DistanceEvent, 0, min(limit, 128))
	for cur.Next(ctx) {
		var d nearDoc
		if err := bson.Unmarshal(cur.Current, &d); err != nil {
			return nil, invalidDoc("undecodable document")
		}
		e, err := d.Doc.toEarthquake()
		if err != nil {
			return nil, err
		}
		if d.Dist == nil || !finite(*d.Dist) || *d.Dist < 0 {
			return nil, invalidDoc("distance")
		}
		out = append(out, quake.DistanceEvent{Earthquake: e, DistanceM: int64(math.Round(*d.Dist))})
	}
	if err := cur.Err(); err != nil {
		return nil, mapErr(err)
	}
	return out, nil
}
