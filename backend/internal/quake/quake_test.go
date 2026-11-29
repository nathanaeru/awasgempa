package quake

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"math"
	"net/url"
	"strings"
	"testing"
	"time"
)

var now = time.Date(2026, 11, 24, 3, 4, 5, 678901234, time.UTC)

func q(t *testing.T, raw string) url.Values {
	t.Helper()
	v, err := url.ParseQuery(raw)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func wantQueryErr(t *testing.T, err error, code, field string) {
	t.Helper()
	var qe *QueryError
	if !errors.As(err, &qe) {
		t.Fatalf("want QueryError(%s,%s), got %v", code, field, err)
	}
	if qe.Code != code || (field != "" && qe.Field != field) {
		t.Fatalf("got %+v, want %s/%s", qe, code, field)
	}
	if qe.Error() == "" {
		t.Fatal("empty Error()")
	}
}

const win = "from=2025-12-31T17:00:00Z&to=2026-01-03T00:00:00Z"

func TestParseListDefaultsAndFilters(t *testing.T) {
	f, key, limit, err := ParseList(q(t, ""), now)
	if err != nil || key != nil || limit != DefaultListLimit {
		t.Fatalf("%v %v %d", err, key, limit)
	}
	if !f.To.Equal(now.Truncate(time.Millisecond)) || f.To.Sub(f.From) != DefaultWindow {
		t.Fatalf("window %v %v", f.From, f.To)
	}
	f, _, limit, err = ParseList(q(t, win+"&min_magnitude=-0&max_magnitude=6.5&bbox=106,-7,107.5,-6&region_id=demo-province&limit=2"), now)
	if err != nil || limit != 2 {
		t.Fatal(err)
	}
	if *f.MinMagnitude != 0 || math.Signbit(*f.MinMagnitude) || *f.MaxMagnitude != 6.5 {
		t.Fatal("magnitudes")
	}
	if *f.BBox != [4]float64{106, -7, 107.5, -6} || f.RegionID != "demo-province" {
		t.Fatalf("%+v", f)
	}
	// Offsets normalize to UTC.
	f, _, _, err = ParseList(q(t, "from=2026-01-01T00:00:00%2B07:00&to=2026-01-02T00:00:00.123%2B07:00"), now)
	if err != nil || MillisUTC(f.From) != "2025-12-31T17:00:00.000Z" || MillisUTC(f.To) != "2026-01-01T17:00:00.123Z" {
		t.Fatalf("%v %v", err, f)
	}
	f, _, _, err = ParseList(q(t, "from=2026-01-02T00:00:00%2B23:59&to=2026-01-02T00:00:00-23:59"), now)
	if err != nil || MillisUTC(f.From) != "2026-01-01T00:01:00.000Z" || MillisUTC(f.To) != "2026-01-02T23:59:00.000Z" {
		t.Fatalf("offset boundary: %v %v", err, f)
	}
}

func TestParseListRejects(t *testing.T) {
	cases := map[string]string{
		"from only":         "from=2026-01-01T00:00:00Z",
		"to only":           "to=2026-01-01T00:00:00Z",
		"dup key":           win + "&limit=1&limit=2",
		"dup from":          "from=2026-01-01T00:00:00Z&from=2026-01-01T00:00:00Z&to=2026-01-02T00:00:00Z",
		"unknown":           "offset=1",
		"empty value":       "limit=",
		"no offset":         "from=2026-01-01T00:00:00&to=2026-01-02T00:00:00",
		"plus decoded":      "from=2026-01-01T00:00:00+07:00&to=2026-01-02T00:00:00Z",
		"offset hour 24":    "from=2026-01-02T00:00:00%2B24:00&to=2026-01-03T00:00:00Z",
		"offset minute 60":  "from=2026-01-01T00:00:00Z&to=2026-01-02T00:00:00-07:60",
		"micro":             "from=2026-01-01T00:00:00.1234Z&to=2026-01-02T00:00:00Z",
		"date only":         "from=2026-01-01&to=2026-01-02",
		"reversed":          "from=2026-01-02T00:00:00Z&to=2026-01-01T00:00:00Z",
		"equal":             "from=2026-01-01T00:00:00Z&to=2026-01-01T00:00:00Z",
		"too wide":          "from=2025-01-01T00:00:00Z&to=2026-01-03T00:00:00Z",
		"year range":        "from=1800-01-01T00:00:00Z&to=1800-01-02T00:00:00Z",
		"limit 0":           "limit=0",
		"limit 201":         "limit=201",
		"limit float":       "limit=1.5",
		"limit plus":        "limit=%2B5",
		"mag low":           "min_magnitude=-3.1",
		"mag high":          "max_magnitude=10.1",
		"mag order":         "min_magnitude=5&max_magnitude=4",
		"mag exp":           "min_magnitude=1e1",
		"mag nan":           "min_magnitude=NaN",
		"mag inf":           "max_magnitude=Inf",
		"mag precision":     "min_magnitude=1.1234567890123456",
		"bbox count":        "bbox=1,2,3",
		"bbox west>=east":   "bbox=107,-7,106,-6",
		"bbox wrap":         "bbox=170,-7,-170,-6",
		"bbox lat":          "bbox=106,-91,107,-6",
		"bbox lon":          "bbox=106,-7,181,-6",
		"bbox south>=north": "bbox=106,-6,107,-7",
		"region bad":        "region_id=Bad_ID",
		"region long":       "region_id=" + strings.Repeat("a", 65),
		"control":           "region_id=a%00b",
		"invalid utf8":      "region_id=%ff",
		"long value":        "region_id=" + strings.Repeat("a", 300),
	}
	for name, raw := range cases {
		if _, _, _, err := ParseList(q(t, raw), now); err == nil {
			t.Errorf("%s: expected error", name)
		} else {
			wantQueryErr(t, err, "invalid_query", "")
		}
	}
	// Too many params.
	var parts []string
	for i := 0; i < 20; i++ {
		parts = append(parts, "x"+string(rune('a'+i))+"=1")
	}
	if _, _, _, err := ParseList(q(t, strings.Join(parts, "&")), now); err == nil {
		t.Error("too many params accepted")
	}
	// Non-ASCII unknown key must not be echoed.
	_, _, _, err := ParseList(url.Values{"é": {"1"}}, now)
	var qe *QueryError
	if !errors.As(err, &qe) || qe.Field != "" {
		t.Errorf("unsafe field echoed: %+v", qe)
	}
}

func TestCursorRoundTripAndBinding(t *testing.T) {
	f, _, _, err := ParseList(q(t, win+"&min_magnitude=4&region_id=demo-province"), now)
	if err != nil {
		t.Fatal(err)
	}
	f.RegionVersion = "fixture-v1"
	last := PageKey{Datetime: time.Date(2026, 1, 1, 17, 0, 0, 999999, time.UTC), EventID: "demo-b"}
	cur, err := EncodeCursor(f, last)
	if err != nil {
		t.Fatal(err)
	}
	if len(cur) > MaxCursorLen || strings.ContainsAny(cur, "=+/") {
		t.Fatalf("cursor shape %q", cur)
	}

	// Continuation without from/to restores the window.
	g, key, _, err := ParseList(q(t, "min_magnitude=4&region_id=demo-province&cursor="+cur), now)
	if err != nil || key == nil {
		t.Fatalf("%v %v", err, key)
	}
	if !g.From.Equal(f.From) || !g.To.Equal(f.To) {
		t.Fatal("window not restored")
	}
	if key.EventID != "demo-b" || MillisUTC(key.Datetime) != "2026-01-01T17:00:00.000Z" {
		t.Fatalf("key %+v", key)
	}
	g.RegionVersion = "fixture-v1"
	if err := ValidateCursor(g, key); err != nil {
		t.Fatal(err)
	}
	if err := ValidateCursor(g, nil); err != nil {
		t.Fatal(err)
	}

	// Mismatches are invalid_cursor.
	h := g
	h.RegionVersion = "fixture-v2"
	wantQueryErr(t, ValidateCursor(h, key), "invalid_cursor", "cursor")
	h = g
	m := 5.0
	h.MinMagnitude = &m
	wantQueryErr(t, ValidateCursor(h, key), "invalid_cursor", "cursor")
	h = g
	h.RegionID = "other"
	wantQueryErr(t, ValidateCursor(h, key), "invalid_cursor", "cursor")
	h = g
	h.BBox = &[4]float64{1, 1, 2, 2}
	wantQueryErr(t, ValidateCursor(h, key), "invalid_cursor", "cursor")

	// Explicit window must equal the cursor's.
	_, _, _, err = ParseList(q(t, "from=2025-12-31T17:00:00Z&to=2026-01-02T00:00:00Z&cursor="+cur), now)
	wantQueryErr(t, err, "invalid_cursor", "cursor")
	// Same window explicitly is fine.
	if _, _, _, err = ParseList(q(t, win+"&cursor="+cur), now); err != nil {
		t.Fatal(err)
	}
}

func TestCursorRejectsMalformed(t *testing.T) {
	f := Filter{From: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), To: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)}
	good, err := EncodeCursor(f, PageKey{Datetime: f.From.Add(time.Hour), EventID: "e1"})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := base64.RawURLEncoding.DecodeString(good)
	enc := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	var tok map[string]any
	_ = json.Unmarshal(raw, &tok)
	with := func(k string, v any) string {
		m := map[string]any{}
		for kk, vv := range tok {
			m[kk] = vv
		}
		if v == nil {
			delete(m, k)
		} else {
			m[k] = v
		}
		b, _ := json.Marshal(m)
		return enc(string(b))
	}
	cases := map[string]string{
		"not base64":    "!!!",
		"padded":        good + "=",
		"std alphabet":  strings.NewReplacer("-", "+", "_", "/").Replace(good) + "+",
		"trailing json": enc(string(raw) + `{}`),
		"trailing text": enc(string(raw) + ` x`),
		"unknown field": with("extra", 1),
		"missing id":    with("id", nil),
		"version 2":     with("v", 2),
		"version 0":     with("v", 0),
		"bad hash":      with("h", strings.Repeat("g", 64)),
		"short hash":    with("h", "abcd"),
		"upper hash":    with("h", strings.Repeat("A", 64)),
		"slash id":      with("id", "a/b"),
		"time outside":  with("t", "2026-01-02T00:00:00.000Z"),
		"time before":   with("t", "2025-12-31T23:59:59.999Z"),
		"no millis":     with("t", "2026-01-01T01:00:00Z"),
		"offset time":   with("t", "2026-01-01T08:00:00.000+07:00"),
		"window rev":    with("from", "2026-01-03T00:00:00.000Z"),
		"window wide":   with("from", "2024-01-01T00:00:00.000Z"),
		"null":          enc("null"),
		"array":         enc("[]"),
		"empty obj":     enc("{}"),
		"oversize":      strings.Repeat("A", MaxCursorLen+1),
	}
	for name, c := range cases {
		_, _, _, err := ParseList(url.Values{"cursor": {c}}, now)
		if err == nil {
			t.Errorf("%s: accepted", name)
			continue
		}
		wantQueryErr(t, err, map[bool]string{true: "invalid_cursor", false: "invalid_query"}[name != "oversize"], "")
	}
}

func TestEncodeCursorValidatesPosition(t *testing.T) {
	f := Filter{From: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), To: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)}
	for name, k := range map[string]PageKey{
		"outside": {Datetime: f.To, EventID: "e"},
		"before":  {Datetime: f.From.Add(-time.Millisecond), EventID: "e"},
		"id":      {Datetime: f.From, EventID: "a/b"},
		"empty":   {Datetime: f.From},
	} {
		if _, err := EncodeCursor(f, k); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	bad := Filter{From: f.To, To: f.From}
	if _, err := EncodeCursor(bad, PageKey{Datetime: f.From, EventID: "e"}); err == nil {
		t.Error("bad window accepted")
	}
}

func TestFilterHashNormalization(t *testing.T) {
	base := Filter{From: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), To: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)}
	h0, err := filterHash(base)
	if err != nil {
		t.Fatal(err)
	}
	// Sub-millisecond and non-UTC representations of the same window.
	f := base
	f.From = f.From.Add(500 * time.Microsecond).In(Jakarta)
	if h, _ := filterHash(f); h != h0 {
		t.Error("resolved time not normalized")
	}
	// Negative vs positive zero.
	negZero := math.Copysign(0, -1)
	a, b := negZero, 0.0
	f1, f2 := base, base
	f1.MinMagnitude, f2.MinMagnitude = &a, &b
	h1, _ := filterHash(f1)
	h2, _ := filterHash(f2)
	if h1 != h2 || h1 == h0 {
		t.Error("zero sign / presence handling")
	}
	f1.BBox = &[4]float64{negZero, -1, 1, 1}
	f2.BBox = &[4]float64{0, -1, 1, 1}
	h1, _ = filterHash(f1)
	h2, _ = filterHash(f2)
	if h1 != h2 {
		t.Error("bbox zero sign")
	}
	// Region version is ignored without region, bound with one.
	f3 := base
	f3.RegionVersion = "v9"
	if h, _ := filterHash(f3); h != h0 {
		t.Error("version without region should not matter")
	}
	f3.RegionID = "x"
	h3, _ := filterHash(f3)
	f3.RegionVersion = "v8"
	h4, _ := filterHash(f3)
	if h3 == h4 {
		t.Error("region version not bound")
	}
	// Optional min vs max differ.
	m := 4.0
	f5, f6 := base, base
	f5.MinMagnitude, f6.MaxMagnitude = &m, &m
	h5, _ := filterHash(f5)
	h6, _ := filterHash(f6)
	if h5 == h6 {
		t.Error("min/max collision")
	}
	nan := math.NaN()
	f7 := base
	f7.MinMagnitude = &nan
	if _, err := filterHash(f7); err == nil {
		t.Error("NaN accepted")
	}
}

func TestParseNearby(t *testing.T) {
	f, c, m, limit, err := ParseNearby(q(t, win+"&lat=-6.18&lon=106.82&radius_km=5"), now)
	if err != nil {
		t.Fatal(err)
	}
	if c.Type != "Point" || c.Coordinates != [2]float64{106.82, -6.18} || m != 5000 || limit != DefaultNearbyLimit {
		t.Fatalf("%+v %v %d", c, m, limit)
	}
	if f.BBox != nil || f.RegionID != "" {
		t.Fatal("unexpected spatial filters")
	}
	_, _, m, limit, err = ParseNearby(q(t, "lat=0&lon=0&radius_km=500&limit=100"), now)
	if err != nil || m != 500000 || limit != 100 {
		t.Fatalf("%v %v %d", err, m, limit)
	}
	for name, raw := range map[string]string{
		"missing lat": "lon=1&radius_km=1",
		"missing lon": "lat=1&radius_km=1",
		"missing rad": "lat=1&lon=1",
		"lat range":   "lat=91&lon=1&radius_km=1",
		"lon range":   "lat=1&lon=-181&radius_km=1",
		"radius zero": "lat=1&lon=1&radius_km=0",
		"radius -0":   "lat=1&lon=1&radius_km=-0",
		"radius big":  "lat=1&lon=1&radius_km=500.001",
		"radius neg":  "lat=1&lon=1&radius_km=-1",
		"limit 101":   "lat=1&lon=1&radius_km=1&limit=101",
		"bbox":        "lat=1&lon=1&radius_km=1&bbox=1,2,3,4",
		"region":      "lat=1&lon=1&radius_km=1&region_id=x",
		"cursor":      "lat=1&lon=1&radius_km=1&cursor=x",
		"dup lat":     "lat=1&lat=2&lon=1&radius_km=1",
		"from only":   "lat=1&lon=1&radius_km=1&from=2026-01-01T00:00:00Z",
		"mag order":   "lat=1&lon=1&radius_km=1&min_magnitude=5&max_magnitude=4",
	} {
		if _, _, _, _, err := ParseNearby(q(t, raw), now); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestParseAnalytics(t *testing.T) {
	f, b, err := ParseAnalytics(q(t, win), false)
	if err != nil || b != "" || f.From.IsZero() {
		t.Fatalf("%v %q", err, b)
	}
	if _, b, err = ParseAnalytics(q(t, win+"&bucket=day&bbox=1,1,2,2&region_id=x"), true); err != nil || b != "day" {
		t.Fatalf("%v %q", err, b)
	}
	// Summary allows 7,320 days, not more.
	if _, _, err = ParseAnalytics(q(t, "from=2006-01-01T00:00:00Z&to=2026-01-01T00:00:00Z"), false); err != nil {
		t.Errorf("7305-day summary: %v", err)
	}
	if _, _, err = ParseAnalytics(q(t, "from=2000-01-01T00:00:00Z&to=2026-01-01T00:00:00Z"), false); err == nil {
		t.Error("9497-day summary accepted")
	}
	// Day max 366 days, month max 7320.
	if _, _, err = ParseAnalytics(q(t, "from=2025-01-01T00:00:00Z&to=2026-01-02T00:00:00Z&bucket=day"), true); err != nil {
		t.Errorf("366-day day trend: %v", err)
	}
	if _, _, err = ParseAnalytics(q(t, "from=2025-01-01T00:00:00Z&to=2026-01-02T00:00:00.001Z&bucket=day"), true); err == nil {
		t.Error("366d+1ms day trend accepted")
	}
	if _, _, err = ParseAnalytics(q(t, "from=2006-01-01T00:00:00Z&to=2026-01-01T00:00:00Z&bucket=month"), true); err != nil {
		t.Errorf("month trend: %v", err)
	}
	for name, tc := range map[string]struct {
		raw   string
		trend bool
	}{
		"no window":     {"", false},
		"from only":     {"from=2026-01-01T00:00:00Z", false},
		"limit":         {win + "&limit=5", false},
		"cursor":        {win + "&cursor=x", false},
		"bucket in sum": {win + "&bucket=day", false},
		"no bucket":     {win, true},
		"bad bucket":    {win + "&bucket=week", true},
		"dup bucket":    {win + "&bucket=day&bucket=day", true},
	} {
		if _, _, err := ParseAnalytics(q(t, tc.raw), tc.trend); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestValidEventID(t *testing.T) {
	ok := []string{"demo-a", "20260101T000000_106.82_-6.18", "é", strings.Repeat("a", 256), "a b"}
	bad := []string{"", "a/b", " a", "a ", "a\nb", "a\x00", string([]byte{0xff}), strings.Repeat("a", 257), " x"}
	for _, s := range ok {
		if !ValidEventID(s) {
			t.Errorf("%q rejected", s)
		}
	}
	for _, s := range bad {
		if ValidEventID(s) {
			t.Errorf("%q accepted", s)
		}
	}
}

func TestMillisUTC(t *testing.T) {
	tm := time.Date(2026, 1, 1, 7, 0, 0, 123999999, Jakarta)
	if got := MillisUTC(tm); got != "2026-01-01T00:00:00.123Z" {
		t.Fatal(got)
	}
}

func TestDTOJSON(t *testing.T) {
	note := "dirasakan"
	e := Earthquake{EventID: "demo-a", Datetime: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), Magnitude: 4.5, DepthKM: 10,
		Region: "Fixture region", Location: Point{"Point", [2]float64{106.82, -6.18}}}
	b, _ := json.Marshal(e)
	want := `{"event_id":"demo-a","datetime":"2026-01-01T00:00:00.000Z","magnitude":4.5,"depth_km":10,"region":"Fixture region","source_note":null,"location":{"type":"Point","coordinates":[106.82,-6.18]}}`
	if string(b) != want {
		t.Fatalf("%s", b)
	}
	e.SourceNote = &note
	d := DistanceEvent{Earthquake: e, DistanceM: 3300}
	b, _ = json.Marshal([]DistanceEvent{d})
	var got []map[string]any
	if err := json.Unmarshal(b, &got); err != nil || got[0]["distance_m"] != float64(3300) || got[0]["event_id"] != "demo-a" || got[0]["source_note"] != "dirasakan" {
		t.Fatalf("%v %s", err, b)
	}
	if err := e.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, mut := range map[string]func(*Earthquake){
		"mag":   func(e *Earthquake) { e.Magnitude = 10.5 },
		"nan":   func(e *Earthquake) { e.Magnitude = math.NaN() },
		"depth": func(e *Earthquake) { e.DepthKM = -1 },
		"lat":   func(e *Earthquake) { e.Location.Coordinates[1] = 91 },
		"type":  func(e *Earthquake) { e.Location.Type = "Polygon" },
		"id":    func(e *Earthquake) { e.EventID = "" },
		"time":  func(e *Earthquake) { e.Datetime = time.Time{} },
	} {
		c := e
		mut(&c)
		if !errors.Is(c.Validate(), ErrInvalidCatalogue) {
			t.Errorf("%s not rejected", name)
		}
	}
}

func TestSummaryAndBucketJSON(t *testing.T) {
	b, _ := json.Marshal(Summary{})
	if string(b) != `{"count":0,"average_magnitude":null,"max_magnitude":null,"latest_event_at":null}` {
		t.Fatalf("%s", b)
	}
	avg, mx := 4.666666, 6.0
	at := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	b, _ = json.Marshal(Summary{Count: 3, AverageMagnitude: &avg, MaxMagnitude: &mx, LatestEventAt: &at})
	if string(b) != `{"count":3,"average_magnitude":4.67,"max_magnitude":6,"latest_event_at":"2026-01-02T00:00:00.000Z"}` {
		t.Fatalf("%s", b)
	}
	start := time.Date(2025, 12, 31, 17, 0, 0, 0, time.UTC)
	b, _ = json.Marshal(Bucket{Start: start, Count: 0})
	if string(b) != `{"bucket_start":"2026-01-01T00:00:00+07:00","count":0,"average_magnitude":null,"max_magnitude":null}` {
		t.Fatalf("%s", b)
	}
}

func TestFillBuckets(t *testing.T) {
	from := time.Date(2025, 12, 31, 17, 0, 0, 0, time.UTC)
	avg := func(v float64) *float64 { return &v }
	got := []Bucket{
		{Start: time.Date(2025, 12, 31, 17, 0, 0, 0, time.UTC), Count: 2, AverageMagnitude: avg(4.5), MaxMagnitude: avg(5)},
		{Start: time.Date(2026, 1, 1, 17, 0, 0, 0, time.UTC), Count: 1, AverageMagnitude: avg(6), MaxMagnitude: avg(6)},
		{Start: time.Date(2030, 1, 1, 17, 0, 0, 0, time.UTC), Count: 9}, // outside, dropped
	}
	to := time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)
	out, err := FillBuckets(from, to, IntervalDay, got)
	if err != nil || len(out) != 3 {
		t.Fatalf("%v %d", err, len(out))
	}
	if out[0].Count != 2 || out[1].Count != 1 || out[2].Count != 0 || out[2].AverageMagnitude != nil || out[2].MaxMagnitude != nil {
		t.Fatalf("%+v", out)
	}
	if out[2].Start.Format(time.RFC3339) != "2026-01-03T00:00:00+07:00" {
		t.Fatal(out[2].Start)
	}
	// `to` exactly on a WIB boundary: no extra bucket.
	out, _ = FillBuckets(from, time.Date(2026, 1, 2, 17, 0, 0, 0, time.UTC), IntervalDay, got)
	if len(out) != 2 {
		t.Fatalf("boundary: %d", len(out))
	}
	// Month buckets across a year end, partial first bucket.
	out, err = FillBuckets(time.Date(2025, 12, 15, 0, 0, 0, 0, time.UTC), time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC), IntervalMonth, nil)
	if err != nil || len(out) != 3 || out[0].Start.Format(time.RFC3339) != "2025-12-01T00:00:00+07:00" {
		t.Fatalf("%v %+v", err, out)
	}
	if _, err := FillBuckets(from, to, "week", nil); err == nil {
		t.Error("bad interval accepted")
	}
	if out, _ := FillBuckets(to, from, IntervalDay, nil); out == nil || len(out) != 0 {
		t.Error("reversed window should be empty non-nil")
	}
}

func TestRound2(t *testing.T) {
	if Round2(4.666) != 4.67 || Round2(4.5) != 4.5 || Round2(-1.005) == 0 {
		t.Fatal("round2")
	}
}
