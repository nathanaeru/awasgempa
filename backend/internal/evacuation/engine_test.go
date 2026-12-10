package evacuation

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 8, 3, 0, 0, 0, time.UTC)

func mustEngine(t *testing.T) *Engine {
	t.Helper()
	e, err := Default()
	if err != nil {
		t.Fatalf("embedded rules invalid: %v", err)
	}
	return e
}

func near(t *testing.T, name string, got, want, tol float64) {
	t.Helper()
	if math.Abs(got-want) > tol {
		t.Fatalf("%s = %v, want %v (±%v)", name, got, want, tol)
	}
}

// Reference values were computed independently in Python from the published
// equations (Fukushima & Tanaka 1990; Worden et al. 2012; Wells & Coppersmith 1994).
func TestPGAMatchesReference(t *testing.T) {
	e := mustEngine(t)
	for _, c := range []struct{ m, r, pga float64 }{
		{5.0, 10, 152.323136},
		{5.4, 30.7, 71.460880},
		{6.0, 50, 65.685019},
		{6.5, 25, 190.615615},
		{7.0, 100, 54.645364},
		{7.7, 0, 623.519473},
		{7.7, 50, 201.845896},
		{8.0, 500, 1.352249},
	} {
		near(t, "pga", e.PGAGal(c.m, c.r), c.pga, 1e-4)
	}
}

func TestMMIMatchesReferenceAndIsContinuous(t *testing.T) {
	e := mustEngine(t)
	for _, c := range []struct{ pga, mmi float64 }{
		{0.1, 1}, {1.0, 1.71}, {10, 3.33}, {100, 5.8}, {300, 7.565349}, {600, 8.679160},
	} {
		near(t, "mmi", e.MMI(c.pga), c.mmi, 1e-5)
	}
	// Segment joints must not jump by more than rounding of the published coefficients.
	for _, l := range []float64{0.14, 1.57} {
		lo, hi := e.MMI(math.Pow(10, l-1e-9)), e.MMI(math.Pow(10, l+1e-9))
		if math.Abs(hi-lo) > 0.01 {
			t.Fatalf("discontinuity at log10(PGA)=%v: %v vs %v", l, lo, hi)
		}
	}
	if e.MMI(0) != 1 || e.MMI(1e9) != 10 {
		t.Fatal("MMI must be clamped to [1,10]")
	}
}

func TestRuptureLength(t *testing.T) {
	e := mustEngine(t)
	near(t, "L(6.0)", e.RuptureLengthKM(6.0), 12.589254, 1e-5)
	near(t, "L(7.7)", e.RuptureLengthKM(7.7), 126.765187, 1e-4)
}

func TestSIGBoundariesFollowBMKGTable(t *testing.T) {
	e := mustEngine(t)
	for _, c := range []struct {
		pga float64
		sig int
	}{
		{0, 1}, {2.89, 1}, {2.9, 2}, {88.9, 2}, {89, 3}, {167.9, 3}, {168, 4}, {563.9, 4}, {564, 5}, {5000, 5},
	} {
		if got := e.sigFor(c.pga).SIG; got != c.sig {
			t.Fatalf("PGA %v -> SIG %d, want %d", c.pga, got, c.sig)
		}
	}
}

func TestLevelLadder(t *testing.T) {
	e := mustEngine(t)
	want := map[int]string{1: "aman", 2: "waspada", 3: "siaga", 4: "awas", 5: "awas"}
	for sig, key := range want {
		if got := e.levelFor(sig).Key; got != key {
			t.Fatalf("SIG %d -> %s, want %s", sig, got, key)
		}
	}
}

func TestDepthClassesFollowBMKG(t *testing.T) {
	e := mustEngine(t)
	for _, c := range []struct {
		d float64
		n string
	}{{0, DepthShallow}, {59.9, DepthShallow}, {60, DepthIntermediate}, {300, DepthIntermediate}, {300.1, DepthDeep}} {
		if got := e.DepthClass(c.d); got != c.n {
			t.Fatalf("depth %v -> %s, want %s", c.d, got, c.n)
		}
	}
}

func TestTsunamiScreening(t *testing.T) {
	e := mustEngine(t)
	yes, no := true, false
	cases := []struct {
		m, d    float64
		off     *bool
		want    bool
		offKnow bool
	}{
		{7.0, 100, &yes, true, true},
		{6.9, 10, &yes, false, true},
		{7.7, 100.1, &yes, false, true},
		{7.7, 10, &no, false, true},
		{7.7, 10, nil, true, false}, // unknown offshore stays conservative
	}
	for _, c := range cases {
		got := e.TsunamiPotential(c.m, c.d, c.off)
		if got.Potential != c.want || got.OffshoreKnown != c.offKnow {
			t.Fatalf("M%v d%v -> %+v", c.m, c.d, got)
		}
	}
}

func TestHaversine(t *testing.T) {
	near(t, "same point", HaversineKM(-6.2, 106.8, -6.2, 106.8), 0, 1e-9)
	// One degree of latitude is about 111.2 km.
	near(t, "1 deg lat", HaversineKM(0, 100, 1, 100), 111.195, 0.01)
}

func ev(id string, m, depth, lat, lon float64, age time.Duration) Event {
	return Event{ID: id, Magnitude: m, DepthKM: depth, Lat: lat, Lon: lon, Time: t0.Add(-age)}
}

func TestAssessWorkedExample(t *testing.T) {
	e := mustEngine(t)
	// Site at (0,100); event ~20 km east, M6.0 depth 10 km.
	site := Site{Lat: 0, Lon: 100}
	lon := 100 + 20/111.195
	a := e.Assess(ev("e1", 6.0, 10, 0, lon, time.Minute), site, t0)
	if !a.Evaluated || a.SIG == nil || a.Level == nil {
		t.Fatalf("not evaluated: %+v", a)
	}
	near(t, "epicentral", a.EpicentralKM, 20, 0.1)
	near(t, "hypocentral", a.HypocentralKM, 22.4, 0.1)
	// Python reference: hypo 22.36 km, rupture distance 16.07 km, PGA ~200.6 gal, MMI ~6.9.
	near(t, "rupture", *a.RuptureKM, 16.1, 0.1)
	near(t, "pga", *a.PGAGal, 200.6, 0.5)
	near(t, "mmi", *a.MMI, 6.9, 0.1)
	if a.SIG.Scale != 4 || a.Level.Key != "awas" || a.Phase != PhaseDuring || a.DepthClass != DepthShallow {
		t.Fatalf("unexpected verdict: %+v", a)
	}
}

func TestAssessNotEvaluatedBelowModelRange(t *testing.T) {
	e := mustEngine(t)
	a := e.Assess(ev("small", 4.2, 10, 0, 100.05, time.Minute), Site{Lat: 0, Lon: 100}, t0)
	if a.Evaluated || a.Level != nil || a.PGAGal != nil || a.SIG != nil || !strings.Contains(a.Reason, "4,2") {
		t.Fatalf("small event must not be extrapolated: %+v", a)
	}
}

func TestAssessInvalidInput(t *testing.T) {
	e := mustEngine(t)
	for _, bad := range []Event{
		{ID: "x", Magnitude: math.NaN(), DepthKM: 10, Time: t0},
		{ID: "x", Magnitude: 6, DepthKM: -1, Time: t0},
		{ID: "x", Magnitude: 6, DepthKM: 10, Lat: 91, Time: t0},
	} {
		if a := e.Assess(bad, Site{}, t0); a.Evaluated || a.Reason == "" {
			t.Fatalf("accepted invalid event: %+v", bad)
		}
	}
}

func TestAssessNotesAndPhase(t *testing.T) {
	e := mustEngine(t)
	site := Site{Lat: 0, Lon: 100}
	deep := e.Assess(ev("deep", 6.5, 150, 0, 100.1, 10*time.Minute), site, t0)
	if deep.Phase != PhaseAfter || deep.DepthClass != DepthIntermediate || len(deep.Notes) == 0 {
		t.Fatalf("deep event: %+v", deep)
	}
	far := e.Assess(ev("far", 8.4, 20, 0, 104, 0), site, t0)
	joined := strings.Join(far.Notes, " | ")
	if !strings.Contains(joined, "di atas rentang") || !strings.Contains(joined, "di luar rentang") {
		t.Fatalf("extrapolation notes missing: %q", joined)
	}
}

func TestEvaluateOrdersAndSummarises(t *testing.T) {
	e := mustEngine(t)
	site := Site{Lat: 0, Lon: 100}
	events := []Event{
		ev("small", 4.0, 10, 0, 100.1, time.Minute),
		ev("far", 5.2, 10, 0, 102.0, time.Hour),
		ev("strong", 6.5, 15, 0, 100.1, 30*time.Second),
	}
	s, as, err := e.Evaluate(events, site, t0)
	if err != nil {
		t.Fatal(err)
	}
	if as[0].EventID != "strong" || as[len(as)-1].EventID != "small" {
		t.Fatalf("order: %v %v %v", as[0].EventID, as[1].EventID, as[2].EventID)
	}
	if s.TriggerEventID == nil || *s.TriggerEventID != "strong" || s.Level.Key != "awas" || s.Phase != PhaseDuring {
		t.Fatalf("summary: %+v", s)
	}
	if s.Counts != (Counts{Events: 3, Evaluated: 2, NotEvaluated: 1}) {
		t.Fatalf("counts: %+v", s.Counts)
	}
	// During phase must include the "during" guidance before the "after" guidance.
	lvl := e.rules.Levels.List[3]
	if len(s.Instructions) != len(lvl.During)+len(lvl.After) || s.Instructions[0] != lvl.During[0] {
		t.Fatalf("instructions: %v", s.Instructions)
	}
	if s.Tsunami != nil {
		t.Fatal("no tsunami expected")
	}
}

func TestEvaluateAfterPhaseDropsDuringGuidance(t *testing.T) {
	e := mustEngine(t)
	s, _, err := e.Evaluate([]Event{ev("old", 6.5, 15, 0, 100.1, time.Hour)}, Site{Lat: 0, Lon: 100}, t0)
	if err != nil || s.Phase != PhaseAfter {
		t.Fatalf("%v %+v", err, s)
	}
	lvl := e.rules.Levels.List[s.Level.ID]
	if len(s.Instructions) != len(lvl.After) || s.Instructions[0] != lvl.After[0] {
		t.Fatalf("instructions: %v", s.Instructions)
	}
}

func TestEvaluateEmptyIsSafe(t *testing.T) {
	e := mustEngine(t)
	s, as, err := e.Evaluate(nil, Site{Lat: 0, Lon: 100}, t0)
	if err != nil || len(as) != 0 || s.Level.Key != "aman" || s.Phase != PhaseNone || s.TriggerEventID != nil || s.Tsunami != nil {
		t.Fatalf("%v %+v", err, s)
	}
	if _, _, err := e.Evaluate(nil, Site{Lat: 100, Lon: 0}, t0); err == nil {
		t.Fatal("accepted invalid site")
	}
}

func TestTsunamiAdviceContextAndUnknownOffshore(t *testing.T) {
	e := mustEngine(t)
	yes, no := true, false
	big := ev("big", 7.7, 15, 0, 101, time.Minute)
	other := ev("big2", 7.2, 15, 0, 100.2, time.Minute)

	s, _, _ := e.Evaluate([]Event{other, big}, Site{Lat: 0, Lon: 100, Coastal: &yes}, t0)
	if s.Tsunami == nil || s.Tsunami.EventID != "big" || !strings.Contains(s.Tsunami.Advice, "evakuasi mandiri") ||
		!strings.Contains(s.Tsunami.Advice, e.rules.Tsunami.UnknownOffshoreNote) || len(s.Tsunami.OfficialLevels) != 3 {
		t.Fatalf("coastal advice: %+v", s.Tsunami)
	}
	s, _, _ = e.Evaluate([]Event{big}, Site{Lat: 0, Lon: 100, Coastal: &no}, t0)
	if s.Tsunami == nil || strings.Contains(s.Tsunami.Advice, "evakuasi mandiri") {
		t.Fatalf("general advice: %+v", s.Tsunami)
	}
	// Known inland epicentre: no tsunami advice. Known offshore: no unknown-offshore note.
	inland := big
	inland.Offshore = &no
	if s, _, _ = e.Evaluate([]Event{inland}, Site{Lat: 0, Lon: 100}, t0); s.Tsunami != nil {
		t.Fatal("inland epicentre must not get tsunami advice")
	}
	sea := big
	sea.Offshore = &yes
	s, _, _ = e.Evaluate([]Event{sea}, Site{Lat: 0, Lon: 100}, t0)
	if s.Tsunami == nil || strings.Contains(s.Tsunami.Advice, e.rules.Tsunami.UnknownOffshoreNote) {
		t.Fatalf("offshore advice: %+v", s.Tsunami)
	}
}

// The engine must never invent an official tsunami status.
func TestNoOfficialTsunamiStatusIsComputed(t *testing.T) {
	e := mustEngine(t)
	s, as, _ := e.Evaluate([]Event{ev("big", 7.7, 15, 0, 100.5, 0)}, Site{Lat: 0, Lon: 100}, t0)
	raw, _ := json.Marshal(struct {
		S Summary
		A []Assessment
	}{s, as})
	if strings.Contains(string(raw), `"status"`) {
		t.Fatalf("unexpected status field: %s", raw)
	}
}

func TestEmbeddedRulesMatchSourceTables(t *testing.T) {
	r := mustEngine(t).Rules()
	if r.Tsunami.MinMagnitude != 7.0 || r.Tsunami.MaxDepthKM != 100 {
		t.Fatalf("tsunami screening: %+v", r.Tsunami)
	}
	pga := []float64{0, 2.9, 89, 168, 564}
	for i, c := range r.SIGScale.Classes {
		if c.PGAGalMin != pga[i] {
			t.Fatalf("SIG %d pga_gal_min %v, want %v", c.SIG, c.PGAGalMin, pga[i])
		}
	}
	if r.Policy.DefaultRadiusKM > maxRadiusKM {
		t.Fatal("default radius exceeds API limit")
	}
}

func TestParseRejectsBadRules(t *testing.T) {
	good := string(defaultRulesJSON)
	mut := func(old, new string) string {
		if !strings.Contains(good, old) {
			t.Fatalf("test fixture missing %q", old)
		}
		return strings.Replace(good, old, new, 1)
	}
	for name, doc := range map[string]string{
		"unknown field":         mut(`"version"`, `"vershun"`),
		"empty version":         mut(`"version": "2026-12-08.1"`, `"version": ""`),
		"wrong gmpe":            mut(`"fukushima_tanaka_1990"`, `"other"`),
		"c2 not positive":       mut(`"c2": 0.032`, `"c2": 0`),
		"sig not increasing":    mut(`"pga_gal_min": 89`, `"pga_gal_min": 2.9`),
		"sig first not zero":    mut(`"pga_gal_min": 0`, `"pga_gal_min": 1`),
		"level gap in min_sig":  mut(`"min_sig": 1`, `"min_sig": 2`),
		"bad color":             mut(`"#19C37D"`, `"green"`),
		"depth order":           mut(`"deep_above_km": 300`, `"deep_above_km": 10`),
		"radius over api limit": mut(`"default_radius_km": 300`, `"default_radius_km": 900`),
		"trailing data":         good + ` {}`,
		"not json":              `nope`,
	} {
		if _, err := Parse([]byte(doc)); err == nil {
			t.Fatalf("%s: accepted invalid rules", name)
		}
	}
}

func TestLoadFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "rules.json")
	if err := os.WriteFile(p, defaultRulesJSON, 0o600); err != nil {
		t.Fatal(err)
	}
	if e, err := LoadFile(p); err != nil || e.Version() == "" {
		t.Fatalf("%v", err)
	}
	if _, err := LoadFile(filepath.Join(dir, "missing.json")); err == nil {
		t.Fatal("missing file accepted")
	}
	if _, err := LoadFile(dir); err == nil {
		t.Fatal("directory accepted")
	}
}
