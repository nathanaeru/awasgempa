package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"awasgempa/backend/internal/quake"
	"awasgempa/backend/internal/regions"
)

var fixedNow = time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)

const window = "from=2025-12-31T17%3A00%3A00Z&to=2026-01-03T00%3A00%3A00Z"

type fakeStore struct {
	mu         sync.Mutex
	calls      int
	quakes     []quake.Earthquake // sorted datetime desc, id desc
	err        error
	panicVal   any
	lastFilter quake.Filter
	lastKey    *quake.PageKey
	lastLimit  int
	nearby     []quake.DistanceEvent
	summary    quake.Summary
	buckets    []quake.Bucket
	byID       quake.Earthquake
}

func (s *fakeStore) enter(f quake.Filter, limit int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	s.lastFilter, s.lastLimit = f, limit
	if s.panicVal != nil {
		panic(s.panicVal)
	}
	return s.err
}

func (s *fakeStore) List(ctx context.Context, f quake.Filter, k *quake.PageKey, limit int) ([]quake.Earthquake, error) {
	if err := s.enter(f, limit); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastKey = k
	out := []quake.Earthquake{}
	for _, e := range s.quakes {
		if k != nil && !(e.Datetime.Before(k.Datetime) || (e.Datetime.Equal(k.Datetime) && e.EventID < k.EventID)) {
			continue
		}
		out = append(out, e)
		if len(out) == limit {
			break
		}
	}
	return out, nil
}

func (s *fakeStore) ByID(ctx context.Context, id string) (quake.Earthquake, error) {
	if err := s.enter(quake.Filter{}, 0); err != nil {
		return quake.Earthquake{}, err
	}
	return s.byID, nil
}

func (s *fakeStore) Nearby(ctx context.Context, f quake.Filter, p quake.Point, m float64, limit int) ([]quake.DistanceEvent, error) {
	if err := s.enter(f, limit); err != nil {
		return nil, err
	}
	return s.nearby, nil
}

func (s *fakeStore) Summary(ctx context.Context, f quake.Filter) (quake.Summary, error) {
	if err := s.enter(f, 0); err != nil {
		return quake.Summary{}, err
	}
	return s.summary, nil
}

func (s *fakeStore) Trend(ctx context.Context, f quake.Filter, b string) ([]quake.Bucket, error) {
	if err := s.enter(f, 0); err != nil {
		return nil, err
	}
	return s.buckets, nil
}

func (s *fakeStore) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

func mkQuake(id string, at time.Time, mag float64) quake.Earthquake {
	return quake.Earthquake{
		EventID: id, Datetime: at, Magnitude: mag, DepthKM: 10, Region: "Fixture region",
		Location: quake.Point{Type: "Point", Coordinates: [2]float64{106.82, -6.18}},
	}
}

func seeded() *fakeStore {
	return &fakeStore{quakes: []quake.Earthquake{
		mkQuake("demo-c", time.Date(2026, 1, 1, 17, 0, 0, 0, time.UTC), 6),
		mkQuake("demo-b", time.Date(2025, 12, 31, 17, 0, 0, 0, time.UTC), 5),
		mkQuake("demo-a", time.Date(2025, 12, 31, 17, 0, 0, 0, time.UTC), 4),
	}}
}

type env struct {
	h    http.Handler
	st   *fakeStore
	logs *bytes.Buffer
}

func newEnv(st *fakeStore, mod func(*Options)) env {
	logs := &bytes.Buffer{}
	o := Options{
		Store:  st,
		Ready:  func(ctx context.Context) error { return nil },
		Logger: slog.New(slog.NewTextHandler(logs, nil)),
		Now:    func() time.Time { return fixedNow },
	}
	if mod != nil {
		mod(&o)
	}
	return env{h: New(o), st: st, logs: logs}
}

func (e env) do(method, target string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	req.RemoteAddr = "192.0.2.1:4000"
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

func decode(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("bad json %q: %v", rec.Body.String(), err)
	}
	return m
}

func errCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	m := decode(t, rec)
	eb, ok := m["error"].(map[string]any)
	if !ok {
		t.Fatalf("no error envelope: %s", rec.Body.String())
	}
	if m["request_id"] == "" || m["request_id"] == nil {
		t.Fatalf("missing request_id")
	}
	return eb["code"].(string)
}

func ids(t *testing.T, rec *httptest.ResponseRecorder) []string {
	t.Helper()
	data := decode(t, rec)["data"].([]any)
	out := []string{}
	for _, d := range data {
		out = append(out, d.(map[string]any)["event_id"].(string))
	}
	return out
}

func eq(a, b []string) bool { return strings.Join(a, ",") == strings.Join(b, ",") }

func TestHealthAndReadiness(t *testing.T) {
	e := newEnv(seeded(), nil)
	rec := e.do("GET", "/health", nil)
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != `{"status":"ok"}` {
		t.Fatalf("health: %d %s", rec.Code, rec.Body)
	}
	if rec.Header().Get("X-Request-ID") == "" || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("missing common headers")
	}
	rec = e.do("GET", "/ready", nil)
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != `{"status":"ready"}` {
		t.Fatalf("ready: %d %s", rec.Code, rec.Body)
	}

	var sawDeadline bool
	e = newEnv(seeded(), func(o *Options) {
		o.Ready = func(ctx context.Context) error {
			d, ok := ctx.Deadline()
			sawDeadline = ok && time.Until(d) <= time.Second
			return errors.New("secret driver detail")
		}
	})
	rec = e.do("GET", "/ready", nil)
	if rec.Code != 503 || strings.TrimSpace(rec.Body.String()) != `{"status":"not_ready"}` {
		t.Fatalf("not ready: %d %s", rec.Code, rec.Body)
	}
	if !sawDeadline {
		t.Fatal("ready check had no <=1s deadline")
	}
	// Health stays 200 whatever the store state.
	e.st.err = quake.ErrUnavailable
	if e.do("GET", "/health", nil).Code != 200 {
		t.Fatal("health must be liveness only")
	}
	e = newEnv(seeded(), func(o *Options) { o.Ready = nil })
	if e.do("GET", "/ready", nil).Code != 503 {
		t.Fatal("nil Ready must be not ready")
	}
}

func TestRequestIDIsServerGenerated(t *testing.T) {
	e := newEnv(seeded(), nil)
	a := e.do("GET", "/health", map[string]string{"X-Request-ID": "attacker"})
	b := e.do("GET", "/health", nil)
	if a.Header().Get("X-Request-ID") == "attacker" || a.Header().Get("X-Request-ID") == b.Header().Get("X-Request-ID") {
		t.Fatal("request IDs must be generated per request")
	}
}

func TestListCursorFlowThroughABI(t *testing.T) {
	e := newEnv(seeded(), nil)
	rec := e.do("GET", "/api/v1/earthquakes?"+window+"&limit=2", nil)
	if rec.Code != 200 {
		t.Fatalf("page1: %d %s", rec.Code, rec.Body)
	}
	if e.st.lastLimit != 3 {
		t.Fatalf("store limit should be limit+1, got %d", e.st.lastLimit)
	}
	if got := ids(t, rec); !eq(got, []string{"demo-c", "demo-b"}) {
		t.Fatalf("page1 ids %v", got)
	}
	m := decode(t, rec)
	meta := m["meta"].(map[string]any)
	cur, _ := meta["next_cursor"].(string)
	if cur == "" || meta["limit"].(float64) != 2 {
		t.Fatalf("bad meta %v", meta)
	}
	if meta["from"] != "2025-12-31T17:00:00.000Z" || meta["to"] != "2026-01-03T00:00:00.000Z" {
		t.Fatalf("meta window %v", meta)
	}

	// Continuation without from/to: window is restored from the cursor.
	rec = e.do("GET", "/api/v1/earthquakes?limit=2&cursor="+url.QueryEscape(cur), nil)
	if rec.Code != 200 {
		t.Fatalf("page2: %d %s", rec.Code, rec.Body)
	}
	if got := ids(t, rec); !eq(got, []string{"demo-a"}) {
		t.Fatalf("page2 ids %v", got)
	}
	if e.st.lastKey == nil || e.st.lastKey.EventID != "demo-b" {
		t.Fatalf("store did not receive page key: %+v", e.st.lastKey)
	}
	meta = decode(t, rec)["meta"].(map[string]any)
	if v, present := meta["next_cursor"]; !present || v != nil {
		t.Fatalf("next_cursor must be explicit null: %v", meta)
	}

	// Mismatched filter with the same cursor is rejected before the store.
	before := e.st.callCount()
	rec = e.do("GET", "/api/v1/earthquakes?min_magnitude=1&limit=2&cursor="+url.QueryEscape(cur), nil)
	if rec.Code != 400 || errCode(t, rec) != "invalid_cursor" {
		t.Fatalf("mismatch: %d %s", rec.Code, rec.Body)
	}
	if e.st.callCount() != before {
		t.Fatal("store called despite cursor mismatch")
	}
	// Garbage cursor.
	rec = e.do("GET", "/api/v1/earthquakes?cursor=%21%21%21", nil)
	if rec.Code != 400 || errCode(t, rec) != "invalid_cursor" {
		t.Fatalf("garbage cursor: %d %s", rec.Code, rec.Body)
	}
}

func TestListEmptyIsNonNullArray(t *testing.T) {
	e := newEnv(&fakeStore{}, nil)
	rec := e.do("GET", "/api/v1/earthquakes?"+window, nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"data":[]`) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}

func TestDTOShape(t *testing.T) {
	st := seeded()
	note := "  "
	st.quakes[0].SourceNote = &note
	n2 := "Dirasakan II"
	st.quakes[1].SourceNote = &n2
	e := newEnv(st, nil)
	rec := e.do("GET", "/api/v1/earthquakes?"+window, nil)
	data := decode(t, rec)["data"].([]any)
	first := data[0].(map[string]any)
	if first["source_note"] != nil {
		t.Fatalf("blank note must be null: %v", first["source_note"])
	}
	if data[1].(map[string]any)["source_note"] != "Dirasakan II" {
		t.Fatal("note should be preserved")
	}
	if first["datetime"] != "2026-01-01T17:00:00.000Z" {
		t.Fatalf("datetime %v", first["datetime"])
	}
	for _, k := range []string{"_id", "created_at"} {
		if _, ok := first[k]; ok {
			t.Fatalf("leaked %s", k)
		}
	}
	if len(first) != 7 {
		t.Fatalf("unexpected fields: %v", first)
	}
}

func TestDetail(t *testing.T) {
	st := seeded()
	st.byID = st.quakes[2]
	e := newEnv(st, nil)
	if rec := e.do("GET", "/api/v1/earthquakes/demo-a", nil); rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	} else if decode(t, rec)["meta"].(map[string]any) == nil {
		t.Fatal("meta")
	}
	before := st.callCount()
	for _, p := range []string{"/api/v1/earthquakes/", "/api/v1/earthquakes/a%2Fb", "/api/v1/earthquakes/%00x", "/api/v1/earthquakes/%6Eearby"} {
		if rec := e.do("GET", p, nil); rec.Code != 400 || errCode(t, rec) != "invalid_query" {
			t.Fatalf("%s: %d %s", p, rec.Code, rec.Body)
		}
	}
	if rec := e.do("GET", "/api/v1/earthquakes/a/b", nil); rec.Code != 404 {
		t.Fatalf("nested: %d", rec.Code)
	}
	if rec := e.do("GET", "/api/v1/earthquakes/demo-a?x=1", nil); rec.Code != 400 {
		t.Fatalf("query on detail: %d", rec.Code)
	}
	if st.callCount() != before {
		t.Fatal("store reached by invalid detail request")
	}
	st.err = quake.ErrNotFound
	if rec := e.do("GET", "/api/v1/earthquakes/nope", nil); rec.Code != 404 || errCode(t, rec) != "not_found" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}

func TestStrictQuery(t *testing.T) {
	e := newEnv(seeded(), nil)
	for _, q := range []string{
		"limit=1&limit=2", "bogus=1", "limit=%zz", "a=1;b=2", "from=" + "2025-12-31T17%3A00%3A00Z", // only from
	} {
		rec := e.do("GET", "/api/v1/earthquakes?"+q, nil)
		if rec.Code != 400 || errCode(t, rec) != "invalid_query" {
			t.Fatalf("%q: %d %s", q, rec.Code, rec.Body)
		}
	}
	if e.st.callCount() != 0 {
		t.Fatal("store reached on invalid query")
	}
	// bbox/region/cursor are not allowed on nearby.
	rec := e.do("GET", "/api/v1/earthquakes/nearby?lat=0&lon=0&radius_km=5&bbox=1,2,3,4", nil)
	if rec.Code != 400 {
		t.Fatalf("nearby bbox: %d", rec.Code)
	}
	// trend-only key on summary.
	rec = e.do("GET", "/api/v1/analytics/summary?"+window+"&bucket=day", nil)
	if rec.Code != 400 {
		t.Fatalf("summary bucket: %d", rec.Code)
	}
}

func TestUnknownRouteAndMethod(t *testing.T) {
	e := newEnv(seeded(), nil)
	rec := e.do("GET", "/nope", nil)
	if rec.Code != 404 || errCode(t, rec) != "not_found" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if e.do("GET", "/api/v1/me/devices/", nil).Code != 404 {
		t.Fatal("empty device id")
	}
	rec = e.do("POST", "/api/v1/earthquakes", nil)
	if rec.Code != 405 || rec.Header().Get("Allow") != "GET" || errCode(t, rec) != "method_not_allowed" {
		t.Fatalf("%d %v %s", rec.Code, rec.Header(), rec.Body)
	}
	// HEAD is rejected consistently, with no body.
	for _, p := range []string{"/health", "/ready", "/api/v1/earthquakes", "/api/v1/regions"} {
		rec = e.do("HEAD", p, nil)
		if rec.Code != 405 || rec.Header().Get("Allow") != "GET" {
			t.Fatalf("HEAD %s: %d", p, rec.Code)
		}
	}
	rec = e.do("GET", "/api/v1/me/devices/00000000-0000-4000-8000-000000000000", nil)
	if rec.Code != 405 || rec.Header().Get("Allow") != "PUT, DELETE" {
		t.Fatalf("%d %v", rec.Code, rec.Header())
	}
}

func TestCORS(t *testing.T) {
	e := newEnv(seeded(), func(o *Options) { o.Origins = []string{"https://app.example", "*", ""} })
	rec := e.do("GET", "/api/v1/regions", map[string]string{"Origin": "https://app.example"})
	if rec.Header().Get("Access-Control-Allow-Origin") != "https://app.example" ||
		!strings.Contains(rec.Header().Get("Vary"), "Origin") ||
		rec.Header().Get("Access-Control-Allow-Credentials") != "" {
		t.Fatalf("valid origin headers: %v", rec.Header())
	}
	rec = e.do("GET", "/api/v1/regions", map[string]string{"Origin": "https://evil.example"})
	if rec.Code != 200 || rec.Header().Get("Access-Control-Allow-Origin") != "" || !strings.Contains(rec.Header().Get("Vary"), "Origin") {
		t.Fatalf("invalid origin: %v", rec.Header())
	}
	rec = e.do("GET", "/api/v1/regions", map[string]string{"Origin": "*"})
	if rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("wildcard must never be allowed")
	}

	pf := map[string]string{"Origin": "https://app.example", "Access-Control-Request-Method": "GET"}
	rec = e.do("OPTIONS", "/api/v1/earthquakes", pf)
	if rec.Code != 204 || rec.Header().Get("Access-Control-Allow-Origin") != "https://app.example" ||
		rec.Header().Get("Access-Control-Allow-Methods") != "GET" || rec.Body.Len() != 0 {
		t.Fatalf("preflight: %d %v", rec.Code, rec.Header())
	}
	if e.st.callCount() != 0 {
		t.Fatal("preflight touched store")
	}
	bad := map[string]string{"Origin": "https://evil.example", "Access-Control-Request-Method": "GET"}
	rec = e.do("OPTIONS", "/api/v1/earthquakes", bad)
	if rec.Code != 403 || rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("bad preflight: %d %v", rec.Code, rec.Header())
	}
	pf["Access-Control-Request-Method"] = "DELETE"
	if e.do("OPTIONS", "/api/v1/earthquakes", pf).Code != 403 {
		t.Fatal("disallowed method preflight")
	}
	pf["Access-Control-Request-Method"] = "GET"
	pf["Access-Control-Request-Headers"] = "X-Custom"
	if e.do("OPTIONS", "/api/v1/earthquakes", pf).Code != 403 {
		t.Fatal("disallowed header preflight")
	}
	pf["Access-Control-Request-Headers"] = "authorization, content-type"
	if e.do("OPTIONS", "/api/v1/earthquakes", pf).Code != 204 {
		t.Fatal("allowed headers preflight")
	}
	if e.do("OPTIONS", "/nope", pf).Code != 404 {
		t.Fatal("preflight on unknown route")
	}
	// No allowlist configured: no CORS headers at all.
	e2 := newEnv(seeded(), nil)
	rec = e2.do("GET", "/api/v1/regions", map[string]string{"Origin": "https://app.example"})
	if rec.Header().Get("Access-Control-Allow-Origin") != "" || rec.Header().Get("Vary") != "" {
		t.Fatalf("unexpected CORS: %v", rec.Header())
	}
}

func TestErrorMapping(t *testing.T) {
	cases := []struct {
		err    error
		status int
		code   string
	}{
		{quake.ErrUnavailable, 503, "db_unavailable"},
		{quake.ErrTimeout, 504, "query_timeout"},
		{context.DeadlineExceeded, 504, "query_timeout"},
		{quake.ErrInvalidCatalogue, 500, "invalid_catalogue_data"},
		{errors.New("mongo: secret connection string"), 500, "internal_error"},
	}
	for _, c := range cases {
		st := seeded()
		st.err = c.err
		e := newEnv(st, nil)
		for _, p := range []string{
			"/api/v1/earthquakes?" + window,
			"/api/v1/earthquakes/nearby?lat=-6.18&lon=106.82&radius_km=5",
			"/api/v1/analytics/summary?" + window,
			"/api/v1/analytics/trends?bucket=day&" + window,
		} {
			rec := e.do("GET", p, nil)
			if rec.Code != c.status || errCode(t, rec) != c.code {
				t.Fatalf("%v on %s: %d %s", c.err, p, rec.Code, rec.Body)
			}
			if strings.Contains(rec.Body.String(), "secret") {
				t.Fatal("internal detail leaked")
			}
		}
	}
	// Malformed stored rows -> sanitized 500 and counted.
	st := seeded()
	st.quakes[0].Magnitude = 99
	e := newEnv(st, nil)
	rec := e.do("GET", "/api/v1/earthquakes?"+window, nil)
	if rec.Code != 500 || errCode(t, rec) != "invalid_catalogue_data" || !strings.Contains(e.logs.String(), "invalid_catalogue_data") {
		t.Fatalf("bad row: %d %s", rec.Code, rec.Body)
	}
}

func TestCancellation(t *testing.T) {
	st := seeded()
	st.err = context.Canceled
	e := newEnv(st, nil)
	req := httptest.NewRequest("GET", "/api/v1/earthquakes?"+window, nil)
	ctx, cancel := context.WithCancel(req.Context())
	cancel()
	req = req.WithContext(ctx)
	req.RemoteAddr = "192.0.2.9:1"
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	if rec.Code != statusClientClosed || errCode(t, rec) != "client_closed_request" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}

func TestStoreReceivesRegionFromRegistryOnly(t *testing.T) {
	geo := quake.Geometry{Type: "Polygon", Coordinates: [][][]float64{{{106, -7}, {107, -7}, {107, -6}, {106, -6}, {106, -7}}}}
	reg := &regions.Registry{Version: "fixture-v1", Entries: []regions.Entry{
		{ID: "demo-city", Name: "Demo City", Kind: "city", Geometry: geo},
		{ID: "demo-province", Name: "Demo Province", Kind: "province", Geometry: geo},
	}}
	e := newEnv(seeded(), func(o *Options) { o.Regions = reg })
	rec := e.do("GET", "/api/v1/earthquakes?"+window+"&region_id=demo-province", nil)
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	f := e.st.lastFilter
	if f.Geometry == nil || f.Geometry.Type != "Polygon" || f.RegionVersion != "fixture-v1" || f.RegionID != "demo-province" {
		t.Fatalf("filter not materialized from registry: %+v", f)
	}
	rec = e.do("GET", "/api/v1/earthquakes?"+window+"&region_id=nope", nil)
	if rec.Code != 400 || errCode(t, rec) != "unknown_region" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	rec = e.do("GET", "/api/v1/earthquakes?"+window, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if e.st.lastFilter.Geometry != nil || e.st.lastFilter.RegionVersion != "" {
		t.Fatal("geometry set without region_id")
	}
	// Region cursor from a different version/region does not validate.
	rec = e.do("GET", "/api/v1/earthquakes?"+window+"&region_id=demo-province&limit=1", nil)
	cur := decode(t, rec)["meta"].(map[string]any)["next_cursor"].(string)
	rec = e.do("GET", "/api/v1/earthquakes?"+window+"&region_id=demo-city&limit=1&cursor="+url.QueryEscape(cur), nil)
	if rec.Code != 400 || errCode(t, rec) != "invalid_cursor" {
		t.Fatalf("cross-region cursor: %d %s", rec.Code, rec.Body)
	}
	// Analytics resolve regions the same way.
	rec = e.do("GET", "/api/v1/analytics/summary?"+window+"&region_id=demo-province", nil)
	if rec.Code != 200 || e.st.lastFilter.Geometry == nil {
		t.Fatalf("summary region: %d", rec.Code)
	}

	// No registry: 503.
	e2 := newEnv(seeded(), nil)
	rec = e2.do("GET", "/api/v1/earthquakes?"+window+"&region_id=demo-province", nil)
	if rec.Code != 503 || errCode(t, rec) != "region_data_unavailable" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if e2.st.callCount() != 0 {
		t.Fatal("store reached")
	}
}

func TestRegionsAndCapabilities(t *testing.T) {
	e := newEnv(seeded(), nil)
	rec := e.do("GET", "/api/v1/regions", nil)
	m := decode(t, rec)
	meta := m["meta"].(map[string]any)
	if rec.Code != 200 || len(m["data"].([]any)) != 0 || meta["available"] != false || meta["version"] != nil {
		t.Fatalf("unavailable: %s", rec.Body)
	}
	if c := decode(t, e.do("GET", "/api/v1/capabilities", nil))["data"].(map[string]any); c["region_filter"] != false ||
		c["location_notifications"] != false || c["analytics_timezone"] != "Asia/Jakarta" {
		t.Fatalf("caps %v", c)
	}

	parent := "p"
	geo := quake.Geometry{Type: "Polygon", Coordinates: [][][]float64{{{0, 0}, {1, 0}, {1, 1}, {0, 0}}}}
	reg := &regions.Registry{Version: "v9", Entries: []regions.Entry{
		{ID: "c1", Name: "City", Kind: "city", ParentID: &parent, Geometry: geo},
		{ID: "p", Name: "Prov", Kind: "province", Geometry: geo},
	}}
	e = newEnv(seeded(), func(o *Options) { o.Regions = reg })
	rec = e.do("GET", "/api/v1/regions", nil)
	if strings.Contains(rec.Body.String(), "geometry") || strings.Contains(rec.Body.String(), "coordinates") {
		t.Fatal("geometry leaked")
	}
	m = decode(t, rec)
	d := m["data"].([]any)
	if d[0].(map[string]any)["id"] != "p" || d[0].(map[string]any)["parent_id"] != nil || d[1].(map[string]any)["parent_id"] != "p" {
		t.Fatalf("order/parent: %s", rec.Body)
	}
	if m["meta"].(map[string]any)["available"] != true || m["meta"].(map[string]any)["version"] != "v9" {
		t.Fatalf("meta: %s", rec.Body)
	}
	if decode(t, e.do("GET", "/api/v1/capabilities", nil))["data"].(map[string]any)["region_filter"] != true {
		t.Fatal("region_filter should be true")
	}
}

func TestNearby(t *testing.T) {
	st := &fakeStore{nearby: []quake.DistanceEvent{
		{Earthquake: mkQuake("demo-a", fixedNow.Add(-time.Hour), 4), DistanceM: 0},
		{Earthquake: mkQuake("demo-b", fixedNow.Add(-time.Hour), 5), DistanceM: 3300},
	}}
	e := newEnv(st, nil)
	rec := e.do("GET", "/api/v1/earthquakes/nearby?lat=-6.18&lon=106.82&radius_km=5&limit=1", nil)
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if st.lastLimit != 2 {
		t.Fatalf("store limit %d", st.lastLimit)
	}
	m := decode(t, rec)
	if len(m["data"].([]any)) != 1 || m["meta"].(map[string]any)["truncated"] != true {
		t.Fatalf("truncation: %s", rec.Body)
	}
	if !strings.Contains(rec.Body.String(), `"distance_m":0`) {
		t.Fatalf("distance: %s", rec.Body)
	}
	rec = e.do("GET", "/api/v1/earthquakes/nearby?lat=-6.18&lon=106.82&radius_km=5&limit=25", nil)
	if m := decode(t, rec); m["meta"].(map[string]any)["truncated"] != false || !strings.Contains(rec.Body.String(), `"distance_m":3300`) {
		t.Fatalf("%s", rec.Body)
	}
	// Coordinates in the query never reach logs.
	if strings.Contains(e.logs.String(), "-6.18") || strings.Contains(e.logs.String(), "106.82") {
		t.Fatal("coordinates logged")
	}
}

func TestAnalytics(t *testing.T) {
	st := &fakeStore{}
	e := newEnv(st, nil)
	rec := e.do("GET", "/api/v1/analytics/summary?"+window, nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"data":{"count":0,"average_magnitude":null,"max_magnitude":null,"latest_event_at":null}`) {
		t.Fatalf("empty summary: %d %s", rec.Code, rec.Body)
	}
	if m := decode(t, rec)["meta"].(map[string]any); m["timezone"] != "Asia/Jakarta" {
		t.Fatalf("meta %v", m)
	}
	avg, mx := 4.666666, 6.0
	latest := time.Date(2026, 1, 1, 17, 0, 0, 0, time.UTC)
	st.summary = quake.Summary{Count: 3, AverageMagnitude: &avg, MaxMagnitude: &mx, LatestEventAt: &latest}
	rec = e.do("GET", "/api/v1/analytics/summary?"+window, nil)
	d := decode(t, rec)["data"].(map[string]any)
	if d["count"].(float64) != 3 || d["average_magnitude"].(float64) != 4.67 || d["latest_event_at"] != "2026-01-01T17:00:00.000Z" {
		t.Fatalf("summary %v", d)
	}

	// Trends: empty slice is [], WIB offset, null magnitudes.
	rec = e.do("GET", "/api/v1/analytics/trends?bucket=day&"+window, nil)
	if !strings.Contains(rec.Body.String(), `"data":[]`) {
		t.Fatalf("empty trends: %s", rec.Body)
	}
	a := 4.5
	st.buckets = []quake.Bucket{
		{Start: time.Date(2025, 12, 31, 17, 0, 0, 0, time.UTC), Count: 2, AverageMagnitude: &a, MaxMagnitude: &a},
		{Start: time.Date(2026, 1, 2, 17, 0, 0, 0, time.UTC), Count: 0},
	}
	rec = e.do("GET", "/api/v1/analytics/trends?bucket=day&"+window, nil)
	rows := decode(t, rec)["data"].([]any)
	if rows[0].(map[string]any)["bucket_start"] != "2026-01-01T00:00:00+07:00" ||
		rows[1].(map[string]any)["bucket_start"] != "2026-01-03T00:00:00+07:00" ||
		rows[1].(map[string]any)["average_magnitude"] != nil || rows[1].(map[string]any)["count"].(float64) != 0 {
		t.Fatalf("trends: %s", rec.Body)
	}
	if decode(t, rec)["meta"].(map[string]any)["bucket"] != "day" {
		t.Fatal("bucket meta")
	}
	// Missing bucket on trends is a parse error.
	if rec = e.do("GET", "/api/v1/analytics/trends?"+window, nil); rec.Code != 400 {
		t.Fatalf("missing bucket: %d", rec.Code)
	}
}

func TestDisabledNotificationRoute(t *testing.T) {
	st := seeded()
	e := newEnv(st, nil)
	id := "00000000-0000-4000-8000-000000000000"
	for _, m := range []string{"PUT", "DELETE"} {
		req := httptest.NewRequest(m, "/api/v1/me/devices/"+id+"?secret=1", strings.NewReader(`{"consent":true,"target":{"value":"TOKEN-SECRET"}}`))
		req.RemoteAddr = "192.0.2.1:1"
		req.Header.Set("Authorization", "Bearer SECRET")
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, req)
		if rec.Code != 503 || errCode(t, rec) != "notifications_disabled" || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: %d %s", m, rec.Code, rec.Body)
		}
		if strings.Contains(rec.Body.String(), id) {
			t.Fatal("id echoed")
		}
	}
	// Even a malformed ID gets the same uniform answer.
	if rec := e.do("PUT", "/api/v1/me/devices/not-a-uuid", nil); rec.Code != 503 {
		t.Fatalf("%d", rec.Code)
	}
	if st.callCount() != 0 {
		t.Fatal("disabled route touched the store")
	}
	for _, s := range []string{"SECRET", id, "secret=1"} {
		if strings.Contains(e.logs.String(), s) {
			t.Fatalf("log leaked %q", s)
		}
	}
}

func TestRateLimiterPerIPUsesRemoteAddrOnly(t *testing.T) {
	e := newEnv(seeded(), nil)
	send := func(remote string, hdr map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "/api/v1/regions", nil)
		req.RemoteAddr = remote
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, req)
		return rec
	}
	for i := 0; i < 30; i++ {
		if rec := send("198.51.100.7:1000", map[string]string{"X-Forwarded-For": "10.0.0." + string(rune('0'+i%10))}); rec.Code != 200 {
			t.Fatalf("request %d: %d", i, rec.Code)
		}
	}
	rec := send("198.51.100.7:2000", nil) // same IP, different port
	if rec.Code != 429 || errCode(t, rec) != "rate_limited" || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("expected 429: %d %v", rec.Code, rec.Header())
	}
	if send("198.51.100.8:1000", nil).Code != 200 {
		t.Fatal("other IP should be unaffected")
	}
	// health is not limited.
	for i := 0; i < 40; i++ {
		req := httptest.NewRequest("GET", "/health", nil)
		req.RemoteAddr = "198.51.100.7:1"
		rr := httptest.NewRecorder()
		e.h.ServeHTTP(rr, req)
		if rr.Code != 200 {
			t.Fatal("health limited")
		}
	}
}

func TestLimiterBoundsAndRefill(t *testing.T) {
	l := newLimiter()
	l.cap = 2
	now := fixedNow
	a, b, c := clientKey("192.0.2.1:1"), clientKey("192.0.2.2:1"), clientKey("192.0.2.3:1")
	if ok, _ := l.allow(a, now); !ok {
		t.Fatal("a")
	}
	if ok, _ := l.allow(b, now); !ok {
		t.Fatal("b")
	}
	if ok, _ := l.allow(c, now); ok {
		t.Fatal("full table must reject new keys")
	}
	if ok, _ := l.allow(c, now.Add(limiterTTL+time.Second)); !ok {
		t.Fatal("expired entries should be reclaimed")
	}
	if len(l.m) > 2 {
		t.Fatal("cap exceeded")
	}
	// Drain a bucket, then refill with time.
	l = newLimiter()
	for i := 0; i < 30; i++ {
		l.allow(a, now)
	}
	if ok, _ := l.allow(a, now); ok {
		t.Fatal("should be drained")
	}
	if ok, _ := l.allow(a, now.Add(time.Second)); !ok {
		t.Fatal("should refill")
	}
	// IPv6 grouped by /64.
	if clientKey("[2001:db8::1]:1") != clientKey("[2001:db8::2]:9") {
		t.Fatal("ipv6 /64 grouping")
	}
}

func TestConcurrencyCap(t *testing.T) {
	block := make(chan struct{})
	st := &blockingStore{fakeStore: seeded(), block: block}
	e := newEnv(st.fakeStore, nil)
	h := New(Options{Store: st, Logger: slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)),
		Now: func() time.Time { return fixedNow }})
	_ = e
	var wg sync.WaitGroup
	for i := 0; i < maxConcurrent; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			req := httptest.NewRequest("GET", "/api/v1/earthquakes?"+window, nil)
			req.RemoteAddr = "203.0.113." + string(rune('1'+i)) + ":1"
			h.ServeHTTP(httptest.NewRecorder(), req)
		}(i)
	}
	for st.entered() < maxConcurrent {
		time.Sleep(time.Millisecond)
	}
	req := httptest.NewRequest("GET", "/api/v1/earthquakes?"+window, nil)
	req.RemoteAddr = "203.0.113.200:1"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 429 || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("expected busy 429: %d", rec.Code)
	}
	close(block)
	wg.Wait()
}

type blockingStore struct {
	*fakeStore
	block chan struct{}
	n     int
	mu2   sync.Mutex
}

func (b *blockingStore) entered() int { b.mu2.Lock(); defer b.mu2.Unlock(); return b.n }

func (b *blockingStore) List(ctx context.Context, f quake.Filter, k *quake.PageKey, l int) ([]quake.Earthquake, error) {
	b.mu2.Lock()
	b.n++
	b.mu2.Unlock()
	<-b.block
	return nil, nil
}

func TestPanicRecovery(t *testing.T) {
	st := seeded()
	st.panicVal = "PAYLOAD-SECRET"
	e := newEnv(st, nil)
	rec := e.do("GET", "/api/v1/earthquakes?"+window, nil)
	if rec.Code != 500 || errCode(t, rec) != "internal_error" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if strings.Contains(e.logs.String(), "PAYLOAD-SECRET") || !strings.Contains(e.logs.String(), "panic recovered") {
		t.Fatalf("log: %s", e.logs)
	}
	// The server keeps working afterwards.
	if e.do("GET", "/health", nil).Code != 200 {
		t.Fatal("health after panic")
	}
}

func TestLogsOmitQueryAndPath(t *testing.T) {
	e := newEnv(seeded(), nil)
	e.do("GET", "/api/v1/earthquakes/very-secret-id", nil)
	e.do("GET", "/api/v1/earthquakes?"+window+"&cursor=ZZZZ", nil)
	e.do("GET", "/unknown/leaky-path?q=leaky", nil)
	logs := e.logs.String()
	for _, s := range []string{"very-secret-id", "ZZZZ", "leaky", "2025-12-31", "192.0.2.1"} {
		if strings.Contains(logs, s) {
			t.Fatalf("log contains %q:\n%s", s, logs)
		}
	}
	if !strings.Contains(logs, "/api/v1/earthquakes/{event_id}") || !strings.Contains(logs, "route=unmatched") {
		t.Fatalf("expected route templates:\n%s", logs)
	}
}

func TestNilStoreIsUnavailable(t *testing.T) {
	h := New(Options{Now: func() time.Time { return fixedNow }})
	req := httptest.NewRequest("GET", "/api/v1/earthquakes?"+window, nil)
	req.RemoteAddr = "192.0.2.1:1"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 503 {
		t.Fatalf("%d", rec.Code)
	}
}
