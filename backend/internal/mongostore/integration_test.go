//go:build integration

package mongostore

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"awasgempa/backend/internal/quake"
)

var (
	fixFrom = time.Date(2025, 12, 31, 17, 0, 0, 0, time.UTC)
	fixTo   = time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)
)

func ctxT(t *testing.T) context.Context {
	t.Helper()
	c, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	return c
}

// newDB returns an isolated eqtest_* database, dropped on cleanup. The test
// fails (never skips) when AWG_TEST_MONGO_URI is unset.
func newDB(t *testing.T) *mongo.Database {
	t.Helper()
	uri := os.Getenv("AWG_TEST_MONGO_URI")
	if uri == "" {
		t.Fatal("AWG_TEST_MONGO_URI is required for integration tests")
	}
	client, err := mongo.Connect(options.Client().ApplyURI(uri).SetServerSelectionTimeout(10 * time.Second))
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatal(err)
	}
	name := "eqtest_" + hex.EncodeToString(b[:])
	if !strings.HasPrefix(name, "eqtest_") || len(name) < 10 {
		t.Fatalf("unsafe database name %q", name)
	}
	db := client.Database(name)
	t.Cleanup(func() {
		c, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = db.Drop(c)
		_ = client.Disconnect(c)
	})
	return db
}

func fx(id string, dt time.Time, mag float64, lon, lat float64, note any) bson.D {
	d := bson.D{
		{Key: "event_id", Value: id},
		{Key: "datetime", Value: dt},
		{Key: "magnitude", Value: mag},
		{Key: "depth_km", Value: 10},
		{Key: "region", Value: "Fixture region"},
	}
	if note != nil {
		d = append(d, bson.E{Key: "potential", Value: note})
	}
	return append(d,
		bson.E{Key: "location", Value: bson.D{{Key: "type", Value: "Point"}, {Key: "coordinates", Value: bson.A{lon, lat}}}},
		bson.E{Key: "created_at", Value: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)},
	)
}

func fixtures() []any {
	return []any{
		fx("demo-before", time.Date(2025, 12, 31, 16, 59, 59, 999e6, time.UTC), 3.2, 106.82, -6.18, nil),
		fx("demo-a", time.Date(2025, 12, 31, 17, 0, 0, 0, time.UTC), 4, 106.82, -6.18, nil),
		fx("demo-b", time.Date(2025, 12, 31, 17, 0, 0, 0, time.UTC), 5, 106.85, -6.18, "Dirasakan (MMI) II"),
		fx("demo-c", time.Date(2026, 1, 1, 17, 0, 0, 0, time.UTC), 6, 110.00, -7.00, "   "),
		fx("demo-d", time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC), 7, 106.82, -6.18, nil),
	}
}

// seeded returns a migrated store with the synthetic fixture rows.
func seeded(t *testing.T) (*Store, *mongo.Database) {
	t.Helper()
	db := newDB(t)
	s := New(db)
	ctx := ctxT(t)
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if _, err := db.Collection(earthquakesColl).InsertMany(ctx, fixtures()); err != nil {
		t.Fatalf("seed: %v", err)
	}
	return s, db
}

func window() quake.Filter { return quake.Filter{From: fixFrom, To: fixTo} }

func ids(es []quake.Earthquake) []string {
	out := []string{}
	for _, e := range es {
		out = append(out, e.EventID)
	}
	return out
}

func nearIDs(es []quake.DistanceEvent) []string {
	out := []string{}
	for _, e := range es {
		out = append(out, e.EventID)
	}
	return out
}

func indexNames(t *testing.T, db *mongo.Database) []string {
	t.Helper()
	cur, err := db.Collection(earthquakesColl).Indexes().List(ctxT(t))
	if err != nil {
		t.Fatal(err)
	}
	var infos []indexInfo
	if err := cur.All(ctxT(t), &infos); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, i := range infos {
		names = append(names, i.Name)
	}
	sort.Strings(names)
	return names
}

func count(t *testing.T, db *mongo.Database, coll string) int64 {
	t.Helper()
	n, err := db.Collection(coll).CountDocuments(ctxT(t), bson.D{})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestIntegrationSchemaAndReadiness(t *testing.T) {
	t.Run("fresh then idempotent", func(t *testing.T) {
		db := newDB(t)
		s := New(db)
		ctx := ctxT(t)
		if err := s.Ready(ctx); err == nil {
			t.Fatal("Ready before migration must fail")
		}
		if err := s.Migrate(ctx); err != nil {
			t.Fatalf("migrate: %v", err)
		}
		if err := s.Ready(ctx); err != nil {
			t.Fatalf("ready after migrate: %v", err)
		}
		want := []string{"_id_", "event_id_1", "location_2dsphere", timeIDIndexName}
		if got := indexNames(t, db); !reflect.DeepEqual(got, want) {
			t.Fatalf("indexes = %v, want %v", got, want)
		}
		if _, err := db.Collection(earthquakesColl).InsertMany(ctx, fixtures()); err != nil {
			t.Fatal(err)
		}
		if err := s.Migrate(ctx); err != nil {
			t.Fatalf("second migrate: %v", err)
		}
		if got := indexNames(t, db); !reflect.DeepEqual(got, want) {
			t.Fatalf("indexes after second migrate = %v", got)
		}
		if n := count(t, db, earthquakesColl); n != 5 {
			t.Fatalf("earthquake docs = %d, want 5 (migrate must not touch data)", n)
		}
		if n := count(t, db, schemaColl); n != 1 {
			t.Fatalf("marker docs = %d, want 1", n)
		}
	})

	t.Run("reuses legacy init indexes", func(t *testing.T) {
		db := newDB(t)
		ctx := ctxT(t)
		c := db.Collection(earthquakesColl)
		for _, m := range []mongo.IndexModel{
			{Keys: bson.D{{Key: "location", Value: "2dsphere"}}},
			{Keys: bson.D{{Key: "datetime", Value: 1}, {Key: "magnitude", Value: -1}}},
			{Keys: bson.D{{Key: "event_id", Value: 1}}, Options: options.Index().SetUnique(true)},
		} {
			if _, err := c.Indexes().CreateOne(ctx, m); err != nil {
				t.Fatal(err)
			}
		}
		if err := New(db).Migrate(ctx); err != nil {
			t.Fatalf("migrate: %v", err)
		}
		want := []string{"_id_", "datetime_1_magnitude_-1", "event_id_1", "location_2dsphere", timeIDIndexName}
		if got := indexNames(t, db); !reflect.DeepEqual(got, want) {
			t.Fatalf("indexes = %v, want %v", got, want)
		}
	})

	reject := func(name string, prepare func(ctx context.Context, db *mongo.Database) error) {
		t.Run(name, func(t *testing.T) {
			db := newDB(t)
			ctx := ctxT(t)
			if err := prepare(ctx, db); err != nil {
				t.Fatal(err)
			}
			before := indexNames(t, db)
			markerCount := count(t, db, schemaColl)
			err := New(db).Migrate(ctx)
			if !errors.Is(err, ErrSchemaConflict) {
				t.Fatalf("Migrate err = %v, want ErrSchemaConflict", err)
			}
			if n := count(t, db, schemaColl); n != markerCount {
				t.Fatalf("markers changed despite failure: %d -> %d", markerCount, n)
			}
			if n, err := db.Collection(schemaColl).CountDocuments(ctx, bson.D{{Key: "_id", Value: schemaID}}); err != nil || n != 0 {
				t.Fatalf("v1 marker unexpectedly exists: count=%d err=%v", n, err)
			}
			if got := indexNames(t, db); !reflect.DeepEqual(got, before) {
				t.Fatalf("indexes changed on failed migration: %v -> %v", before, got)
			}
			if err := New(db).Ready(ctx); err == nil {
				t.Fatal("Ready must fail")
			}
		})
	}
	reject("collation mismatch", func(ctx context.Context, db *mongo.Database) error {
		return db.CreateCollection(ctx, earthquakesColl,
			options.CreateCollection().SetCollation(&options.Collation{Locale: "en"}))
	})
	reject("non-unique event_id index", func(ctx context.Context, db *mongo.Database) error {
		_, err := db.Collection(earthquakesColl).Indexes().CreateOne(ctx,
			mongo.IndexModel{Keys: bson.D{{Key: "event_id", Value: 1}}})
		return err
	})
	reject("time index under another name", func(ctx context.Context, db *mongo.Database) error {
		_, err := db.Collection(earthquakesColl).Indexes().CreateOne(ctx,
			mongo.IndexModel{Keys: keyTimeID, Options: options.Index().SetName("other_name")})
		return err
	})
	reject("higher-version marker", func(ctx context.Context, db *mongo.Database) error {
		_, err := db.Collection(schemaColl).InsertOne(ctx, bson.D{{Key: "_id", Value: "v2"}, {Key: "schema_version", Value: 2}})
		return err
	})

	t.Run("ready needs marker and honours context", func(t *testing.T) {
		db := newDB(t)
		s := New(db)
		ctx := ctxT(t)
		if err := s.Migrate(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Collection(schemaColl).DeleteOne(ctx, bson.D{{Key: "_id", Value: schemaID}}); err != nil {
			t.Fatal(err)
		}
		if err := s.Ready(ctx); err == nil {
			t.Fatal("Ready without marker must fail")
		}
		cancelled, cancel := context.WithCancel(ctx)
		cancel()
		if err := s.Ready(cancelled); err == nil {
			t.Fatal("Ready with cancelled context must fail")
		}
	})
}

func TestIntegrationEarthquakeListAndDetail(t *testing.T) {
	s, db := seeded(t)
	ctx := ctxT(t)

	all, err := s.List(ctx, window(), nil, 10)
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(all); !reflect.DeepEqual(got, []string{"demo-c", "demo-b", "demo-a"}) {
		t.Fatalf("order = %v", got)
	}
	// half-open: demo-before (< from) and demo-d (== to) excluded.

	page1, err := s.List(ctx, window(), nil, 2)
	if err != nil || !reflect.DeepEqual(ids(page1), []string{"demo-c", "demo-b"}) {
		t.Fatalf("page1 = %v err=%v", ids(page1), err)
	}
	last := page1[len(page1)-1]
	page2, err := s.List(ctx, window(), &quake.PageKey{Datetime: last.Datetime, EventID: last.EventID}, 2)
	if err != nil || !reflect.DeepEqual(ids(page2), []string{"demo-a"}) {
		t.Fatalf("page2 = %v err=%v (same-timestamp tie must continue with demo-a)", ids(page2), err)
	}

	none, err := s.List(ctx, quake.Filter{From: fixTo.AddDate(1, 0, 0), To: fixTo.AddDate(1, 0, 1)}, nil, 5)
	if err != nil || none == nil || len(none) != 0 {
		t.Fatalf("empty list = %#v err=%v", none, err)
	}

	lo, hi := 5.0, 5.0
	f := window()
	f.MinMagnitude, f.MaxMagnitude = &lo, &hi
	if got, err := s.List(ctx, f, nil, 10); err != nil || !reflect.DeepEqual(ids(got), []string{"demo-b"}) {
		t.Fatalf("magnitude filter = %v err=%v", ids(got), err)
	}

	// DTO mapping: optional/blank source note, UTC, [lon,lat].
	b, err := s.ByID(ctx, "demo-b")
	if err != nil {
		t.Fatal(err)
	}
	if b.SourceNote == nil || *b.SourceNote != "Dirasakan (MMI) II" || b.Location.Coordinates != [2]float64{106.85, -6.18} ||
		b.Datetime.Location() != time.UTC || b.Location.Type != "Point" || b.DepthKM != 10 {
		t.Fatalf("detail = %+v", b)
	}
	if a, _ := s.ByID(ctx, "demo-a"); a.SourceNote != nil {
		t.Fatalf("absent potential must be nil: %+v", a)
	}
	if c, _ := s.ByID(ctx, "demo-c"); c.SourceNote != nil {
		t.Fatalf("blank potential must be nil: %+v", c)
	}
	if _, err := s.ByID(ctx, "missing"); !errors.Is(err, quake.ErrNotFound) {
		t.Fatalf("missing ByID err = %v", err)
	}

	// Legacy int magnitude decodes.
	if _, err := db.Collection(earthquakesColl).InsertOne(ctx, bson.D{
		{Key: "event_id", Value: "legacy-int"}, {Key: "datetime", Value: fixFrom.Add(time.Hour)},
		{Key: "magnitude", Value: int32(5)}, {Key: "depth_km", Value: int32(3)},
		{Key: "location", Value: bson.D{{Key: "type", Value: "Point"}, {Key: "coordinates", Value: bson.A{int32(107), int32(-6)}}}},
	}); err != nil {
		t.Fatal(err)
	}
	if e, err := s.ByID(ctx, "legacy-int"); err != nil || e.Magnitude != 5 || e.Region != "" {
		t.Fatalf("legacy doc = %+v err=%v", e, err)
	}

	// Malformed stored rows → sanitized invalid catalogue.
	bad := []bson.D{
		{{Key: "event_id", Value: "bad-mag"}, {Key: "datetime", Value: fixFrom.Add(2 * time.Hour)}, {Key: "magnitude", Value: 99.0}, {Key: "depth_km", Value: 1.0},
			{Key: "location", Value: bson.D{{Key: "type", Value: "Point"}, {Key: "coordinates", Value: bson.A{107.0, -6.0}}}}},
		{{Key: "event_id", Value: "bad-loc"}, {Key: "datetime", Value: fixFrom.Add(3 * time.Hour)}, {Key: "magnitude", Value: 4.0}, {Key: "depth_km", Value: 1.0},
			{Key: "location", Value: nil}},
		{{Key: "event_id", Value: "bad-type"}, {Key: "datetime", Value: "yesterday"}, {Key: "magnitude", Value: 4.0}, {Key: "depth_km", Value: 1.0}},
	}
	for _, d := range bad {
		if _, err := db.Collection(earthquakesColl).InsertOne(ctx, d); err != nil {
			t.Fatal(err)
		}
		id := d[0].Value.(string)
		if _, err := s.ByID(ctx, id); !errors.Is(err, quake.ErrInvalidCatalogue) {
			t.Fatalf("ByID(%s) err = %v", id, err)
		}
	}
	wide := quake.Filter{From: fixFrom, To: fixFrom.Add(10 * time.Hour)}
	if _, err := s.List(ctx, wide, nil, 50); !errors.Is(err, quake.ErrInvalidCatalogue) {
		t.Fatalf("List over malformed rows err = %v", err)
	}

	// Short deadline → ErrTimeout (not a driver error).
	short, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
	defer cancel()
	time.Sleep(5 * time.Millisecond)
	if _, err := s.List(short, window(), nil, 2); !errors.Is(err, quake.ErrTimeout) {
		t.Fatalf("expired ctx err = %v, want ErrTimeout", err)
	}
}

func polygon(w, s, e, n float64) [][][]float64 {
	return [][][]float64{{{w, s}, {e, s}, {e, n}, {w, n}, {w, s}}}
}

func TestIntegrationNearbyAndRegions(t *testing.T) {
	s, db := seeded(t)
	ctx := ctxT(t)
	here := quake.Point{Type: "Point", Coordinates: [2]float64{106.82, -6.18}}

	got, err := s.Nearby(ctx, window(), here, 5000, 10)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(nearIDs(got), []string{"demo-a", "demo-b"}) {
		t.Fatalf("nearby = %v", nearIDs(got))
	}
	if got[0].DistanceM != 0 || got[1].DistanceM < 3000 || got[1].DistanceM > 3600 {
		t.Fatalf("distances = %d, %d", got[0].DistanceM, got[1].DistanceM)
	}
	// Radius excludes b; c far away never appears.
	if got, _ := s.Nearby(ctx, window(), here, 1000, 10); !reflect.DeepEqual(nearIDs(got), []string{"demo-a"}) {
		t.Fatalf("1km = %v", nearIDs(got))
	}
	// Truncation: store limit is the real limit.
	if got, _ := s.Nearby(ctx, window(), here, 5000, 1); len(got) != 1 || got[0].EventID != "demo-a" {
		t.Fatalf("limit 1 = %v", nearIDs(got))
	}
	// Magnitude constraint is applied inside $geoNear.
	lo := 4.5
	f := window()
	f.MinMagnitude = &lo
	if got, _ := s.Nearby(ctx, f, here, 5000, 10); !reflect.DeepEqual(nearIDs(got), []string{"demo-b"}) {
		t.Fatalf("min mag = %v", nearIDs(got))
	}
	// Equal raw distances break ties by event_id ascending (demo-a, demo-before, demo-d at 0 m).
	wide := quake.Filter{From: fixFrom.Add(-time.Hour), To: fixTo.Add(time.Hour)}
	tie, err := s.Nearby(ctx, wide, here, 1000, 10)
	if err != nil || !reflect.DeepEqual(nearIDs(tie), []string{"demo-a", "demo-before", "demo-d"}) {
		t.Fatalf("tie order = %v err=%v", nearIDs(tie), err)
	}
	// Swapped lon/lat would be a different place: nothing near (-6.18,106.82) invalid; use valid swap.
	swapped := quake.Point{Type: "Point", Coordinates: [2]float64{-6.18, 106.82 - 100}}
	if got, err := s.Nearby(ctx, window(), swapped, 5000, 10); err != nil || len(got) != 0 {
		t.Fatalf("swapped point = %v err=%v", nearIDs(got), err)
	}
	if _, err := s.Nearby(ctx, window(), here, 0, 10); err == nil {
		t.Fatal("zero radius must be rejected")
	}

	// bbox: inclusive numeric box excludes demo-c; boundary inclusive.
	bb := window()
	bb.BBox = &[4]float64{106.82, -6.18, 106.85, -6.18}
	if got, err := s.List(ctx, bb, nil, 10); err != nil || !reflect.DeepEqual(ids(got), []string{"demo-b", "demo-a"}) {
		t.Fatalf("bbox = %v err=%v", ids(got), err)
	}

	// Region: polygon containment, not c.
	reg := window()
	reg.RegionID, reg.RegionVersion = "demo-province", "fixture-v1"
	reg.Geometry = &quake.Geometry{Type: "Polygon", Coordinates: polygon(106, -7, 107, -6)}
	if got, err := s.List(ctx, reg, nil, 10); err != nil || !reflect.DeepEqual(ids(got), []string{"demo-b", "demo-a"}) {
		t.Fatalf("region = %v err=%v", ids(got), err)
	}
	// Region + bbox combined with $and.
	both := reg
	both.BBox = &[4]float64{106.84, -7, 107, -6}
	if got, err := s.List(ctx, both, nil, 10); err != nil || !reflect.DeepEqual(ids(got), []string{"demo-b"}) {
		t.Fatalf("region+bbox = %v err=%v", ids(got), err)
	}
	// Hole excludes demo-b (106.85,-6.18).
	hole := polygon(106, -7, 107, -6)
	hole = append(hole, [][]float64{{106.84, -6.2}, {106.84, -6.1}, {106.86, -6.1}, {106.86, -6.2}, {106.84, -6.2}})
	holed := reg
	holed.Geometry = &quake.Geometry{Type: "Polygon", Coordinates: hole}
	if got, err := s.List(ctx, holed, nil, 10); err != nil || !reflect.DeepEqual(ids(got), []string{"demo-a"}) {
		t.Fatalf("hole = %v err=%v", ids(got), err)
	}
	// MultiPolygon with a disjoint part around demo-c.
	multi := reg
	multi.Geometry = &quake.Geometry{Type: "MultiPolygon", Coordinates: [][][][]float64{
		polygon(106, -7, 107, -6), polygon(109, -8, 111, -6),
	}}
	if got, err := s.List(ctx, multi, nil, 10); err != nil || !reflect.DeepEqual(ids(got), []string{"demo-c", "demo-b", "demo-a"}) {
		t.Fatalf("multipolygon = %v err=%v", ids(got), err)
	}
	// Offshore/outside region matches nothing, still 200-style empty.
	off := reg
	off.Geometry = &quake.Geometry{Type: "Polygon", Coordinates: polygon(120, -2, 121, -1)}
	if got, err := s.List(ctx, off, nil, 10); err != nil || len(got) != 0 {
		t.Fatalf("outside = %v err=%v", ids(got), err)
	}
	// A region id without trusted geometry is a programming error, not an unfiltered query.
	nog := window()
	nog.RegionID = "demo-province"
	if _, err := s.List(ctx, nog, nil, 10); err == nil {
		t.Fatal("region without geometry must fail")
	}
	// Spatial queries use the geo index (explain smoke on the tiny fixture only checks it runs).
	if n := count(t, db, earthquakesColl); n != 5 {
		t.Fatalf("data mutated: %d", n)
	}
}

func TestIntegrationAnalyticsRejectsMalformedMagnitude(t *testing.T) {
	s, db := seeded(t)
	ctx := ctxT(t)
	if _, err := db.Collection(earthquakesColl).UpdateOne(ctx, bson.D{{Key: "event_id", Value: "demo-a"}}, bson.D{{Key: "$unset", Value: bson.D{{Key: "magnitude", Value: 1}}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Summary(ctx, window()); !errors.Is(err, quake.ErrInvalidCatalogue) {
		t.Fatalf("summary error = %v, want invalid catalogue", err)
	}
	if _, err := s.Trend(ctx, window(), "day"); !errors.Is(err, quake.ErrInvalidCatalogue) {
		t.Fatalf("trend error = %v, want invalid catalogue", err)
	}
}

func TestIntegrationAnalytics(t *testing.T) {
	s, db := seeded(t)
	ctx := ctxT(t)

	sum, err := s.Summary(ctx, window())
	if err != nil {
		t.Fatal(err)
	}
	wantLatest := time.Date(2026, 1, 1, 17, 0, 0, 0, time.UTC)
	if sum.Count != 3 || sum.AverageMagnitude == nil || *sum.AverageMagnitude != 5 ||
		sum.MaxMagnitude == nil || *sum.MaxMagnitude != 6 || sum.LatestEventAt == nil || !sum.LatestEventAt.Equal(wantLatest) {
		t.Fatalf("summary = %+v", sum)
	}

	// Rounding applied after aggregation: (3.2+4+5)/3 = 4.0666… → 4.07.
	r, err := s.Summary(ctx, quake.Filter{From: fixFrom.Add(-time.Hour), To: fixFrom.Add(time.Hour)})
	if err != nil || r.Count != 3 || r.AverageMagnitude == nil || *r.AverageMagnitude != 4.07 {
		t.Fatalf("rounded summary = %+v err=%v", r, err)
	}

	// Empty → 0 and nulls (not zeros).
	empty, err := s.Summary(ctx, quake.Filter{From: fixTo.AddDate(1, 0, 0), To: fixTo.AddDate(1, 0, 1)})
	if err != nil || empty.Count != 0 || empty.AverageMagnitude != nil || empty.MaxMagnitude != nil || empty.LatestEventAt != nil {
		t.Fatalf("empty summary = %+v err=%v", empty, err)
	}

	// Daily trend, WIB boundaries, partial last bucket, zero fill.
	days, err := s.Trend(ctx, window(), "day")
	if err != nil {
		t.Fatal(err)
	}
	type row struct {
		start string
		n     int64
		avg   *float64
		max   *float64
	}
	f := func(v float64) *float64 { return &v }
	want := []row{
		{"2026-01-01T00:00:00+07:00", 2, f(4.5), f(5)},
		{"2026-01-02T00:00:00+07:00", 1, f(6), f(6)},
		{"2026-01-03T00:00:00+07:00", 0, nil, nil},
	}
	if len(days) != len(want) {
		t.Fatalf("buckets = %+v", days)
	}
	var total int64
	for i, b := range days {
		total += b.Count
		if b.Start.Format(time.RFC3339) != want[i].start || b.Count != want[i].n ||
			!reflect.DeepEqual(b.AverageMagnitude, want[i].avg) || !reflect.DeepEqual(b.MaxMagnitude, want[i].max) {
			t.Fatalf("bucket %d = %+v, want %+v", i, b, want[i])
		}
	}
	if total != sum.Count {
		t.Fatalf("bucket total %d != summary count %d", total, sum.Count)
	}

	// `to` exactly on a WIB midnight: no extra bucket.
	exact := quake.Filter{From: fixFrom, To: time.Date(2026, 1, 2, 17, 0, 0, 0, time.UTC)}
	d2, err := s.Trend(ctx, exact, "day")
	if err != nil || len(d2) != 2 || d2[1].Start.Format(time.RFC3339) != "2026-01-02T00:00:00+07:00" {
		t.Fatalf("exact midnight buckets = %+v err=%v", d2, err)
	}

	// Half-open: a doc exactly at `to` is excluded; at `from` included.
	cut, err := s.Summary(ctx, quake.Filter{From: fixFrom, To: time.Date(2025, 12, 31, 17, 0, 0, 0, time.UTC).Add(time.Millisecond)})
	if err != nil || cut.Count != 2 {
		t.Fatalf("[from,from+1ms) = %+v err=%v", cut, err)
	}
	cut, err = s.Summary(ctx, quake.Filter{From: fixFrom.Add(-time.Hour), To: fixFrom})
	if err != nil || cut.Count != 1 {
		t.Fatalf("[from-1h,from) = %+v err=%v", cut, err)
	}

	// Month transition in WIB: demo-before is 2025-12-31 23:59:59.999 WIB.
	mf := quake.Filter{From: time.Date(2025, 11, 30, 17, 0, 0, 0, time.UTC), To: time.Date(2026, 1, 31, 17, 0, 0, 0, time.UTC)}
	mo, err := s.Trend(ctx, mf, "month")
	if err != nil || len(mo) != 2 {
		t.Fatalf("month buckets = %+v err=%v", mo, err)
	}
	if mo[0].Start.Format(time.RFC3339) != "2025-12-01T00:00:00+07:00" || mo[0].Count != 1 ||
		mo[1].Start.Format(time.RFC3339) != "2026-01-01T00:00:00+07:00" || mo[1].Count != 4 ||
		mo[1].AverageMagnitude == nil || *mo[1].AverageMagnitude != 5.5 || *mo[1].MaxMagnitude != 7 {
		t.Fatalf("month rows = %+v", mo)
	}

	// Legacy int32 magnitude participates in aggregation.
	if _, err := db.Collection(earthquakesColl).InsertOne(ctx, bson.D{
		{Key: "event_id", Value: "legacy-int"}, {Key: "datetime", Value: fixFrom.Add(30 * time.Minute)},
		{Key: "magnitude", Value: int32(8)}, {Key: "depth_km", Value: 1},
		{Key: "location", Value: bson.D{{Key: "type", Value: "Point"}, {Key: "coordinates", Value: bson.A{100.0, 0.0}}}},
	}); err != nil {
		t.Fatal(err)
	}
	if lg, err := s.Summary(ctx, window()); err != nil || lg.Count != 4 || *lg.MaxMagnitude != 8 {
		t.Fatalf("legacy summary = %+v err=%v", lg, err)
	}

	// Filters share the list builder (bbox + magnitude).
	bf := window()
	bf.BBox = &[4]float64{106, -7, 107, -6}
	if bs, err := s.Summary(ctx, bf); err != nil || bs.Count != 2 {
		t.Fatalf("bbox summary = %+v err=%v", bs, err)
	}

	if _, err := s.Trend(ctx, window(), "week"); err == nil {
		t.Fatal("unsupported interval must fail")
	}
}
