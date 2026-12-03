package mongostore

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"go.mongodb.org/mongo-driver/v2/mongo/readpref"

	"awasgempa/backend/internal/quake"
)

// ErrSchemaConflict means the retained database is incompatible with the
// backend schema (collation, index options, marker version). Migration stops
// and changes nothing further; no index is dropped or rewritten.
var ErrSchemaConflict = errors.New("mongostore: schema conflict")

func conflict(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrSchemaConflict, fmt.Sprintf(format, a...))
}

type indexInfo struct {
	Name      string   `bson:"name"`
	Key       bson.D   `bson:"key"`
	Unique    bool     `bson:"unique"`
	Sparse    bool     `bson:"sparse"`
	Hidden    bool     `bson:"hidden"`
	Collation bson.Raw `bson:"collation"`
	Partial   bson.Raw `bson:"partialFilterExpression"`
	Expire    any      `bson:"expireAfterSeconds"`
}

// plain reports whether the index has no option that changes which documents
// or comparisons it covers.
func (i indexInfo) plain() bool {
	return len(i.Collation) == 0 && len(i.Partial) == 0 && !i.Sparse && !i.Hidden && i.Expire == nil
}

func keyValue(v any) (float64, string, bool) {
	switch x := v.(type) {
	case string:
		return 0, x, true
	case int32:
		return float64(x), "", false
	case int64:
		return float64(x), "", false
	case float64:
		return x, "", false
	case int:
		return float64(x), "", false
	}
	return 0, "", false
}

func keyIs(got bson.D, want bson.D) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i].Key != want[i].Key {
			return false
		}
		gf, gs, gstr := keyValue(got[i].Value)
		wf, ws, wstr := keyValue(want[i].Value)
		if gstr != wstr || gf != wf || gs != ws {
			return false
		}
	}
	return true
}

var (
	keyEventID = bson.D{{Key: "event_id", Value: 1}}
	keyGeo     = bson.D{{Key: "location", Value: "2dsphere"}}
	keyTimeID  = bson.D{{Key: "datetime", Value: -1}, {Key: "event_id", Value: -1}}
)

type plan struct{ eventID, timeID, geo bool }

func (p plan) empty() bool { return !p.eventID && !p.timeID && !p.geo }

// inspect read-only compares the collection with the required schema. A
// missing collection yields a full plan; an incompatible one yields
// ErrSchemaConflict.
func (s *Store) inspect(ctx context.Context) (plan, bool, error) {
	specs, err := s.db.ListCollectionSpecifications(ctx, bson.D{{Key: "name", Value: earthquakesColl}})
	if err != nil {
		return plan{}, false, mapErr(err)
	}
	if len(specs) == 0 {
		return plan{eventID: true, timeID: true, geo: true}, false, nil
	}
	if specs[0].Type != "collection" {
		return plan{}, true, conflict("%s is not a collection", earthquakesColl)
	}
	if len(specs[0].Options) > 0 {
		var o struct {
			Collation *struct {
				Locale string `bson:"locale"`
			} `bson:"collation"`
		}
		if err := bson.Unmarshal(specs[0].Options, &o); err != nil {
			return plan{}, true, conflict("unreadable collection options")
		}
		if o.Collation != nil && o.Collation.Locale != "simple" {
			return plan{}, true, conflict("collection collation is not simple")
		}
	}

	cur, err := s.eq.Indexes().List(ctx)
	if err != nil {
		return plan{}, true, mapErr(err)
	}
	var infos []indexInfo
	if err := cur.All(ctx, &infos); err != nil {
		return plan{}, true, mapErr(err)
	}

	p := plan{eventID: true, timeID: true, geo: true}
	for _, ix := range infos {
		switch {
		case keyIs(ix.Key, keyEventID):
			if ix.Unique && ix.plain() {
				p.eventID = false
			} else if ix.Name != "_id_" {
				return plan{}, true, conflict("index %q on event_id is not a plain unique index", ix.Name)
			}
		case keyIs(ix.Key, keyGeo):
			if len(ix.Partial) > 0 || len(ix.Collation) > 0 || ix.Hidden || ix.Expire != nil {
				return plan{}, true, conflict("index %q on location has incompatible options", ix.Name)
			}
			p.geo = false
		case keyIs(ix.Key, keyTimeID):
			if ix.Name != timeIDIndexName {
				return plan{}, true, conflict("index %q already covers the %s key", ix.Name, timeIDIndexName)
			}
			if ix.Unique || !ix.plain() {
				return plan{}, true, conflict("index %q has incompatible options", ix.Name)
			}
			p.timeID = false
		}
		if ix.Name == timeIDIndexName && !keyIs(ix.Key, keyTimeID) {
			return plan{}, true, conflict("index %q has a different key", ix.Name)
		}
	}
	return p, true, nil
}

// checkMarker validates the schema marker. present reports whether the v1
// marker exists; any other versioned marker is a conflict (never downgrade).
func (s *Store) checkMarker(ctx context.Context) (present bool, err error) {
	coll := s.db.Collection(schemaColl)
	var other bson.Raw
	err = coll.FindOne(ctx, bson.D{{Key: "_id", Value: bson.D{
		{Key: "$regex", Value: "^v[0-9]+$"}, {Key: "$ne", Value: schemaID},
	}}}).Decode(&other)
	if err == nil {
		return false, conflict("schema marker of another version present")
	}
	if !errors.Is(err, mongo.ErrNoDocuments) {
		return false, mapErr(err)
	}

	var m struct {
		Version int32 `bson:"schema_version"`
	}
	err = coll.FindOne(ctx, bson.D{{Key: "_id", Value: schemaID}}).Decode(&m)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return false, nil
	}
	if err != nil {
		return false, mapErr(err)
	}
	if m.Version != schemaVersion {
		return true, conflict("schema marker version %d is not %d", m.Version, schemaVersion)
	}
	return true, nil
}

// Migrate is explicit, idempotent and non-destructive: it creates only the
// missing required indexes (reusing equivalent existing ones), verifies them,
// and only then records the v1 marker. It never touches earthquake documents.
func (s *Store) Migrate(ctx context.Context) error {
	if err := s.db.Client().Ping(ctx, readpref.Primary()); err != nil {
		return mapErr(err)
	}
	if _, err := s.checkMarker(ctx); err != nil {
		return err
	}
	p, exists, err := s.inspect(ctx)
	if err != nil {
		return err
	}
	if !exists {
		if err := s.db.CreateCollection(ctx, earthquakesColl); err != nil {
			var ce mongo.CommandError
			if !(errors.As(err, &ce) && ce.Code == 48) { // NamespaceExists: concurrent creator
				return mapErr(err)
			}
		}
	}
	var models []mongo.IndexModel
	if p.eventID {
		models = append(models, mongo.IndexModel{Keys: keyEventID, Options: options.Index().SetName("event_id_1").SetUnique(true)})
	}
	if p.timeID {
		models = append(models, mongo.IndexModel{Keys: keyTimeID, Options: options.Index().SetName(timeIDIndexName)})
	}
	if p.geo {
		models = append(models, mongo.IndexModel{Keys: keyGeo, Options: options.Index().SetName("location_2dsphere")})
	}
	if len(models) > 0 {
		if _, err := s.eq.Indexes().CreateMany(ctx, models); err != nil {
			return mapErr(err)
		}
	}
	// Verify before the marker is written.
	after, _, err := s.inspect(ctx)
	if err != nil {
		return err
	}
	if !after.empty() {
		return conflict("required indexes missing after creation")
	}
	present, err := s.checkMarker(ctx)
	if err != nil {
		return err
	}
	if present {
		return nil
	}
	_, err = s.db.Collection(schemaColl).UpdateOne(ctx,
		bson.D{{Key: "_id", Value: schemaID}},
		bson.D{{Key: "$setOnInsert", Value: bson.D{
			{Key: "schema_version", Value: schemaVersion},
			{Key: "indexes", Value: bson.A{"event_id unique", "location 2dsphere", timeIDIndexName}},
			{Key: "created_at", Value: time.Now().UTC()},
		}}},
		options.UpdateOne().SetUpsert(true))
	return mapErr(err)
}

// Ready pings the primary and verifies the schema marker and required
// indexes, all read-only. A nil error means public reads can be served.
func (s *Store) Ready(ctx context.Context) error {
	if err := s.db.Client().Ping(ctx, readpref.Primary()); err != nil {
		return mapErr(err)
	}
	present, err := s.checkMarker(ctx)
	if err != nil {
		return err
	}
	if !present {
		return fmt.Errorf("%w: schema marker missing", quake.ErrUnavailable)
	}
	p, exists, err := s.inspect(ctx)
	if err != nil {
		return err
	}
	if !exists || !p.empty() {
		return fmt.Errorf("%w: required indexes missing", quake.ErrUnavailable)
	}
	return nil
}
