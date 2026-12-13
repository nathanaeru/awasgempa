package mongostore

import (
	"context"
	"time"

	"awasgempa/backend/internal/quake"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

const pushSlotIndex = "push_slot_v1"
const pushLiveIndex = "push_live_id_slot_v1"
const pushReservationTTLIndex = "push_reservation_expiry_v1"

func (s *Store) MigratePush(ctx context.Context) error {
	specs := []struct {
		collection string
		index      mongo.IndexModel
	}{
		{pushCollection, mongo.IndexModel{Keys: bson.D{{Key: "slot", Value: 1}}, Options: options.Index().SetName(pushSlotIndex).SetUnique(true).SetPartialFilterExpression(bson.M{"slot": bson.M{"$exists": true}}).SetCollation(simpleCollation())}},
		{pushCollection, mongo.IndexModel{Keys: bson.D{{Key: "_id", Value: 1}, {Key: "slot", Value: 1}}, Options: options.Index().SetName(pushLiveIndex).SetPartialFilterExpression(bson.M{"payload": bson.M{"$exists": true}}).SetCollation(simpleCollation())}},
		{pushCollection, mongo.IndexModel{Keys: bson.D{{Key: "reservation_expires_at", Value: 1}}, Options: options.Index().SetName(pushReservationTTLIndex).SetExpireAfterSeconds(0)}},
		{"push_deliveries", pushTTLIndex("push_delivery_expiry_v1")},
		{"push_limits", pushTTLIndex("push_limit_expiry_v1")},
		{earthquakesColl, mongo.IndexModel{Keys: bson.D{{Key: "push_candidate.generation", Value: 1}, {Key: "event_id", Value: 1}, {Key: "push_candidate.expires_at", Value: 1}}, Options: options.Index().SetName("push_candidate_scan_v1").SetPartialFilterExpression(bson.M{"push_candidate.generation": bson.M{"$exists": true}}).SetCollation(simpleCollation())}},
	}
	for _, spec := range specs {
		if _, err := s.db.Collection(spec.collection).Indexes().CreateOne(ctx, spec.index); err != nil {
			return mapErr(err)
		}
	}
	_, err := s.db.Collection("push_worker_lease").UpdateOne(ctx, bson.M{"_id": "singleton"}, bson.M{"$setOnInsert": bson.M{"until": time.Unix(0, 0)}}, options.UpdateOne().SetUpsert(true))
	if err != nil {
		return mapErr(err)
	}
	_, err = s.db.Collection(schemaColl).UpdateOne(ctx, bson.M{"_id": "web_push_v1"}, bson.M{"$set": bson.M{"version": 1}}, options.UpdateOne().SetUpsert(true))
	return mapErr(err)
}

func pushTTLIndex(name string) mongo.IndexModel {
	return mongo.IndexModel{Keys: bson.D{{Key: "purge_at", Value: 1}}, Options: options.Index().SetName(name).SetExpireAfterSeconds(0)}
}

func (s *Store) AcquirePushWorker(ctx context.Context, owner string) (bool, error) {
	if owner == "" {
		return false, quake.ErrUnavailable
	}
	filter := bson.M{"_id": "singleton", "$or": bson.A{
		bson.M{"owner": owner}, bson.M{"$expr": bson.M{"$lte": bson.A{"$until", "$$NOW"}}},
	}}
	update := mongo.Pipeline{bson.D{{Key: "$set", Value: bson.M{"owner": owner, "until": bson.M{"$add": bson.A{"$$NOW", 45000}}}}}}
	res, err := s.db.Collection("push_worker_lease").UpdateOne(ctx, filter, update)
	if err != nil {
		return false, mapErr(err)
	}
	return res.MatchedCount == 1, nil
}

// PushManagedReady verifies that push storage was initialized and is reachable.
func (s *Store) PushManagedReady(ctx context.Context) error {
	if err := s.db.Collection(schemaColl).FindOne(ctx, bson.M{"_id": "web_push_v1", "version": 1}).Err(); err != nil {
		return mapErr(err)
	}
	return nil
}

func (s *Store) PushReady(ctx context.Context) error {
	if err := s.PushManagedReady(ctx); err != nil {
		return err
	}
	cur, err := s.db.Collection(pushCollection).Indexes().List(ctx)
	if err != nil {
		return mapErr(err)
	}
	defer cur.Close(ctx)
	slotOK, ttlOK, liveOK := false, false, false
	for cur.Next(ctx) {
		var v struct {
			Name      string `bson:"name"`
			Key       bson.D `bson:"key"`
			Unique    bool   `bson:"unique"`
			Partial   bson.D `bson:"partialFilterExpression"`
			Expiry    *int64 `bson:"expireAfterSeconds"`
			Sparse    bool   `bson:"sparse"`
			Hidden    bool   `bson:"hidden"`
			Collation bson.M `bson:"collation"`
		}
		if err := cur.Decode(&v); err != nil {
			return mapErr(err)
		}
		if v.Name == pushSlotIndex && v.Unique && len(v.Key) == 1 && v.Key[0].Key == "slot" && v.Key[0].Value == int32(1) && len(v.Partial) == 1 && v.Partial[0].Key == "slot" {
			if slot, ok := v.Partial[0].Value.(bson.D); ok && len(slot) == 1 && slot[0].Key == "$exists" && slot[0].Value == true {
				slotOK = !v.Hidden && !v.Sparse && v.Expiry == nil && (len(v.Collation) == 0 || len(v.Collation) == 1 && v.Collation["locale"] == "simple")
			}
		}
		if v.Name == pushLiveIndex && !v.Unique && !v.Hidden && !v.Sparse && v.Expiry == nil && len(v.Key) == 2 && v.Key[0].Key == "_id" && v.Key[0].Value == int32(1) && v.Key[1].Key == "slot" && v.Key[1].Value == int32(1) && len(v.Partial) == 1 && v.Partial[0].Key == "payload" && (len(v.Collation) == 0 || len(v.Collation) == 1 && v.Collation["locale"] == "simple") {
			if value, ok := v.Partial[0].Value.(bson.D); ok && len(value) == 1 && value[0].Key == "$exists" && value[0].Value == true {
				liveOK = true
			}
		}
		if v.Name == pushReservationTTLIndex && len(v.Key) == 1 && v.Key[0].Key == "reservation_expires_at" && v.Key[0].Value == int32(1) && v.Expiry != nil && *v.Expiry == 0 && !v.Unique && !v.Sparse && !v.Hidden && len(v.Partial) == 0 {
			ttlOK = true
		}
	}
	if err := cur.Err(); err != nil {
		return mapErr(err)
	}
	if !slotOK || !ttlOK || !liveOK {
		return quake.ErrUnavailable
	}
	return s.checkPushLiveRows(ctx)
}

// The partial index excludes historical tombstones and bounds this scan to 101
// payload-bearing documents, including one sentinel for corrupted capacity.
func (s *Store) checkPushLiveRows(ctx context.Context) error {
	cur, err := s.db.Collection(pushCollection).Find(ctx, bson.M{"payload": bson.M{"$exists": true}}, options.Find().SetHint(pushLiveIndex).SetCollation(simpleCollation()).SetLimit(101).SetProjection(bson.M{"_id": 1, "slot": 1, "payload": 1, "revoked": 1, "reservation_expires_at": 1}))
	if err != nil {
		return mapErr(err)
	}
	defer cur.Close(ctx)
	n := 0
	for cur.Next(ctx) {
		n++
		if n > 100 {
			return quake.ErrUnavailable
		}
		var raw bson.Raw
		if err := cur.Decode(&raw); err != nil {
			return quake.ErrUnavailable
		}
		id, slot, payload, revoked, expiry := raw.Lookup("_id"), raw.Lookup("slot"), raw.Lookup("payload"), raw.Lookup("revoked"), raw.Lookup("reservation_expires_at")
		if id.Type != bson.TypeString || id.StringValue() == "" || payload.Type != bson.TypeEmbeddedDocument || (revoked.Type != 0 && revoked.Type != bson.TypeBoolean) || expiry.Type != 0 {
			return quake.ErrUnavailable
		}
		var value int64
		switch slot.Type {
		case bson.TypeInt32:
			value = int64(slot.Int32())
		case bson.TypeInt64:
			value = slot.Int64()
		default:
			return quake.ErrUnavailable
		}
		if value < 1 || value > 100 {
			return quake.ErrUnavailable
		}
		var d pushDoc
		if bson.Unmarshal(raw, &d) != nil || d.Payload == nil {
			return quake.ErrUnavailable
		}
	}
	return mapErr(cur.Err())
}

// SetPushControl begins a new silent baseline only when changing from off to on.
func (s *Store) SetPushControl(ctx context.Context, enabled bool, generation string, now time.Time) error {
	ctl := s.db.Collection("push_control")
	if !enabled {
		_, err := ctl.UpdateOne(ctx, bson.M{"_id": "web_push"}, bson.M{"$set": bson.M{"enabled": false}}, options.UpdateOne().SetUpsert(true))
		return mapErr(err)
	}
	if err := s.PushReady(ctx); err != nil {
		return err
	}
	if generation == "" || now.IsZero() {
		return quake.ErrUnavailable
	}
	_, err := ctl.UpdateOne(ctx, bson.M{"_id": "web_push", "enabled": bson.M{"$ne": true}}, bson.M{"$set": bson.M{"enabled": true, "generation": generation, "cutoff_at": now}, "$unset": bson.M{"baseline_run_key": "", "baseline_interval_end": "", "baseline_claim_interval_end": ""}}, options.UpdateOne().SetUpsert(true))
	if mongo.IsDuplicateKeyError(err) {
		ctl, readErr := s.PushControl(ctx)
		if readErr == nil && ctl.Enabled && ctl.Generation != "" && !ctl.Cutoff.IsZero() {
			return nil
		}
		return quake.ErrUnavailable
	}
	return mapErr(err)
}
