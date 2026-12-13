package httpapi

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type pushDeadlineWriter struct {
	*httptest.ResponseRecorder
	deadline time.Time
}

func (w *pushDeadlineWriter) SetReadDeadline(d time.Time) error {
	w.deadline = d
	return nil
}

type fakePushRecord struct {
	hash    [32]byte
	revoked bool
}
type fakePushStore struct {
	records           map[string]fakePushRecord
	writes            int
	cancelUnavailable bool
}

func (f *fakePushStore) ReservePush(_ context.Context, h [32]byte) (string, error) {
	id := fmt.Sprintf("%08x-aaaa-4aaa-8aaa-aaaaaaaaaaaa", len(f.records)+1)
	f.records[id] = fakePushRecord{hash: h}
	return id, nil
}

func (f *fakePushStore) PutPush(_ context.Context, id string, h [32]byte, _ PushSubscription) (bool, error) {
	d, ok := f.records[id]
	if !ok || d.hash != h || d.revoked {
		return false, nil
	}
	f.records[id] = fakePushRecord{hash: h}
	f.writes++
	return true, nil
}
func (f *fakePushStore) DeletePush(_ context.Context, id string, h [32]byte) (bool, error) {
	d, ok := f.records[id]
	if !ok || d.hash != h {
		return false, nil
	}
	d.revoked = true
	f.records[id] = d
	f.writes++
	return true, nil
}
func (f *fakePushStore) CancelPush(ctx context.Context, id string, h [32]byte) (bool, error) {
	if _, ok := f.records[id]; ok {
		return f.DeletePush(ctx, id, h)
	}
	if f.cancelUnavailable {
		return false, errors.New("unavailable")
	}
	return true, nil
}

func TestPushCancelUnconfirmed(t *testing.T) {
	store := &fakePushStore{records: map[string]fakePushRecord{}}
	opts := &PushOptions{Store: store, ManagedReady: func(context.Context) error { return nil }, PublicOrigin: "https://app.example.test"}
	path := "/api/v1/push/subscriptions/aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	token := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	other := make([]byte, 32)
	other[0] = 1
	request := func(bearer string, values ...string) int {
		r := httptest.NewRequest("DELETE", path, nil)
		r.Header.Set("Origin", opts.PublicOrigin)
		r.Header.Set("Authorization", "Bearer "+bearer)
		for _, v := range values {
			r.Header.Add("X-AWG-Cancel-Unconfirmed", v)
		}
		w := httptest.NewRecorder()
		New(Options{Push: opts}).ServeHTTP(&pushDeadlineWriter{ResponseRecorder: w}, r)
		return w.Code
	}
	if got := request(token); got != 401 {
		t.Fatalf("legacy absent: %d", got)
	}
	for _, values := range [][]string{{""}, {"0"}, {"1, 1"}, {"1", "1"}} {
		if got := request(token, values...); got != 400 {
			t.Fatalf("bad header %q: %d", values, got)
		}
	}
	if store.writes != 0 {
		t.Fatal("invalid request wrote")
	}
	store.cancelUnavailable = true
	if got := request(token, "1"); got != 503 {
		t.Fatalf("unavailable: %d", got)
	}
	store.cancelUnavailable = false
	if got := request(token, "1"); got != 204 {
		t.Fatalf("cancel: %d", got)
	}
	if store.writes != 0 || len(store.records) != 0 {
		t.Fatal("missing cancel wrote")
	}
	store.records["aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"] = fakePushRecord{hash: sha256.Sum256(make([]byte, 32)), revoked: true}
	store.cancelUnavailable = true
	if got := request(base64.RawURLEncoding.EncodeToString(other), "1"); got != 401 {
		t.Fatalf("foreign: %d", got)
	}
	if got := request(token, "1"); got != 204 {
		t.Fatalf("repeat: %d", got)
	}
	if ok, err := store.PutPush(context.Background(), "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", store.records["aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"].hash, PushSubscription{}); ok || err != nil {
		t.Fatal("late put rearmed")
	}
}
func TestPushAdmissionLimits(t *testing.T) {
	for _, tc := range []struct {
		method, path string
		index        int
	}{
		{"GET", "/api/v1/push/config", 0},
		{"POST", "/api/v1/push/subscriptions", 1},
		{"PUT", "/api/v1/push/subscriptions/aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", 2},
		{"DELETE", "/api/v1/push/subscriptions/aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", 3},
	} {
		for _, limit := range []string{"rate", "concurrency"} {
			t.Run(tc.method+"/"+limit, func(t *testing.T) {
				a := New(Options{}).(*API)
				rt, _ := a.resolve(tc.path)
				calls := 0
				rt.h = func(*call) { calls++ }
				if limit == "rate" {
					a.pushLim[tc.index].burst = 1
					a.pushLim[tc.index].rate = 0.000001
					first := httptest.NewRecorder()
					a.ServeHTTP(first, httptest.NewRequest(tc.method, tc.path, nil))
					if calls != 1 {
						t.Fatalf("first handler calls=%d", calls)
					}
				} else {
					sem := a.pushSem
					if tc.method == http.MethodDelete {
						sem = a.revokeSem
					}
					for i := 0; i < cap(sem); i++ {
						sem <- struct{}{}
					}
				}
				before := calls
				w := httptest.NewRecorder()
				a.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
				if w.Code != 429 || calls != before {
					t.Fatalf("status=%d calls=%d", w.Code, calls)
				}
			})
		}
	}
}

func TestPushReservationRoute(t *testing.T) {
	key := make([]byte, 32)
	key[31] = 1
	priv, err := ecdh.P256().NewPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	store := &fakePushStore{records: map[string]fakePushRecord{}}
	opts := &PushOptions{Enabled: true, Store: store, Ready: func(context.Context) error { return nil }, PublicOrigin: "https://app.example.test", PublicKey: base64.RawURLEncoding.EncodeToString(priv.PublicKey().Bytes()), EndpointHosts: []string{"push.example.test"}}
	r := httptest.NewRequest("POST", "/api/v1/push/subscriptions", nil)
	r.Header.Set("Origin", opts.PublicOrigin)
	r.Header.Set("Authorization", "Bearer "+base64.RawURLEncoding.EncodeToString(make([]byte, 32)))
	w := httptest.NewRecorder()
	var logs bytes.Buffer
	New(Options{Push: opts, Logger: slog.New(slog.NewTextHandler(&logs, nil))}).ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("reservation: %d", w.Code)
	}
	v := decode(t, w)
	data, ok := v["data"].(map[string]any)
	id, idOK := data["installation_id"].(string)
	meta, metaOK := v["meta"].(map[string]any)
	if !ok || !idOK || !pushID.MatchString(id) || id != strings.ToLower(id) || len(data) != 1 || !metaOK || len(meta) != 0 {
		t.Fatalf("bad envelope: %v", v)
	}
	token := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	if strings.Contains(logs.String(), id) || strings.Contains(logs.String(), token) || strings.Contains(w.Body.String(), token) || strings.Contains(w.Body.String(), opts.PublicKey) || store.records[id].hash != sha256.Sum256(make([]byte, 32)) {
		t.Fatal("reservation leaked or used wrong owner")
	}
	cases := []struct {
		name, target, origin, auth, body string
		duplicateOrigin, duplicateAuth   bool
		status                           int
	}{
		{"query", "/api/v1/push/subscriptions?x=1", opts.PublicOrigin, "Bearer " + token, "", false, false, 400},
		{"empty-query", "/api/v1/push/subscriptions?", opts.PublicOrigin, "Bearer " + token, "", false, false, 400},
		{"body", "/api/v1/push/subscriptions", opts.PublicOrigin, "Bearer " + token, "{}", false, false, 400},
		{"origin", "/api/v1/push/subscriptions", "https://other.example.test", "Bearer " + token, "", false, false, 400},
		{"duplicate-origin", "/api/v1/push/subscriptions", opts.PublicOrigin, "Bearer " + token, "", true, false, 400},
		{"bearer", "/api/v1/push/subscriptions", opts.PublicOrigin, "Bearer invalid", "", false, false, 401},
		{"duplicate-bearer", "/api/v1/push/subscriptions", opts.PublicOrigin, "Bearer " + token, "", false, true, 401},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest("POST", tc.target, strings.NewReader(tc.body))
			r.Header.Set("Origin", tc.origin)
			r.Header.Set("Authorization", tc.auth)
			if tc.duplicateOrigin {
				r.Header.Add("Origin", tc.origin)
			}
			if tc.duplicateAuth {
				r.Header.Add("Authorization", tc.auth)
			}
			w := httptest.NewRecorder()
			New(Options{Push: opts}).ServeHTTP(&pushDeadlineWriter{ResponseRecorder: w}, r)
			if w.Code != tc.status || len(store.records) != 1 || strings.Contains(w.Body.String(), token) {
				t.Fatalf("status=%d records=%d", w.Code, len(store.records))
			}
		})
	}
	opts.Ready = func(context.Context) error { return errors.New("unavailable") }
	w = httptest.NewRecorder()
	New(Options{Push: opts}).ServeHTTP(&pushDeadlineWriter{ResponseRecorder: w}, r)
	if w.Code != 503 || len(store.records) != 1 {
		t.Fatalf("not ready: %d", w.Code)
	}
	opts.Enabled = false
	opts.Ready = func(context.Context) error { return nil }
	w = httptest.NewRecorder()
	New(Options{Push: opts}).ServeHTTP(&pushDeadlineWriter{ResponseRecorder: w}, r)
	if w.Code != 503 || len(store.records) != 1 {
		t.Fatalf("disabled: %d", w.Code)
	}
}

func TestPushEnrollment(t *testing.T) {
	key := make([]byte, 32)
	key[31] = 1
	priv, e := ecdh.P256().NewPrivateKey(key)
	if e != nil {
		t.Fatal(e)
	}
	point := base64.RawURLEncoding.EncodeToString(priv.PublicKey().Bytes())
	token := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	wrong := base64.RawURLEncoding.EncodeToString(key)
	auth := base64.RawURLEncoding.EncodeToString(make([]byte, 16))
	body := fmt.Sprintf(`{"subscription":{"endpoint":"https://push.example.test/path","keys":{"p256dh":%q,"auth":%q},"expiration_time_ms":null},"place":{"lat":0,"lon":0,"radius_km":25,"min_magnitude":5},"consent_version":"v1"}`, point, auth)
	store := &fakePushStore{records: map[string]fakePushRecord{}}
	opts := &PushOptions{Enabled: true, Store: store, Ready: func(context.Context) error { return nil }, ManagedReady: func(context.Context) error { return nil }, PublicOrigin: "https://app.example.test", PublicKey: point, EndpointHosts: []string{"push.example.test"}}
	path := "/api/v1/push/subscriptions/AAAAAAAA-AAAA-4AAA-8AAA-AAAAAAAAAAAA"
	request := func(method, path, origin, bearer, payload string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(payload))
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if bearer != "" {
			r.Header.Set("Authorization", "Bearer "+bearer)
		}
		w := httptest.NewRecorder()
		New(Options{Push: opts}).ServeHTTP(&pushDeadlineWriter{ResponseRecorder: w}, r)
		if strings.Contains(w.Body.String(), bearer) && bearer != "" {
			t.Fatal("credential echoed")
		}
		return w
	}
	config := request(http.MethodGet, "/api/v1/push/config", "", "", "")
	if config.Code != 200 || config.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("config %d", config.Code)
	}
	if data := decode(t, config)["data"].(map[string]any); len(data) != 1 || data["vapid_public_key"] != point {
		t.Fatalf("unexpected public config: %v", data)
	}
	caps := func() map[string]any {
		return decode(t, request(http.MethodGet, "/api/v1/capabilities", "", "", ""))["data"].(map[string]any)
	}
	if got := caps(); got["web_push"] != true || got["location_notifications"] != false {
		t.Fatalf("unexpected enabled capabilities: %v", got)
	}
	hosts := opts.EndpointHosts
	opts.EndpointHosts = []string{""}
	if got := caps(); got["web_push"] != false {
		t.Fatalf("unusable host list advertised push: %v", got)
	}
	if got := request(http.MethodGet, "/api/v1/push/config", "", "", "").Code; got != 503 {
		t.Fatalf("unusable host config status: %d", got)
	}
	opts.EndpointHosts = hosts
	for _, endpoint := range []string{
		"https://push.example.test", "https://push.example.test/", "https://push.example.test//",
		"https://push.example.test/../a", "https://push.example.test/%2e%2e/a",
		"https://push.example.test:/a", "https://push.example.test:8443/a",
		"https://Push.example.test/a", "https://push.example.test/a#", "https://push.example.test/a b",
		"https://other.example.test/a", "http://push.example.test/a",
	} {
		candidate := strings.Replace(body, "https://push.example.test/path", endpoint, 1)
		if got := request("PUT", path, opts.PublicOrigin, token, candidate).Code; got != 400 {
			t.Errorf("endpoint %q: status %d", endpoint, got)
		}
	}
	opts.EndpointHosts = make([]string, 33)
	for i := range opts.EndpointHosts {
		opts.EndpointHosts[i] = "push.example.test"
	}
	if got := request("GET", "/api/v1/push/config", "", "", "").Code; got != 503 {
		t.Errorf("oversized host list config: %d", got)
	}
	opts.EndpointHosts = hosts
	opts.PublicOrigin = "http://app.example.test"
	if got := request("GET", "/api/v1/push/config", "", "", "").Code; got != 503 {
		t.Errorf("insecure origin config: %d", got)
	}
	for _, method := range []string{"PUT", "DELETE"} {
		if got := request(method, path, opts.PublicOrigin, token, body).Code; got != 400 {
			t.Errorf("insecure origin %s: %d", method, got)
		}
	}
	opts.PublicOrigin = "https://app.example.test"
	for _, candidate := range []string{strings.Replace(body, `"consent_version":"v1"`, `"consent_version":"v1","consent_version":"v1"`, 1), strings.Replace(body, `"lat":0`, `"lat":null`, 1), body + ` {}`, strings.Repeat("x", 8193), strings.Replace(body, "push.example.test", "evil.example.test", 1)} {
		if got := request("PUT", path, opts.PublicOrigin, token, candidate).Code; got != 400 {
			t.Fatalf("invalid body: %d", got)
		}
	}
	if got := request("PUT", path, "", token, body).Code; got != 400 {
		t.Fatalf("origin %d", got)
	}
	if got := request("PUT", path, opts.PublicOrigin, token, body).Code; got != 401 {
		t.Fatalf("unreserved put: %d", got)
	}
	if got := request("PUT", "/api/v1/push/subscriptions/not-an-id", opts.PublicOrigin, token, body).Code; got != 400 {
		t.Fatalf("invalid id: %d", got)
	}
	if store.writes != 0 {
		t.Fatal("rejected request wrote store")
	}
	reserved := request("POST", "/api/v1/push/subscriptions", opts.PublicOrigin, token, "")
	if reserved.Code != 200 {
		t.Fatalf("reserve: %d", reserved.Code)
	}
	id := decode(t, reserved)["data"].(map[string]any)["installation_id"].(string)
	path = "/api/v1/push/subscriptions/" + strings.ToUpper(id)
	allowedBody := strings.Replace(body, "https://push.example.test/path", "https://push.example.test:443/a?b=c", 1)
	if got := request("PUT", path, opts.PublicOrigin, token, allowedBody).Code; got != 204 {
		t.Fatalf("allowed https endpoint: %d", got)
	}
	for i := 0; i < 2; i++ {
		if got := request("PUT", path, opts.PublicOrigin, token, body).Code; got != 204 {
			t.Fatalf("put %d", got)
		}
	}
	if got := request("PUT", path, opts.PublicOrigin, wrong, body).Code; got != 401 {
		t.Fatalf("wrong owner %d", got)
	}
	opts.Enabled = false
	if got := caps(); got["web_push"] != false {
		t.Fatalf("paused service advertised push: %v", got)
	}
	if got := request("PUT", path, opts.PublicOrigin, token, body).Code; got != 503 {
		t.Fatalf("paused put %d", got)
	}
	for i := 0; i < 2; i++ {
		if got := request("DELETE", path, opts.PublicOrigin, token, "").Code; got != 204 {
			t.Fatalf("delete %d", got)
		}
	}
	opts.Enabled = true
	if got := request("PUT", path, opts.PublicOrigin, token, body).Code; got != 401 {
		t.Fatalf("resurrect %d", got)
	}
	off := New(Options{})
	w := httptest.NewRecorder()
	off.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/push/config", nil))
	if w.Code != 503 {
		t.Fatalf("default %d", w.Code)
	}
}

func TestPushDeleteManagementReadinessIndependentOfAdmission(t *testing.T) {
	key := make([]byte, 32)
	key[31] = 1
	priv, err := ecdh.P256().NewPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	point := base64.RawURLEncoding.EncodeToString(priv.PublicKey().Bytes())
	token := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	wrong := base64.RawURLEncoding.EncodeToString(key)
	auth := base64.RawURLEncoding.EncodeToString(make([]byte, 16))
	body := fmt.Sprintf(`{"subscription":{"endpoint":"https://push.example.test/path","keys":{"p256dh":%q,"auth":%q},"expiration_time_ms":null},"place":{"lat":0,"lon":0,"radius_km":25,"min_magnitude":5},"consent_version":"v1"}`, point, auth)
	store := &fakePushStore{records: map[string]fakePushRecord{}}
	opts := &PushOptions{Enabled: true, Store: store, Ready: func(context.Context) error { return nil }, ManagedReady: func(context.Context) error { return nil }, PublicOrigin: "https://app.example.test", PublicKey: point, EndpointHosts: []string{"push.example.test"}}
	path := "/api/v1/push/subscriptions/aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	request := func(method, target, origin, bearer, payload string) int {
		t.Helper()
		r := httptest.NewRequest(method, target, strings.NewReader(payload))
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if bearer != "" {
			r.Header.Set("Authorization", "Bearer "+bearer)
		}
		w := httptest.NewRecorder()
		New(Options{Push: opts}).ServeHTTP(&pushDeadlineWriter{ResponseRecorder: w}, r)
		return w.Code
	}
	r := httptest.NewRequest("POST", "/api/v1/push/subscriptions", nil)
	r.Header.Set("Origin", opts.PublicOrigin)
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	New(Options{Push: opts}).ServeHTTP(&pushDeadlineWriter{ResponseRecorder: w}, r)
	if w.Code != 200 {
		t.Fatalf("reserve: %d", w.Code)
	}
	id := decode(t, w)["data"].(map[string]any)["installation_id"].(string)
	path = "/api/v1/push/subscriptions/" + id
	if got := request("PUT", path, opts.PublicOrigin, token, body); got != 204 {
		t.Fatalf("initial put: %d", got)
	}
	opts.PublicOrigin = "http://app.example.test"
	if got := request("DELETE", path, opts.PublicOrigin, token, ""); got != 400 {
		t.Fatalf("insecure owner delete: %d", got)
	}
	if store.writes != 1 || store.records[id].revoked {
		t.Fatal("insecure delete changed record")
	}
	opts.PublicOrigin = "https://app.example.test"
	// A broken admission index closes config and valid PUT, not owner DELETE.
	opts.Ready = func(context.Context) error { return errors.New("missing index") }
	opts.CanEnroll = func(context.Context) bool { return false }
	if got := request("GET", "/api/v1/push/config", "", "", ""); got != 503 {
		t.Fatalf("closed config: %d", got)
	}
	if got := request("PUT", path, opts.PublicOrigin, token, body); got != 503 {
		t.Fatalf("closed put: %d", got)
	}
	if got := request("DELETE", path, opts.PublicOrigin, wrong, ""); got != 401 {
		t.Fatalf("foreign owner: %d", got)
	}
	missing := "/api/v1/push/subscriptions/bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	if got := request("DELETE", missing, opts.PublicOrigin, token, ""); got != 401 {
		t.Fatalf("absent owner: %d", got)
	}
	if got := request("DELETE", path, "https://other.example.test", token, ""); got != 400 {
		t.Fatalf("wrong origin: %d", got)
	}
	if store.writes != 1 || len(store.records) != 1 {
		t.Fatal("rejected requests changed records")
	}
	if got := request("DELETE", path, opts.PublicOrigin, token, ""); got != 204 {
		t.Fatalf("owner delete with broken admission: %d", got)
	}
	// Neither disabled admission nor missing VAPID/host/Ready is a revoke gate.
	opts.Enabled = false
	opts.PublicKey = ""
	opts.EndpointHosts = nil
	opts.Ready = nil
	for i := 0; i < 2; i++ {
		if got := request("DELETE", path, opts.PublicOrigin, token, ""); got != 204 {
			t.Fatalf("owner delete %d: %d", i, got)
		}
	}
	opts.Ready = func(context.Context) error { return nil }
	opts.ManagedReady = nil
	if got := request("DELETE", path, opts.PublicOrigin, token, ""); got != 503 {
		t.Fatalf("missing management callback: %d", got)
	}
	opts.ManagedReady = func(context.Context) error { return errors.New("unavailable") }
	if got := request("DELETE", path, opts.PublicOrigin, token, ""); got != 503 {
		t.Fatalf("unavailable management store: %d", got)
	}
	if store.writes != 4 || !store.records[id].revoked {
		t.Fatal("unexpected revocation state")
	}
}
