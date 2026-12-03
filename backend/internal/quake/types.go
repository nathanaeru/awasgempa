// Package quake holds the storage-independent domain model, query parsing,
// cursor binding and the Store contract for the public earthquake API.
// It depends on the standard library only.
package quake

import (
	"encoding/json"
	"math"
	"time"
	_ "time/tzdata" // embed the IANA database so Asia/Jakarta never depends on the host
)

// Jakarta is the analytics time zone (Asia/Jakarta, WIB, UTC+7, no DST).
var Jakarta = loadJakarta()

func loadJakarta() *time.Location {
	loc, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		return time.FixedZone("WIB", 7*60*60)
	}
	return loc
}

// Point is a GeoJSON point; Coordinates are [longitude, latitude].
type Point struct {
	Type        string     `json:"type"`
	Coordinates [2]float64 `json:"coordinates"`
}

// Geometry is a trusted GeoJSON Polygon ([][][]float64) or MultiPolygon
// ([][][][]float64) held in Coordinates.
type Geometry struct {
	Type        string `json:"type" bson:"type"`
	Coordinates any    `json:"coordinates" bson:"coordinates"`
}

// Earthquake is the public catalogue record.
type Earthquake struct {
	EventID    string
	Datetime   time.Time
	Magnitude  float64
	DepthKM    float64
	Region     string
	SourceNote *string
	Location   Point
}

// DistanceEvent is an Earthquake with its surface distance in whole meters.
type DistanceEvent struct {
	Earthquake
	DistanceM int64
}

type earthquakeJSON struct {
	EventID    string  `json:"event_id"`
	Datetime   string  `json:"datetime"`
	Magnitude  float64 `json:"magnitude"`
	DepthKM    float64 `json:"depth_km"`
	Region     string  `json:"region"`
	SourceNote *string `json:"source_note"`
	Location   Point   `json:"location"`
}

type distanceJSON struct {
	earthquakeJSON
	DistanceM int64 `json:"distance_m"`
}

func (e Earthquake) dto() earthquakeJSON {
	return earthquakeJSON{
		EventID:    e.EventID,
		Datetime:   MillisUTC(e.Datetime),
		Magnitude:  e.Magnitude,
		DepthKM:    e.DepthKM,
		Region:     e.Region,
		SourceNote: e.SourceNote,
		Location:   e.Location,
	}
}

// MarshalJSON renders the public DTO with a UTC millisecond timestamp.
func (e Earthquake) MarshalJSON() ([]byte, error) { return json.Marshal(e.dto()) }

// MarshalJSON renders the DTO plus distance_m. It is defined explicitly
// because the embedded Earthquake's method would otherwise be promoted and
// drop distance_m.
func (d DistanceEvent) MarshalJSON() ([]byte, error) {
	return json.Marshal(distanceJSON{earthquakeJSON: d.Earthquake.dto(), DistanceM: d.DistanceM})
}

// Validate reports ErrInvalidCatalogue when a stored row breaks the public
// contract: finite magnitude in [-3,10], finite non-negative depth, valid
// event ID, valid Point within lon/lat range.
func (e Earthquake) Validate() error {
	if !ValidEventID(e.EventID) {
		return ErrInvalidCatalogue
	}
	if e.Datetime.IsZero() {
		return ErrInvalidCatalogue
	}
	if !finite(e.Magnitude) || e.Magnitude < MagnitudeFloor || e.Magnitude > MagnitudeCeil {
		return ErrInvalidCatalogue
	}
	if !finite(e.DepthKM) || e.DepthKM < 0 {
		return ErrInvalidCatalogue
	}
	if e.Location.Type != "Point" {
		return ErrInvalidCatalogue
	}
	lon, lat := e.Location.Coordinates[0], e.Location.Coordinates[1]
	if !finite(lon) || !finite(lat) || lon < -180 || lon > 180 || lat < -90 || lat > 90 {
		return ErrInvalidCatalogue
	}
	return nil
}

// Filter is the typed, validated query shared by list, nearby and analytics.
// Window is half-open [From, To).
type Filter struct {
	From, To                   time.Time
	MinMagnitude, MaxMagnitude *float64
	BBox                       *[4]float64 // west, south, east, north (inclusive)
	RegionID, RegionVersion    string
	Geometry                   *Geometry // attached by the handler from the registry
}

// PageKey is the keyset position of the last item on a page. Hash is the
// filter digest carried by a decoded cursor; compare with ValidateCursor.
type PageKey struct {
	Datetime time.Time
	EventID  string
	Hash     string
}

// Summary is the aggregate over a Filter. Pointers encode as null.
type Summary struct {
	Count            int64
	AverageMagnitude *float64
	MaxMagnitude     *float64
	LatestEventAt    *time.Time
}

// MarshalJSON rounds the average to 2 decimals and renders latest_event_at as
// UTC milliseconds.
func (s Summary) MarshalJSON() ([]byte, error) {
	var latest *string
	if s.LatestEventAt != nil {
		v := MillisUTC(*s.LatestEventAt)
		latest = &v
	}
	return json.Marshal(struct {
		Count   int64    `json:"count"`
		Average *float64 `json:"average_magnitude"`
		Max     *float64 `json:"max_magnitude"`
		Latest  *string  `json:"latest_event_at"`
	}{s.Count, roundPtr(s.AverageMagnitude), s.MaxMagnitude, latest})
}

// Bucket is one WIB calendar bucket.
type Bucket struct {
	Start            time.Time
	Count            int64
	AverageMagnitude *float64
	MaxMagnitude     *float64
}

// MarshalJSON renders bucket_start in Asia/Jakarta (+07:00) and rounds the average.
func (b Bucket) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Start   string   `json:"bucket_start"`
		Count   int64    `json:"count"`
		Average *float64 `json:"average_magnitude"`
		Max     *float64 `json:"max_magnitude"`
	}{b.Start.In(Jakarta).Format(time.RFC3339), b.Count, roundPtr(b.AverageMagnitude), b.MaxMagnitude})
}

// Round2 rounds half away from zero to two decimals.
func Round2(v float64) float64 { return math.Round(v*100) / 100 }

func roundPtr(p *float64) *float64 {
	if p == nil {
		return nil
	}
	v := Round2(*p)
	return &v
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

// MillisUTC formats t as UTC with exactly three fractional digits
// ("2006-01-02T15:04:05.000Z"), truncating finer precision.
func MillisUTC(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}
