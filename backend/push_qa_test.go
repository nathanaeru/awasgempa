//go:build pushqa

package main

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"awasgempa/backend/internal/httpapi"
	"awasgempa/backend/internal/mongostore"
	"awasgempa/backend/internal/push"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

const fixtureOrigin = "https://app.example.test"

type capturePush struct {
	messages      []push.Payload
	installations []string
}

func (c *capturePush) Send(_ context.Context, in push.Installation, payload []byte, ttl int) (int, time.Duration, error) {
	var p push.Payload
	if err := json.Unmarshal(payload, &p); err != nil {
		return 0, 0, err
	}
	if ttl < 1 || ttl > 600 {
		return 0, 0, io.ErrUnexpectedEOF
	}
	c.messages = append(c.messages, p)
	c.installations = append(c.installations, in.ID)
	return 201, 0, nil
}

func TestPushFixtureFromArchiveToDispatch(t *testing.T) {
	uri := os.Getenv("AWG_TEST_MONGO_URI")
	if uri != "mongodb://mongo:27017" {
		t.Fatal("run only with the disposable verify-push-qa.sh target")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	client, err := mongo.Connect(options.Client().ApplyURI(uri).SetServerSelectionTimeout(3 * time.Second))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Disconnect(context.Background())
	db := client.Database("earthquake_db")
	s := mongostore.New(db)
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if s.PushReady(ctx) == nil {
		t.Fatal("push ready before separate migration")
	}
	for range 2 {
		if err := s.MigratePush(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.PushReady(ctx); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.AcquirePushWorker(ctx, "fixture-first"); !ok || err != nil {
		t.Fatalf("first lease: %v %v", ok, err)
	}
	if ok, err := s.AcquirePushWorker(ctx, "fixture-second"); ok || err != nil {
		t.Fatalf("second lease: %v %v", ok, err)
	}

	private, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	public := base64.RawURLEncoding.EncodeToString(private.PublicKey().Bytes())
	t.Setenv("AWG_PUSH_ORIGIN", fixtureOrigin)
	t.Setenv("AWG_PUSH_ENROLLMENT", "on")
	t.Setenv("AWG_PUSH_PROVIDER_HOSTS", "push.example.test")
	t.Setenv("AWG_PUSH_VAPID_PUBLIC_KEY", public)
	api := httptest.NewServer(httpapi.New(httpapi.Options{Store: s, Ready: s.Ready, Push: enrollmentOptions(s)}))
	defer api.Close()
	request := func(method, path, token string, body []byte, want int) []byte {
		t.Helper()
		r, err := http.NewRequestWithContext(ctx, method, api.URL+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
			r.Header.Set("Origin", fixtureOrigin)
		}
		result, err := api.Client().Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer result.Body.Close()
		raw, err := io.ReadAll(io.LimitReader(result.Body, 10000))
		if err != nil {
			t.Fatal(err)
		}
		if result.StatusCode != want {
			t.Fatalf("%s %s: got %d want %d", method, path, result.StatusCode, want)
		}
		return raw
	}
	caps := request("GET", "/api/v1/capabilities", "", nil, 200)
	if !bytes.Contains(caps, []byte(`"web_push":true`)) || !bytes.Contains(caps, []byte(`"location_notifications":false`)) {
		t.Fatal("capability contract")
	}
	if raw := request("GET", "/api/v1/push/config", "", nil, 200); !bytes.Contains(raw, []byte(public)) {
		t.Fatal("config public key mismatch")
	}
	path := func(id string) string { return "/api/v1/push/subscriptions/" + id }
	owners := map[string]string{}
	var enrolled []string
	for _, lon := range []float64{106.82, 109, 106.82} {
		token := base64.RawURLEncoding.EncodeToString(randBytes(32))
		var reservation struct {
			Data struct {
				InstallationID string `json:"installation_id"`
			} `json:"data"`
		}
		if err := json.Unmarshal(request("POST", "/api/v1/push/subscriptions", token, nil, 200), &reservation); err != nil || reservation.Data.InstallationID == "" {
			t.Fatal("invalid reservation")
		}
		id := reservation.Data.InstallationID
		enrolled = append(enrolled, id)
		owners[id] = token
		body := map[string]any{"consent_version": "v1", "subscription": map[string]any{"endpoint": "https://push.example.test/local-" + id, "keys": map[string]any{"p256dh": public, "auth": base64.RawURLEncoding.EncodeToString(randBytes(16))}, "expiration_time_ms": nil}, "place": map[string]any{"lat": -6.2, "lon": lon, "radius_km": 25, "min_magnitude": 5}}
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		request("PUT", path(id), token, encoded, 204)
	}
	a, c := enrolled[0], enrolled[2]
	request("DELETE", path(c), owners[c], nil, 204)
	control, err := s.PushControl(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ids, err := s.PushEventIDs(ctx, control.Generation, time.Now(), "", 10)
	if err != nil || len(ids) != 1 {
		t.Fatalf("candidate scan: %v %d", err, len(ids))
	}
	id := ids[0]
	data := request("GET", "/api/v1/earthquakes/"+url.PathEscape(id), "", nil, 200)
	if !bytes.Contains(data, []byte(id)) || bytes.Contains(data, []byte("push_candidate")) {
		t.Fatal("catalogue detail/malformed private projection")
	}
	fake := &capturePush{}
	newWorker := func() push.Worker {
		return push.Worker{Repo: s.PushRepository(), Transport: fake, ConsentVersion: "v1"}
	}
	for range 3 {
		var cursor dispatchCursor
		if err := pushTick(ctx, s, newWorker(), &cursor, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if len(fake.messages) != 1 || len(fake.installations) != 1 || fake.installations[0] != a {
		t.Fatalf("fake dispatch count/recipient mismatch: %d", len(fake.messages))
	}
	p := fake.messages[0]
	if !strings.Contains(p.Body, "BMKG") || !strings.HasPrefix(p.URL, "/#/peta/") {
		t.Fatal("wrong push content")
	}
	if got, err := url.PathUnescape(strings.TrimPrefix(p.URL, "/#/peta/")); err != nil || got != id {
		t.Fatal("detail URL doesn't match staged event")
	}
	jobs, err := db.Collection("push_deliveries").CountDocuments(ctx, bson.M{"status": push.Accepted})
	if err != nil || jobs != 1 {
		t.Fatal("missing durable accepted job")
	}
	if err := s.SetPushControl(ctx, false, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	if raw := request("GET", "/api/v1/capabilities", "", nil, 200); !bytes.Contains(raw, []byte(`"web_push":false`)) {
		t.Fatal("kill switch left public enrollment available")
	}
	request("DELETE", path(a), owners[a], nil, 204)
	request("DELETE", path(a), owners[a], nil, 204)
	request("PUT", "/api/v1/me/devices/fixture", "", nil, 503)
	if err := s.SetPushControl(ctx, true, newPushGeneration(), time.Now()); err != nil {
		t.Fatal(err)
	}
	var reset dispatchCursor
	if err := pushTick(ctx, s, newWorker(), &reset, time.Now()); err != nil || len(fake.messages) != 1 {
		t.Fatal("old generation dispatched on restart")
	}
	t.Log("Archive -> catalogue detail -> matching fixture enrollment -> exactly one durable fake delivery -> pause/revocation; no real push")
}
