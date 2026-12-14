//go:build integration

package mongostore

import (
	"crypto/sha256"
	"strconv"
	"testing"
	"time"

	"awasgempa/backend/internal/httpapi"
	"awasgempa/backend/internal/push"
)

func TestIntegrationPushClaimsAndRevision(t *testing.T) {
	ctx := ctxT(t)
	db := newDB(t)
	setupPushSlotIndex(t, db)
	s := New(db)
	hash := sha256.Sum256([]byte("owner"))
	id, err := s.ReservePush(ctx, hash)
	if err != nil {
		t.Fatal(err)
	}
	var sub httpapi.PushSubscription
	if ok, err := s.PutPush(ctx, id, hash, sub); !ok || err != nil {
		t.Fatalf("put: %v %v", ok, err)
	}
	old, err := s.pushRead(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	key := push.DeliveryKey("event", id)
	type result struct {
		c   push.Claim
		ok  bool
		err error
	}
	ch := make(chan result, 2)
	start := make(chan struct{})
	for range 2 {
		go func() { <-start; c, ok, err := s.Claim(ctx, key, "event", id, now); ch <- result{c, ok, err} }()
	}
	close(start)
	var claim push.Claim
	wins := 0
	for range 2 {
		r := <-ch
		if r.err != nil {
			t.Fatal(r.err)
		}
		if r.ok {
			wins++
			claim = r.c
		}
	}
	if wins != 1 {
		t.Fatalf("claim wins %d", wins)
	}
	if _, ok, err := s.Claim(ctx, key, "event", id, now); ok || err != nil {
		t.Fatalf("unknown replay %v %v", ok, err)
	}
	retryAt := now.Add(time.Minute)
	if err := s.Finish(ctx, claim, push.Result{Key: key, Attempt: 1, Status: push.Retry, NextAttempt: retryAt}, "", ""); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.Claim(ctx, key, "event", id, now); ok || err != nil {
		t.Fatalf("early retry %v %v", ok, err)
	}
	claim, ok, err := s.Claim(ctx, key, "event", id, retryAt)
	if err != nil || !ok || claim.Attempt != 2 {
		t.Fatalf("retry: %v %v %+v", ok, err, claim)
	}
	if ok, err := s.PutPush(ctx, id, hash, sub); !ok || err != nil {
		t.Fatalf("update: %v %v", ok, err)
	}
	current, err := s.pushRead(ctx, id)
	if err != nil || current.Revision == old.Revision {
		t.Fatal("revision not changed")
	}
	if err := s.Finish(ctx, claim, push.Result{Key: key, Attempt: 2, Status: push.Expired}, id, old.Revision); err != nil {
		t.Fatal(err)
	}
	current, err = s.pushRead(ctx, id)
	if err != nil || current.Revoked || current.Payload == nil {
		t.Fatal("stale expiry revoked updated subscription")
	}
	last := push.DeliveryKey("last allowed", id)
	claim, ok, err = s.Claim(ctx, last, "last allowed", id, retryAt)
	if err != nil || !ok {
		t.Fatalf("third send: %v %v", ok, err)
	}
	if err := s.Finish(ctx, claim, push.Result{Key: last, Attempt: 1, Status: push.Expired}, id, current.Revision); err != nil {
		t.Fatal(err)
	}
	current, err = s.pushRead(ctx, id)
	if err != nil || !current.Revoked || current.Payload != nil || current.Slot != 0 {
		t.Fatal("matching expiry did not remove active subscription data")
	}
	if _, ok, err := s.Claim(ctx, push.DeliveryKey("fourth", id), "fourth", id, retryAt); err != nil || ok {
		t.Fatalf("fourth hourly send: %v %v", ok, err)
	}
}

func TestIntegrationPushConcurrentHourlyCap(t *testing.T) {
	ctx := ctxT(t)
	s := New(newDB(t))
	now := time.Now()
	const installation = "fixture-only"
	type result struct {
		ok  bool
		err error
	}
	const requests = 8
	results := make(chan result, requests)
	start := make(chan struct{})
	for i := range requests {
		go func() {
			<-start
			event := strconv.Itoa(i)
			_, ok, err := s.Claim(ctx, push.DeliveryKey(event, installation), event, installation, now)
			results <- result{ok, err}
		}()
	}
	close(start)
	var allowed int
	for range requests {
		r := <-results
		if r.err != nil {
			t.Fatal(r.err)
		}
		if r.ok {
			allowed++
		}
	}
	if allowed != push.MaxPerHour {
		t.Fatalf("allowed %d attempts", allowed)
	}
	_, ok, err := s.Claim(ctx, push.DeliveryKey("new hour", installation), "new hour", installation, now.Add(time.Hour+time.Second))
	if !ok || err != nil {
		t.Fatalf("after rolling window: %v %v", ok, err)
	}
}
