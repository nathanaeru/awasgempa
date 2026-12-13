package httpapi

import (
	"context"
	"crypto/ecdh"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type unreadPushBody struct {
	reads int
}

func (b *unreadPushBody) Read(p []byte) (int, error) {
	b.reads++
	return 0, errors.New("request body must not be read")
}

func TestPushReserveRejectsFramingWithoutRead(t *testing.T) {
	store := &fakePushStore{records: map[string]fakePushRecord{}}
	opts := &PushOptions{Store: store, PublicOrigin: "https://app.example.test"}
	for _, tc := range []struct {
		length   int64
		transfer []string
	}{{-1, nil}, {1, nil}, {0, []string{"chunked"}}} {
		body := &unreadPushBody{}
		r := httptest.NewRequest(http.MethodPost, "/api/v1/push/subscriptions", body)
		r.ContentLength, r.TransferEncoding = tc.length, tc.transfer
		r.Header.Set("Origin", opts.PublicOrigin)
		r.Header.Set("Authorization", "Bearer AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA")
		w := httptest.NewRecorder()
		New(Options{Push: opts}).ServeHTTP(w, r)
		if w.Code != 400 || body.reads != 0 {
			t.Fatalf("framing=%+v status=%d reads=%d", tc, w.Code, body.reads)
		}
	}
}

func TestPushBodyBudgetsAndDeadline(t *testing.T) {
	key := make([]byte, 32)
	key[31] = 1
	priv, err := ecdh.P256().NewPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	point := base64.RawURLEncoding.EncodeToString(priv.PublicKey().Bytes())
	token := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	id := "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	store := &fakePushStore{records: map[string]fakePushRecord{id: {hash: sha256.Sum256(make([]byte, 32))}}}
	opts := &PushOptions{Enabled: true, Store: store, Ready: func(context.Context) error { return nil }, PublicOrigin: "https://app.example.test", PublicKey: point, EndpointHosts: []string{"push.example.test"}}
	a := New(Options{Push: opts})
	request := func(body *unreadPushBody, length int64, transfer []string) (*httptest.ResponseRecorder, *pushDeadlineWriter) {
		r := httptest.NewRequest("PUT", "/api/v1/push/subscriptions/"+id, body)
		r.ContentLength, r.TransferEncoding = length, transfer
		r.Header.Set("Origin", opts.PublicOrigin)
		r.Header.Set("Authorization", "Bearer "+token)
		w := &pushDeadlineWriter{ResponseRecorder: httptest.NewRecorder()}
		a.ServeHTTP(w, r)
		return w.ResponseRecorder, w
	}
	for _, tc := range []struct {
		length   int64
		transfer []string
	}{{-1, nil}, {0, nil}, {8193, nil}, {10, []string{"chunked"}}} {
		body := &unreadPushBody{}
		w, _ := request(body, tc.length, tc.transfer)
		if w.Code != 400 || body.reads != 0 {
			t.Fatalf("framing %+v status=%d reads=%d", tc, w.Code, body.reads)
		}
	}
	body := &unreadPushBody{}
	opts.Enabled = false
	w, _ := request(body, 1, nil)
	if w.Code != 503 || body.reads != 0 {
		t.Fatalf("disabled status=%d reads=%d", w.Code, body.reads)
	}
	opts.Enabled = true
	opts.PublicKey = ""
	body = &unreadPushBody{}
	w, _ = request(body, 1, nil)
	if w.Code != 503 || body.reads != 0 {
		t.Fatalf("invalid static configuration status=%d reads=%d", w.Code, body.reads)
	}
	opts.PublicKey = point
	valid := fmt.Sprintf(`{"subscription":{"endpoint":"https://push.example.test/path","keys":{"p256dh":%q,"auth":%q},"expiration_time_ms":null},"place":{"lat":0,"lon":0,"radius_km":25,"min_magnitude":5},"consent_version":"v1"}`, point, base64.RawURLEncoding.EncodeToString(make([]byte, 16)))
	r := httptest.NewRequest("PUT", "/api/v1/push/subscriptions/"+id, strings.NewReader(valid))
	r.Header.Set("Origin", opts.PublicOrigin)
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("Content-Type", "application/json")
	before := time.Now()
	dw := &pushDeadlineWriter{ResponseRecorder: httptest.NewRecorder()}
	a.ServeHTTP(dw, r)
	if dw.Code != 204 || store.writes != 1 || dw.deadline.Before(before) || dw.deadline.After(before.Add(routeTimeout+time.Second)) {
		t.Fatalf("valid status=%d writes=%d deadline=%v", dw.Code, store.writes, dw.deadline)
	}
	r = httptest.NewRequest("PUT", "/api/v1/push/subscriptions/"+id, strings.NewReader(valid))
	r.Header.Set("Origin", opts.PublicOrigin)
	r.Header.Set("Authorization", "Bearer "+token)
	recorder := httptest.NewRecorder()
	a.ServeHTTP(recorder, r)
	if recorder.Code != 503 || store.writes != 1 {
		t.Fatalf("unsupported deadline: %d", recorder.Code)
	}
	for _, size := range []int{len(valid) - 1, 8193} {
		payload := valid[:len(valid)-1]
		if size == 8193 {
			payload = strings.Repeat("x", size)
		}
		r = httptest.NewRequest("PUT", "/api/v1/push/subscriptions/"+id, strings.NewReader(payload))
		r.ContentLength = int64(len(valid))
		r.Header.Set("Origin", opts.PublicOrigin)
		r.Header.Set("Authorization", "Bearer "+token)
		dw = &pushDeadlineWriter{ResponseRecorder: httptest.NewRecorder()}
		a.ServeHTTP(dw, r)
		if dw.Code != 400 || store.writes != 1 {
			t.Fatalf("actual length=%d status=%d", size, dw.Code)
		}
	}
}

func TestPushAdmissionIsolation(t *testing.T) {
	id := "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	token := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	store := &fakePushStore{records: map[string]fakePushRecord{id: {hash: sha256.Sum256(make([]byte, 32))}}}
	opts := &PushOptions{Store: store, ManagedReady: func(context.Context) error { return nil }, PublicOrigin: "https://app.example.test"}
	a := New(Options{Store: seeded(), Push: opts}).(*API)
	for i := 0; i < cap(a.pushSem); i++ {
		a.pushSem <- struct{}{}
	}
	for _, method := range []string{"GET", "POST", "PUT"} {
		path := "/api/v1/push/config"
		if method == "POST" {
			path = "/api/v1/push/subscriptions"
		}
		if method == "PUT" {
			path = "/api/v1/push/subscriptions/" + id
		}
		w := httptest.NewRecorder()
		a.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		if w.Code != 429 || store.writes != 0 || len(store.records) != 1 {
			t.Fatalf("%s status=%d writes=%d", method, w.Code, store.writes)
		}
	}
	heldCatalog := httptest.NewRecorder()
	a.ServeHTTP(heldCatalog, httptest.NewRequest("GET", "/api/v1/earthquakes", nil))
	if heldCatalog.Code != 200 {
		t.Fatalf("held catalogue: %d", heldCatalog.Code)
	}
	heldDelete := httptest.NewRequest("DELETE", "/api/v1/push/subscriptions/"+id, nil)
	heldDelete.Header.Set("Origin", opts.PublicOrigin)
	heldDelete.Header.Set("Authorization", "Bearer "+token)
	heldRevoke := httptest.NewRecorder()
	a.ServeHTTP(heldRevoke, heldDelete)
	if heldRevoke.Code != 204 || !store.records[id].revoked {
		t.Fatalf("held revoke: %d", heldRevoke.Code)
	}
	for len(a.pushSem) > 0 {
		<-a.pushSem
	}
	store.writes = 0
	for i := 0; i < 3; i++ {
		l := a.pushLim[i]
		for j := 0; j < int(l.burst); j++ {
			l.allow(clientKey("192.0.2.1:1234"), a.now())
		}
	}
	for _, tc := range []struct{ method, path string }{
		{"GET", "/api/v1/push/config"},
		{"POST", "/api/v1/push/subscriptions"},
		{"PUT", "/api/v1/push/subscriptions/" + id},
	} {
		w := httptest.NewRecorder()
		a.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		if w.Code != 429 || store.writes != 0 || len(store.records) != 1 {
			t.Fatalf("rate %s status=%d writes=%d", tc.method, w.Code, store.writes)
		}
	}
	w := httptest.NewRecorder()
	a.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/earthquakes", nil))
	if w.Code != 200 {
		t.Fatalf("catalogue: %d", w.Code)
	}
	r := httptest.NewRequest("DELETE", "/api/v1/push/subscriptions/"+id, nil)
	r.Header.Set("Origin", opts.PublicOrigin)
	r.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	a.ServeHTTP(w, r)
	if w.Code != 204 || !store.records[id].revoked {
		t.Fatalf("revoke: %d", w.Code)
	}
}

func TestPushSliceALegacyContract(t *testing.T) {
	st := seeded()
	e := newEnv(st, nil)
	capResponse := e.do(http.MethodGet, "/api/v1/capabilities", nil)
	if capResponse.Code != http.StatusOK || capResponse.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("capabilities: status=%d cache=%q", capResponse.Code, capResponse.Header().Get("Cache-Control"))
	}
	caps := decode(t, capResponse)["data"].(map[string]any)
	if caps["location_notifications"] != false {
		t.Fatalf("legacy capability: %v", caps["location_notifications"])
	}
	if value, present := caps["web_push"]; present && value != false {
		t.Fatalf("web_push must be absent or false: %v", value)
	}

	for _, method := range []string{http.MethodPut, http.MethodDelete} {
		for _, body := range []string{
			`{"subscription":{"endpoint":"https://push.example.invalid/a","keys":{"p256dh":"synthetic-key","auth":"synthetic-secret"},"expiration_time_ms":null},"place":{"lat":0,"lon":0,"radius_km":25,"min_magnitude":5},"consent_version":"v1"}`,
			`{"private_marker":"synthetic-body-secret",`,
		} {
			reader := strings.NewReader(body)
			req := httptest.NewRequest(method, "/api/v1/me/devices/00000000-0000-4000-8000-000000000000", reader)
			req.RemoteAddr = "192.0.2.1:1"
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			e.h.ServeHTTP(rec, req)
			if reader.Len() != len(body) {
				t.Fatalf("%s consumed disabled route input", method)
			}
			if rec.Code != http.StatusServiceUnavailable || errCode(t, rec) != "notifications_disabled" || rec.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("%s: status=%d cache=%q body=%s", method, rec.Code, rec.Header().Get("Cache-Control"), rec.Body)
			}
			for _, secret := range []string{"synthetic-key", "synthetic-secret", "synthetic-body-secret"} {
				if strings.Contains(rec.Body.String(), secret) || strings.Contains(e.logs.String(), secret) {
					t.Fatalf("%s disclosed body marker", method)
				}
			}
		}
		reader := &unreadPushBody{}
		req := httptest.NewRequest(method, "/api/v1/me/devices/00000000-0000-4000-8000-000000000000", reader)
		req.RemoteAddr = "192.0.2.1:1"
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, req)
		if reader.reads != 0 || rec.Code != http.StatusServiceUnavailable || errCode(t, rec) != "notifications_disabled" || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s rejecting reader: reads=%d status=%d", method, reader.reads, rec.Code)
		}
	}
	if st.callCount() != 0 {
		t.Fatal("disabled route touched the store")
	}
}
