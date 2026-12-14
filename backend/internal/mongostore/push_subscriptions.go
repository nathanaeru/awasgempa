package mongostore

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"awasgempa/backend/internal/httpapi"
	"awasgempa/backend/internal/quake"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
)

const pushCollection = "push_subscriptions"

type pushDoc struct {
	ID                   string                    `bson:"_id"`
	TokenHash            []byte                    `bson:"token_hash"`
	Revoked              bool                      `bson:"revoked,omitempty"`
	Payload              *httpapi.PushSubscription `bson:"payload,omitempty"`
	Revision             string                    `bson:"revision,omitempty"`
	Slot                 int                       `bson:"slot,omitempty"`
	ReservationExpiresAt *time.Time                `bson:"reservation_expires_at,omitempty"`
}

func (s *Store) pushRead(ctx context.Context, id string) (pushDoc, error) {
	var d pushDoc
	err := s.db.Collection(pushCollection).FindOne(ctx, bson.M{"_id": id}).Decode(&d)
	return d, err
}
func pushOwn(d pushDoc, hash [32]byte) bool {
	return subtle.ConstantTimeCompare(d.TokenHash, hash[:]) == 1
}
func pushRevision() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", quake.ErrUnavailable
	}
	return hex.EncodeToString(b[:]), nil
}

func (s *Store) ReservePush(ctx context.Context, hash [32]byte) (string, error) {
	if err := s.PushReady(ctx); err != nil {
		return "", err
	}
	coll := s.db.Collection(pushCollection)
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", quake.ErrUnavailable
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	id := fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
	expires := time.Now().UTC().Add(5 * time.Minute)
	for slot := 1; slot <= 100; slot++ {
		if err := ctx.Err(); err != nil {
			return "", mapErr(err)
		}
		_, err := coll.InsertOne(ctx, pushDoc{ID: id, TokenHash: hash[:], Slot: slot, ReservationExpiresAt: &expires})
		if err == nil {
			return id, nil
		}
		if !mongo.IsDuplicateKeyError(err) {
			return "", mapErr(err)
		}
	}
	return "", quake.ErrUnavailable
}

func (s *Store) PutPush(ctx context.Context, id string, hash [32]byte, p httpapi.PushSubscription) (bool, error) {
	d, err := s.pushRead(ctx, id)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return false, nil
	}
	if err != nil {
		return false, mapErr(err)
	}
	if !pushOwn(d, hash) || d.Revoked {
		return false, nil
	}
	if d.Slot < 1 || d.Slot > 100 {
		return false, quake.ErrUnavailable
	}
	revision, err := pushRevision()
	if err != nil {
		return false, err
	}
	// The database clock and conditional update prevent an expired reservation from being revived.
	filter := bson.M{"_id": id, "token_hash": hash[:], "revoked": bson.M{"$ne": true}, "slot": bson.M{"$gte": 1, "$lte": 100}, "$or": bson.A{
		bson.M{"payload": bson.M{"$exists": true, "$ne": nil}, "reservation_expires_at": bson.M{"$exists": false}},
		bson.M{"payload": bson.M{"$exists": false}, "reservation_expires_at": bson.M{"$type": "date"}, "$expr": bson.M{"$gt": bson.A{"$reservation_expires_at", "$$NOW"}}},
	}}
	r, err := s.db.Collection(pushCollection).UpdateOne(ctx, filter, bson.M{"$set": bson.M{"payload": p, "revision": revision}, "$unset": bson.M{"reservation_expires_at": ""}})
	if err != nil {
		return false, mapErr(err)
	}
	return r.MatchedCount == 1, nil
}
func (s *Store) DeletePush(ctx context.Context, id string, hash [32]byte) (bool, error) {
	d, e := s.pushRead(ctx, id)
	if errors.Is(e, mongo.ErrNoDocuments) {
		return false, nil
	}
	if e != nil {
		return false, mapErr(e)
	}
	if !pushOwn(d, hash) {
		return false, nil
	}
	if d.Revoked {
		return true, nil
	}
	if d.Payload == nil && d.ReservationExpiresAt != nil {
		r, err := s.db.Collection(pushCollection).DeleteOne(ctx, bson.M{"_id": id, "token_hash": hash[:], "revoked": bson.M{"$ne": true}, "payload": bson.M{"$exists": false}, "reservation_expires_at": bson.M{"$type": "date"}})
		if err != nil {
			return false, mapErr(err)
		}
		if r.DeletedCount == 1 {
			return true, nil
		}
	}
	r, e := s.db.Collection(pushCollection).ReplaceOne(ctx, bson.M{"_id": id, "token_hash": hash[:]}, pushDoc{ID: id, TokenHash: hash[:], Revoked: true})
	if e != nil {
		return false, mapErr(e)
	}
	return r.MatchedCount == 1, nil
}

func (s *Store) CancelPush(ctx context.Context, id string, hash [32]byte) (bool, error) {
	coll := s.db.Collection(pushCollection)
	d, err := s.pushRead(ctx, id)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return true, nil
	}
	if err != nil {
		return false, mapErr(err)
	}
	if !pushOwn(d, hash) {
		return false, nil
	}
	if d.Revoked {
		return true, nil
	}
	if d.Payload == nil && d.ReservationExpiresAt != nil {
		r, err := coll.DeleteOne(ctx, bson.M{"_id": id, "token_hash": hash[:], "revoked": bson.M{"$ne": true}, "payload": bson.M{"$exists": false}, "reservation_expires_at": bson.M{"$type": "date"}})
		if err != nil {
			return false, mapErr(err)
		}
		if r.DeletedCount == 1 {
			return true, nil
		}
	}
	ok, err := s.DeletePush(ctx, id, hash)
	if err != nil || ok {
		return ok, err
	}
	_, err = s.pushRead(ctx, id)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return true, nil
	}
	if err != nil {
		return false, mapErr(err)
	}
	return false, nil
}
