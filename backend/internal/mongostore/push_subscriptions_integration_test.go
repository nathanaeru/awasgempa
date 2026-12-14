//go:build integration

package mongostore

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"regexp"
	"testing"
	"time"

	"awasgempa/backend/internal/httpapi"
	"awasgempa/backend/internal/quake"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
)

func setupPushSlotIndex(t *testing.T, db *mongo.Database) {
	t.Helper()
	if err := New(db).MigratePush(ctxT(t)); err != nil {
		t.Fatal(err)
	}
}

func TestIntegrationPushReservations(t *testing.T) {
	ctx := ctxT(t)
	db := newDB(t)
	setupPushSlotIndex(t, db)
	s := New(db)
	owner := sha256.Sum256([]byte("owner"))
	other := sha256.Sum256([]byte("other"))
	coll := db.Collection(pushCollection)
	for i := 0; i < 150; i++ {
		if ok, err := s.CancelPush(ctx, fmt.Sprintf("missing-%d", i), owner); !ok || err != nil {
			t.Fatalf("missing cancel: %v %v", ok, err)
		}
	}
	if n, err := coll.CountDocuments(ctx, bson.M{}); n != 0 || err != nil {
		t.Fatalf("missing cancels wrote rows: %d %v", n, err)
	}
	if ok, err := s.PutPush(ctx, "unknown", owner, httpapi.PushSubscription{}); ok || err != nil {
		t.Fatalf("unknown put: %v %v", ok, err)
	}
	unused, err := s.ReservePush(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := s.DeletePush(ctx, unused, other); ok || err != nil {
		t.Fatalf("foreign unused delete: %v %v", ok, err)
	}
	if ok, err := s.DeletePush(ctx, unused, owner); !ok || err != nil {
		t.Fatalf("unused delete: %v %v", ok, err)
	}
	if n, err := coll.CountDocuments(ctx, bson.M{"_id": unused}); n != 0 || err != nil {
		t.Fatalf("unused reservation retained: %d %v", n, err)
	}
	if ok, err := s.DeletePush(ctx, unused, owner); ok || err != nil {
		t.Fatalf("missing delete: %v %v", ok, err)
	}
	id, err := s.ReservePush(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`).MatchString(id) {
		t.Fatalf("bad UUID: %q", id)
	}
	var d bson.M
	if err := coll.FindOne(ctx, bson.M{"_id": id}).Decode(&d); err != nil {
		t.Fatal(err)
	}
	if len(d) != 4 || d["token_hash"] == nil || d["slot"] == nil || d["reservation_expires_at"] == nil {
		t.Fatalf("reservation shape: %v", d)
	}
	ids, _, err := s.PushRepository().List(ctx, "event", "", 100)
	if err != nil || len(ids) != 0 {
		t.Fatalf("reservation appeared in delivery: %v %v", ids, err)
	}
	if ok, err := s.PutPush(ctx, id, other, httpapi.PushSubscription{}); ok || err != nil {
		t.Fatalf("foreign put: %v %v", ok, err)
	}
	if ok, err := s.CancelPush(ctx, id, other); ok || err != nil {
		t.Fatalf("foreign cancel: %v %v", ok, err)
	}
	if ok, err := s.PutPush(ctx, id, owner, httpapi.PushSubscription{}); !ok || err != nil {
		t.Fatalf("activate: %v %v", ok, err)
	}
	d = nil
	if err := coll.FindOne(ctx, bson.M{"_id": id}).Decode(&d); err != nil {
		t.Fatal(err)
	}
	if d["reservation_expires_at"] != nil || d["payload"] == nil {
		t.Fatalf("activation: %v", d)
	}
	if ok, err := s.PutPush(ctx, id, owner, httpapi.PushSubscription{}); !ok || err != nil {
		t.Fatalf("update: %v %v", ok, err)
	}
	if ok, err := s.DeletePush(ctx, id, other); ok || err != nil {
		t.Fatalf("foreign delete: %v %v", ok, err)
	}
	if ok, err := s.CancelPush(ctx, id, owner); !ok || err != nil {
		t.Fatalf("active cancel: %v %v", ok, err)
	}
	if ok, err := s.DeletePush(ctx, id, owner); !ok || err != nil {
		t.Fatalf("active tombstone delete replay: %v %v", ok, err)
	}
	if ok, err := s.PutPush(ctx, id, owner, httpapi.PushSubscription{}); ok || err != nil {
		t.Fatalf("tombstone put: %v %v", ok, err)
	}
	var tomb bson.M
	if err := coll.FindOne(ctx, bson.M{"_id": id}).Decode(&tomb); err != nil || len(tomb) != 3 || tomb["revoked"] != true {
		t.Fatalf("tombstone: %v %v", tomb, err)
	}
	expired, err := s.ReservePush(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := coll.UpdateOne(ctx, bson.M{"_id": expired}, bson.M{"$set": bson.M{"reservation_expires_at": time.Now().Add(-time.Minute)}}); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.PutPush(ctx, expired, owner, httpapi.PushSubscription{}); ok || err != nil {
		t.Fatalf("expired put: %v %v", ok, err)
	}
	if ok, err := s.CancelPush(ctx, expired, owner); !ok || err != nil {
		t.Fatalf("expired cancel: %v %v", ok, err)
	}
	if ok, err := s.PutPush(ctx, expired, owner, httpapi.PushSubscription{}); ok || err != nil {
		t.Fatalf("removed put: %v %v", ok, err)
	}
}

func TestIntegrationPushCapacityAndCancelRace(t *testing.T) {
	ctx := ctxT(t)
	db := newDB(t)
	setupPushSlotIndex(t, db)
	s := New(db)
	owner := sha256.Sum256([]byte("owner"))
	for i := 0; i < 20; i++ {
		id, err := s.ReservePush(ctx, owner)
		if err != nil {
			t.Fatal(err)
		}
		start := make(chan struct{})
		done := make(chan error, 2)
		go func() { <-start; _, err := s.PutPush(ctx, id, owner, httpapi.PushSubscription{}); done <- err }()
		go func() {
			<-start
			ok, err := s.DeletePush(ctx, id, owner)
			if err == nil && !ok {
				err = errors.New("delete rejected")
			}
			done <- err
		}()
		close(start)
		for range 2 {
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		}
		if ok, err := s.PutPush(ctx, id, owner, httpapi.PushSubscription{}); ok || err != nil {
			t.Fatalf("late put: %v %v", ok, err)
		}
	}
	for i := 0; i < 100; i++ {
		if _, err := s.ReservePush(ctx, owner); err != nil {
			t.Fatalf("reserve %d: %v", i, err)
		}
	}
	if _, err := s.ReservePush(ctx, owner); !errors.Is(err, quake.ErrUnavailable) {
		t.Fatalf("overflow: %v", err)
	}
}
