package mongostore

import (
	"go.mongodb.org/mongo-driver/v2/bson"
	"testing"
)

func TestPushTombstoneContainsOnlyOwnership(t *testing.T) {
	var hash [32]byte
	hash[0] = 1
	d := pushDoc{ID: "installation", TokenHash: append([]byte(nil), hash[:]...), Revoked: true}
	if !pushOwn(d, hash) {
		t.Fatal("owner not recognized")
	}
	hash[1] = 1
	if pushOwn(d, hash) {
		t.Fatal("wrong owner recognized")
	}
	encoded, err := bson.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	var doc bson.M
	if err = bson.Unmarshal(encoded, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc) != 3 || doc["_id"] != "installation" || doc["revoked"] != true {
		t.Fatalf("unexpected tombstone fields: %v", doc)
	}
}
