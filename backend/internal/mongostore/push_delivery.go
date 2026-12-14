package mongostore

import (
	"context"
	"errors"
	"time"

	"awasgempa/backend/internal/push"
	"awasgempa/backend/internal/quake"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// PushRepository adapts Store: Store.List already implements the quake API.
type PushRepository struct{ *Store }

func (s *Store) PushRepository() *PushRepository { return &PushRepository{Store: s} }

var _ push.Repository = (*PushRepository)(nil)

func (s *Store) PushControl(ctx context.Context) (push.Control, error) {
	var d struct {
		Enabled             bool      `bson:"enabled"`
		Generation          string    `bson:"generation"`
		BaselineRunKey      string    `bson:"baseline_run_key"`
		Cutoff              time.Time `bson:"cutoff_at"`
		BaselineIntervalEnd time.Time `bson:"baseline_interval_end"`
	}
	err := s.db.Collection("push_control").FindOne(ctx, bson.M{"_id": "web_push"}).Decode(&d)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return push.Control{}, nil
	}
	if err != nil {
		return push.Control{}, mapErr(err)
	}
	return push.Control{Enabled: d.Enabled, Generation: d.Generation, BaselineRunKey: d.BaselineRunKey, Cutoff: d.Cutoff, BaselineIntervalEnd: d.BaselineIntervalEnd}, nil
}
func (s *Store) PushEventIDs(ctx context.Context, generation string, now time.Time, after string, limit int) ([]string, error) {
	if generation == "" || limit < 1 {
		return nil, quake.ErrUnavailable
	}
	if limit > 100 {
		limit = 100
	}
	filter := bson.M{"push_candidate.generation": generation, "push_candidate.expires_at": bson.M{"$gt": now}, "event_id": bson.M{"$gt": after}}
	cur, err := s.eq.Find(ctx, filter, options.Find().SetSort(bson.D{{Key: "event_id", Value: 1}}).SetCollation(simpleCollation()).SetLimit(int64(limit)).SetProjection(bson.M{"_id": 0, "event_id": 1}))
	if err != nil {
		return nil, mapErr(err)
	}
	defer cur.Close(ctx)
	ids := make([]string, 0, limit)
	for cur.Next(ctx) {
		var d struct {
			ID string `bson:"event_id"`
		}
		if cur.Decode(&d) != nil || d.ID == "" {
			return nil, quake.ErrUnavailable
		}
		ids = append(ids, d.ID)
	}
	if err := cur.Err(); err != nil {
		return nil, mapErr(err)
	}
	return ids, nil
}
func (p *PushRepository) List(ctx context.Context, eventID, after string, limit int) ([]string, string, error) {
	if limit < 1 {
		return nil, "", quake.ErrUnavailable
	}
	if limit > push.MaxBatch {
		limit = push.MaxBatch
	}
	if err := p.PushReady(ctx); err != nil {
		return nil, "", err
	}
	coll := p.db.Collection(pushCollection)
	filter := bson.M{"revoked": bson.M{"$ne": true}, "payload": bson.M{"$exists": true, "$ne": nil}, "_id": bson.M{"$gt": after}}
	cur, err := coll.Find(ctx, filter, options.Find().SetHint(pushLiveIndex).SetSort(bson.D{{Key: "_id", Value: 1}}).SetCollation(simpleCollation()).SetLimit(int64(limit+1)).SetProjection(bson.M{"_id": 1}))
	if err != nil {
		return nil, "", mapErr(err)
	}
	defer cur.Close(ctx)
	ids := make([]string, 0, limit+1)
	for cur.Next(ctx) {
		var d struct {
			ID string `bson:"_id"`
		}
		if cur.Decode(&d) != nil || d.ID == "" {
			return nil, "", quake.ErrUnavailable
		}
		ids = append(ids, d.ID)
	}
	if err := cur.Err(); err != nil {
		return nil, "", mapErr(err)
	}
	next := ""
	if len(ids) > limit {
		ids = ids[:limit]
		next = ids[len(ids)-1]
	}
	return ids, next, nil
}
func (s *Store) Snapshot(ctx context.Context, eventID, id string) (push.Snapshot, error) {
	var out push.Snapshot
	var raw bson.Raw
	err := s.eq.FindOne(ctx, bson.M{"event_id": eventID}, options.FindOne().SetCollation(simpleCollation())).Decode(&raw)
	if err != nil && !errors.Is(err, mongo.ErrNoDocuments) {
		return out, mapErr(err)
	}
	var d storedDoc
	var candidate struct {
		Candidate struct {
			Version    int       `bson:"version"`
			Generation string    `bson:"generation"`
			RunKey     string    `bson:"run_key"`
			OccurredAt time.Time `bson:"occurred_at"`
			ExpiresAt  time.Time `bson:"expires_at"`
		} `bson:"push_candidate"`
	}
	if err == nil && bson.Unmarshal(raw, &d) == nil && bson.Unmarshal(raw, &candidate) == nil {
		if q, e := d.toEarthquake(); e == nil {
			c := candidate.Candidate
			out.Candidate = push.Candidate{Version: c.Version, Generation: c.Generation, RunKey: c.RunKey, EventID: q.EventID, OccurredAt: c.OccurredAt, ExpiresAt: c.ExpiresAt, Lat: q.Location.Coordinates[1], Lon: q.Location.Coordinates[0], Magnitude: q.Magnitude}
		}
	}
	if out.Candidate.RunKey != "" {
		var r struct {
			ID          string    `bson:"_id"`
			Generation  string    `bson:"generation"`
			State       string    `bson:"state"`
			IntervalEnd time.Time `bson:"scheduled_interval_end"`
			FetchedAt   time.Time `bson:"fetched_at"`
			CompletedAt time.Time `bson:"completed_at"`
		}
		err = s.db.Collection("push_live_runs").FindOne(ctx, bson.M{"_id": out.Candidate.RunKey}).Decode(&r)
		if err == nil {
			out.Run = push.Run{Key: r.ID, Generation: r.Generation, State: r.State, IntervalEnd: r.IntervalEnd, FetchedAt: r.FetchedAt, CompletedAt: r.CompletedAt}
		} else if !errors.Is(err, mongo.ErrNoDocuments) {
			return out, mapErr(err)
		}
	}
	sub, err := s.pushRead(ctx, id)
	if err != nil && !errors.Is(err, mongo.ErrNoDocuments) {
		return out, mapErr(err)
	}
	if err == nil && sub.Payload != nil && !sub.Revoked && sub.Slot >= 1 && sub.Slot <= 100 && sub.ReservationExpiresAt == nil {
		v := sub.Payload
		i := push.Installation{ID: sub.ID, Revision: sub.Revision, Revoked: sub.Revoked, Endpoint: v.Subscription.Endpoint, P256DH: v.Subscription.Keys.P256DH, Auth: v.Subscription.Keys.Auth, ConsentVersion: v.ConsentVersion, Lat: v.Place.Lat, Lon: v.Place.Lon, RadiusKM: v.Place.RadiusKM, MinMagnitude: v.Place.MinMagnitude}
		if v.Subscription.ExpirationTimeMS != nil {
			i.ExpiresAt = time.UnixMilli(*v.Subscription.ExpirationTimeMS)
		}
		out.Installation = i
	}
	out.Control, err = s.PushControl(ctx)
	return out, err
}

type pushLimit struct {
	Times   []time.Time `bson:"times"`
	Version int64       `bson:"version"`
}

func (s *Store) reservePush(ctx context.Context, id string, now time.Time) (bool, error) {
	coll := s.db.Collection("push_limits")
	for tries := 0; tries < 32; tries++ {
		var d pushLimit
		err := coll.FindOne(ctx, bson.M{"_id": id}).Decode(&d)
		if errors.Is(err, mongo.ErrNoDocuments) {
			_, err = coll.InsertOne(ctx, bson.M{"_id": id, "times": bson.A{now}, "version": int64(1), "purge_at": now.Add(2 * time.Hour)})
			if err == nil {
				return true, nil
			}
			if mongo.IsDuplicateKeyError(err) {
				continue
			}
			return false, mapErr(err)
		}
		if err != nil {
			return false, mapErr(err)
		}
		if d.Version < 1 || len(d.Times) > push.MaxPerHour {
			return false, quake.ErrUnavailable
		}
		times := make([]time.Time, 0, 3)
		for _, t := range d.Times {
			if t.After(now.Add(-time.Hour)) {
				times = append(times, t)
			}
		}
		if len(times) >= push.MaxPerHour {
			return false, nil
		}
		times = append(times, now)
		r, err := coll.UpdateOne(ctx, bson.M{"_id": id, "version": d.Version}, bson.M{"$set": bson.M{"times": times, "purge_at": now.Add(2 * time.Hour)}, "$inc": bson.M{"version": 1}})
		if err != nil {
			return false, mapErr(err)
		}
		if r.MatchedCount == 1 {
			return true, nil
		}
	}
	return false, quake.ErrUnavailable
}
func (s *Store) Claim(ctx context.Context, key, eventID, id string, now time.Time) (push.Claim, bool, error) {
	if id == "" || eventID == "" || key != push.DeliveryKey(eventID, id) {
		return push.Claim{}, false, quake.ErrUnavailable
	}
	coll := s.db.Collection("push_deliveries")
	claim := push.Claim{Key: key, Attempt: 1}
	_, err := coll.InsertOne(ctx, bson.M{"_id": key, "attempt": 1, "status": push.Unknown, "purge_at": now.Add(24 * time.Hour)})
	if mongo.IsDuplicateKeyError(err) {
		var d struct {
			Attempt int `bson:"attempt"`
		}
		err = coll.FindOneAndUpdate(ctx, bson.M{"_id": key, "status": push.Retry, "next_attempt": bson.M{"$lte": now}, "attempt": bson.M{"$lt": push.MaxAttempts}}, bson.M{"$inc": bson.M{"attempt": 1}, "$set": bson.M{"status": push.Unknown, "purge_at": now.Add(24 * time.Hour)}, "$unset": bson.M{"next_attempt": "", "finished_at": ""}}, options.FindOneAndUpdate().SetReturnDocument(options.After)).Decode(&d)
		if errors.Is(err, mongo.ErrNoDocuments) {
			return push.Claim{}, false, nil
		}
		claim.Attempt = d.Attempt
	}
	if err != nil {
		return push.Claim{}, false, mapErr(err)
	}
	allowed, err := s.reservePush(ctx, id, now)
	if err != nil {
		return push.Claim{}, false, err
	}
	if !allowed {
		err = s.Finish(ctx, claim, push.Result{Key: key, Attempt: claim.Attempt, Status: push.Suppressed}, "", "")
		return push.Claim{}, false, err
	}
	return claim, true, nil
}
func (s *Store) Finish(ctx context.Context, c push.Claim, r push.Result, id, revision string) error {
	if c.Key == "" || c.Attempt < 1 || c.Attempt > push.MaxAttempts || r.Key != c.Key || r.Attempt != c.Attempt {
		return quake.ErrUnavailable
	}
	switch r.Status {
	case push.Accepted, push.Expired, push.Retry, push.Unknown, push.Suppressed:
	default:
		return quake.ErrUnavailable
	}
	if r.Status == push.Retry && (r.NextAttempt.IsZero() || c.Attempt >= push.MaxAttempts) {
		return quake.ErrUnavailable
	}
	coll := s.db.Collection("push_deliveries")
	filter := bson.M{"_id": c.Key, "attempt": c.Attempt, "status": push.Unknown, "finished_at": bson.M{"$exists": false}}
	if r.Status == push.Expired {
		if id == "" || revision == "" {
			return quake.ErrUnavailable
		}
		locked, err := coll.UpdateOne(ctx, filter, bson.M{"$set": bson.M{"status": "expiring"}})
		if err != nil {
			return mapErr(err)
		}
		if locked.MatchedCount != 1 {
			return quake.ErrUnavailable
		}
		_, err = s.db.Collection(pushCollection).UpdateOne(ctx, bson.M{"_id": id, "revision": revision, "revoked": bson.M{"$ne": true}}, bson.M{"$set": bson.M{"revoked": true}, "$unset": bson.M{"payload": "", "slot": "", "revision": ""}})
		if err != nil {
			return mapErr(err)
		}
		filter["status"] = "expiring"
	}
	set := bson.M{"status": r.Status, "http_status": r.HTTPStatus, "finished_at": time.Now()}
	update := bson.M{"$set": set}
	if r.Status == push.Retry {
		set["next_attempt"] = r.NextAttempt
	} else {
		update["$unset"] = bson.M{"next_attempt": ""}
	}
	res, err := coll.UpdateOne(ctx, filter, update)
	if err != nil {
		return mapErr(err)
	}
	if res.MatchedCount != 1 {
		return quake.ErrUnavailable
	}
	return nil
}
