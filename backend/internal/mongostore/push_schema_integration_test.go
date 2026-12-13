//go:build integration

package mongostore

import (
	"crypto/sha256"
	"fmt"
	"reflect"
	"testing"
	"time"

	"awasgempa/backend/internal/httpapi"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

func TestIntegrationPushBoundedLiveIndexAndDrift(t *testing.T) {
	ctx := ctxT(t)
	db := newDB(t)
	s := New(db)
	if err := s.MigratePush(ctx); err != nil {
		t.Fatal(err)
	}
	coll := db.Collection(pushCollection)
	docs := make([]any, 2000)
	for i := range docs {
		docs[i] = bson.M{"_id": fmt.Sprintf("history-%04d", i), "revoked": true}
	}
	if _, err := coll.InsertMany(ctx, docs); err != nil {
		t.Fatal(err)
	}
	for i, id := range []string{"z", "A", "a", "b"} {
		if _, err := coll.InsertOne(ctx, bson.M{"_id": id, "slot": i + 1, "payload": bson.M{}}); err != nil {
			t.Fatal(err)
		}
	}
	owner := sha256.Sum256([]byte("reserved"))
	if _, err := s.ReservePush(ctx, owner); err != nil {
		t.Fatal(err)
	}
	var got []string
	for after := ""; ; {
		ids, next, err := s.PushRepository().List(ctx, "event", after, 2)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, ids...)
		if next == "" {
			break
		}
		after = next
	}
	if !reflect.DeepEqual(got, []string{"A", "a", "b", "z"}) {
		t.Fatalf("pagination: %v", got)
	}
	var explain struct {
		Stats struct {
			Docs int64 `bson:"totalDocsExamined"`
			Keys int64 `bson:"totalKeysExamined"`
		} `bson:"executionStats"`
	}
	cmd := bson.D{{Key: "explain", Value: bson.D{{Key: "find", Value: pushCollection}, {Key: "filter", Value: bson.M{"payload": bson.M{"$exists": true}}}, {Key: "hint", Value: pushLiveIndex}, {Key: "limit", Value: 101}, {Key: "collation", Value: bson.M{"locale": "simple"}}}}, {Key: "verbosity", Value: "executionStats"}}
	if err := db.RunCommand(ctx, cmd).Decode(&explain); err != nil {
		t.Fatal(err)
	}
	if explain.Stats.Docs > 5 || explain.Stats.Keys > 5 {
		t.Fatalf("history scanned: %+v", explain.Stats)
	}
	cmd = bson.D{{Key: "explain", Value: bson.D{{Key: "find", Value: pushCollection}, {Key: "filter", Value: bson.M{"payload": bson.M{"$exists": true, "$ne": nil}, "revoked": bson.M{"$ne": true}, "_id": bson.M{"$gt": "A"}}}, {Key: "sort", Value: bson.D{{Key: "_id", Value: 1}}}, {Key: "hint", Value: pushLiveIndex}, {Key: "limit", Value: 3}, {Key: "collation", Value: bson.M{"locale": "simple"}}}}, {Key: "verbosity", Value: "executionStats"}}
	if err := db.RunCommand(ctx, cmd).Decode(&explain); err != nil {
		t.Fatal(err)
	}
	if explain.Stats.Docs > 5 || explain.Stats.Keys > 5 {
		t.Fatalf("page scanned history: %+v", explain.Stats)
	}
	for _, tc := range []struct {
		name   string
		fields bson.M
	}{
		{"missing-slot", bson.M{"payload": bson.M{}}},
		{"zero-slot", bson.M{"slot": 0, "payload": bson.M{}}},
		{"large-slot", bson.M{"slot": 101, "payload": bson.M{}}},
		{"array-slot", bson.M{"slot": bson.A{55, 56}, "payload": bson.M{}}},
		{"bad-revoked", bson.M{"slot": 55, "payload": bson.M{}, "revoked": "false"}},
		{"null-payload", bson.M{"slot": 55, "payload": nil}},
		{"reservation-and-payload", bson.M{"slot": 55, "payload": bson.M{}, "reservation_expires_at": time.Now()}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.fields["_id"] = "drift"
			if _, err := coll.InsertOne(ctx, tc.fields); err != nil {
				t.Fatal(err)
			}
			defer coll.DeleteOne(ctx, bson.M{"_id": "drift"})
			if err := s.PushReady(ctx); err == nil {
				t.Fatal("drift marked ready")
			}
			if _, err := s.ReservePush(ctx, owner); err == nil {
				t.Fatal("reserve with drift")
			}
			if _, _, err := s.PushRepository().List(ctx, "event", "", 10); err == nil {
				t.Fatal("list with drift")
			}
		})
	}
	if err := coll.Indexes().DropOne(ctx, pushLiveIndex); err != nil {
		t.Fatal(err)
	}
	if err := s.PushReady(ctx); err == nil {
		t.Fatal("missing live index marked ready")
	}
	if _, _, err := s.PushRepository().List(ctx, "event", "", 10); err == nil {
		t.Fatal("list without live index")
	}
	if _, err := coll.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{Key: "_id", Value: 1}, {Key: "slot", Value: 1}}, Options: options.Index().SetName(pushLiveIndex).SetPartialFilterExpression(bson.M{"payload": bson.M{"$exists": true}, "revoked": false})}); err != nil {
		t.Fatal(err)
	}
	if err := s.PushReady(ctx); err == nil {
		t.Fatal("narrow live index accepted")
	}
	if _, _, err := s.PushRepository().List(ctx, "event", "", 10); err == nil {
		t.Fatal("list with narrow live index")
	}
}

func TestPushPauseWithoutAdmissionReadiness(t *testing.T) {
	ctx := ctxT(t)
	db := newDB(t)
	s := New(db)
	ctl := db.Collection("push_control")

	// An uninitialized store can still record an operator pause.
	if err := s.SetPushControl(ctx, false, "ignored", time.Time{}); err != nil {
		t.Fatal(err)
	}
	var initial bson.M
	if err := ctl.FindOne(ctx, bson.M{"_id": "web_push"}).Decode(&initial); err != nil {
		t.Fatal(err)
	}
	if initial["enabled"] != false || initial["generation"] != nil {
		t.Fatalf("initial pause: %v", initial)
	}
	if err := s.PushManagedReady(ctx); err == nil {
		t.Fatal("uninitialized push management marked ready")
	}
	if err := s.MigratePush(ctx); err != nil {
		t.Fatal(err)
	}
	cutoff := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := s.SetPushControl(ctx, true, "original-generation", cutoff); err != nil {
		t.Fatal(err)
	}
	if err := db.RunCommand(ctx, bson.D{{Key: "dropIndexes", Value: pushCollection}, {Key: "index", Value: pushSlotIndex}}).Err(); err != nil {
		t.Fatal(err)
	}
	if err := s.PushReady(ctx); err == nil {
		t.Fatal("admission ready without slot index")
	}
	if err := s.PushManagedReady(ctx); err != nil {
		t.Fatalf("initialized management unavailable without slot index: %v", err)
	}
	for i := 0; i < 2; i++ {
		if err := s.SetPushControl(ctx, false, "replacement", time.Time{}); err != nil {
			t.Fatal(err)
		}
		var got struct {
			Enabled    bool      `bson:"enabled"`
			Generation string    `bson:"generation"`
			Cutoff     time.Time `bson:"cutoff_at"`
		}
		if err := ctl.FindOne(ctx, bson.M{"_id": "web_push"}).Decode(&got); err != nil {
			t.Fatal(err)
		}
		if got.Enabled || got.Generation != "original-generation" || !got.Cutoff.Equal(cutoff) {
			t.Fatalf("pause %d changed control: %+v", i, got)
		}
	}
	if err := s.SetPushControl(ctx, true, "new-generation", cutoff.Add(time.Hour)); err == nil {
		t.Fatal("enable succeeded without slot index")
	}
	var after struct {
		Enabled    bool      `bson:"enabled"`
		Generation string    `bson:"generation"`
		Cutoff     time.Time `bson:"cutoff_at"`
	}
	if err := ctl.FindOne(ctx, bson.M{"_id": "web_push"}).Decode(&after); err != nil {
		t.Fatal(err)
	}
	if after.Enabled || after.Generation != "original-generation" || !after.Cutoff.Equal(cutoff) {
		t.Fatalf("refused enable changed control: %+v", after)
	}
}

func TestIntegrationPushRejectsNarrowSlotIndex(t *testing.T) {
	ctx := ctxT(t)
	db := newDB(t)
	s := New(db)
	if err := s.MigratePush(ctx); err != nil {
		t.Fatal(err)
	}
	owner := sha256.Sum256([]byte("fixture-owner"))
	existing, err := s.ReservePush(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := s.PutPush(ctx, existing, owner, httpapi.PushSubscription{}); !ok || err != nil {
		t.Fatalf("initial put: %v %v", ok, err)
	}
	if err := db.RunCommand(ctx, bson.D{{Key: "dropIndexes", Value: pushCollection}, {Key: "index", Value: pushSlotIndex}}).Err(); err != nil {
		t.Fatal(err)
	}
	coll := db.Collection(pushCollection)
	if _, err := coll.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys:    bson.D{{Key: "slot", Value: 1}},
		Options: options.Index().SetName(pushSlotIndex).SetUnique(true).SetPartialFilterExpression(bson.M{"slot": bson.M{"$exists": true, "$gt": 0}}),
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.PushReady(ctx); err == nil {
		t.Fatal("narrow slot index marked ready")
	}
	const absent = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	if ok, err := s.CancelPush(ctx, absent, owner); !ok || err != nil {
		t.Fatalf("missing ID cancellation under narrow index: %v %v", ok, err)
	}
	if _, err := s.ReservePush(ctx, owner); err == nil {
		t.Fatal("reserve under narrow index")
	}
	if n, err := coll.CountDocuments(ctx, bson.M{"_id": absent}); n != 0 || err != nil {
		t.Fatalf("unexpected missing ID tombstones: %d %v", n, err)
	}
	if ok, err := s.CancelPush(ctx, existing, owner); !ok || err != nil {
		t.Fatalf("existing owner revoke under narrow index: %v %v", ok, err)
	}
}

func TestIntegrationPushRejectsBrokenReservationTTL(t *testing.T) {
	for _, tc := range []struct {
		name  string
		index *mongo.IndexModel
	}{
		{"missing", nil},
		{"expiry", &mongo.IndexModel{Keys: bson.D{{Key: "reservation_expires_at", Value: 1}}, Options: options.Index().SetName(pushReservationTTLIndex).SetExpireAfterSeconds(1)}},
		{"partial", &mongo.IndexModel{Keys: bson.D{{Key: "reservation_expires_at", Value: 1}}, Options: options.Index().SetName(pushReservationTTLIndex).SetExpireAfterSeconds(0).SetPartialFilterExpression(bson.M{"slot": bson.M{"$gt": 1}})}},
		{"unique", &mongo.IndexModel{Keys: bson.D{{Key: "reservation_expires_at", Value: 1}}, Options: options.Index().SetName(pushReservationTTLIndex).SetExpireAfterSeconds(0).SetUnique(true)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := ctxT(t)
			db := newDB(t)
			s := New(db)
			if err := s.MigratePush(ctx); err != nil {
				t.Fatal(err)
			}
			owner := sha256.Sum256([]byte("owner"))
			id, err := s.ReservePush(ctx, owner)
			if err != nil {
				t.Fatal(err)
			}
			if ok, err := s.PutPush(ctx, id, owner, httpapi.PushSubscription{}); !ok || err != nil {
				t.Fatalf("activate: %v %v", ok, err)
			}
			if err := db.Collection(pushCollection).Indexes().DropOne(ctx, pushReservationTTLIndex); err != nil {
				t.Fatal(err)
			}
			if tc.index != nil {
				if _, err := db.Collection(pushCollection).Indexes().CreateOne(ctx, *tc.index); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.PushReady(ctx); err == nil {
				t.Fatal("broken TTL accepted")
			}
			if _, err := s.ReservePush(ctx, owner); err == nil {
				t.Fatal("reservation accepted with broken TTL")
			}
			if err := s.PushManagedReady(ctx); err != nil {
				t.Fatal(err)
			}
			if ok, err := s.CancelPush(ctx, id, owner); !ok || err != nil {
				t.Fatalf("revoke: %v %v", ok, err)
			}
			if tc.index != nil {
				if err := s.MigratePush(ctx); err == nil {
					t.Fatal("migration accepted broken TTL")
				}
			}
		})
	}
}
