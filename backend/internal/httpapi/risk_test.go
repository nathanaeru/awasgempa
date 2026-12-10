package httpapi

import (
	"strings"
	"testing"
	"time"

	"awasgempa/backend/internal/evacuation"
	"awasgempa/backend/internal/quake"
)

func (e env) policy() evacuation.Policy {
	eng, _ := evacuation.Default()
	return eng.Policy()
}

func riskStore() *fakeStore {
	// Epicentre exactly at the query point, so distance is only the depth.
	strong := mkQuake("demo-strong", fixedNow.Add(-30*time.Second), 6.5)
	small := mkQuake("demo-small", fixedNow.Add(-time.Hour), 4.2)
	return &fakeStore{nearby: []quake.DistanceEvent{
		{Earthquake: small, DistanceM: 1000},
		{Earthquake: strong, DistanceM: 2000},
	}}
}

const riskQ = "/api/v1/risk?lat=-6.18&lon=106.82"

func TestRiskVerdictAndOrdering(t *testing.T) {
	st := riskStore()
	e := newEnv(st, nil)
	rec := e.do("GET", riskQ, nil)
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	m := decode(t, rec)
	data := m["data"].(map[string]any)
	if data["level"].(map[string]any)["key"] != "awas" || data["trigger_event_id"] != "demo-strong" || data["phase"] != "during" {
		t.Fatalf("verdict: %s", rec.Body)
	}
	items := data["assessments"].([]any)
	if len(items) != 2 || items[0].(map[string]any)["event"].(map[string]any)["event_id"] != "demo-strong" {
		t.Fatalf("ordering: %s", rec.Body)
	}
	small := items[1].(map[string]any)["assessment"].(map[string]any)
	if small["evaluated"] != false || small["level"] != nil || small["pga_gal"] != nil {
		t.Fatalf("small event must be reported as not evaluated: %v", small)
	}
	counts := data["counts"].(map[string]any)
	if counts["evaluated"] != float64(1) || counts["not_evaluated"] != float64(1) {
		t.Fatalf("counts: %v", counts)
	}
	if data["disclaimer"] == "" || data["rules_version"] == "" {
		t.Fatal("disclaimer and rules_version must be present")
	}
}

func TestRiskDefaultsComeFromPolicy(t *testing.T) {
	st := riskStore()
	e := newEnv(st, nil)
	rec := e.do("GET", riskQ, nil)
	if rec.Code != 200 {
		t.Fatal(rec.Body)
	}
	pol := e.policy()
	f := st.lastFilter
	if got := f.To.Sub(f.From); got != time.Duration(pol.DefaultLookbackHours*float64(time.Hour)) {
		t.Fatalf("lookback %v", got)
	}
	if f.MinMagnitude == nil || *f.MinMagnitude != pol.DefaultMinMagnitude {
		t.Fatalf("min magnitude %v", f.MinMagnitude)
	}
	if st.lastLimit != quake.MaxNearbyLimit+1 {
		t.Fatalf("store limit %d", st.lastLimit)
	}
	meta := decode(t, rec)["meta"].(map[string]any)
	if meta["radius_km"] != pol.DefaultRadiusKM || meta["truncated"] != false {
		t.Fatalf("meta: %v", meta)
	}
}

func TestRiskExplicitParametersOverrideDefaults(t *testing.T) {
	st := riskStore()
	e := newEnv(st, nil)
	rec := e.do("GET", riskQ+"&radius_km=50&min_magnitude=3&limit=1&"+window, nil)
	if rec.Code != 200 {
		t.Fatal(rec.Body)
	}
	if st.lastFilter.MinMagnitude == nil || *st.lastFilter.MinMagnitude != 3 || st.lastLimit != 2 {
		t.Fatalf("filter %+v limit %d", st.lastFilter, st.lastLimit)
	}
	if !st.lastFilter.From.Equal(time.Date(2025, 12, 31, 17, 0, 0, 0, time.UTC)) {
		t.Fatalf("explicit window ignored: %v", st.lastFilter.From)
	}
	if decode(t, rec)["meta"].(map[string]any)["truncated"] != true {
		t.Fatalf("truncation: %s", rec.Body)
	}
}

func tsunamiAdvice(t *testing.T, body map[string]any) string {
	t.Helper()
	ts, ok := body["data"].(map[string]any)["tsunami"].(map[string]any)
	if !ok {
		t.Fatalf("no tsunami advice: %v", body)
	}
	return ts["advice"].(string)
}

func TestRiskCoastalChangesTsunamiAdvice(t *testing.T) {
	big := mkQuake("demo-big", fixedNow.Add(-time.Minute), 7.7)
	st := &fakeStore{nearby: []quake.DistanceEvent{{Earthquake: big, DistanceM: 50000}}}
	e := newEnv(st, nil)
	rec := e.do("GET", riskQ+"&coastal=true", nil)
	if rec.Code != 200 || !strings.Contains(tsunamiAdvice(t, decode(t, rec)), "evakuasi mandiri") ||
		!strings.Contains(rec.Body.String(), `"coastal":true`) {
		t.Fatalf("coastal: %d %s", rec.Code, rec.Body)
	}
	rec = e.do("GET", riskQ, nil)
	if rec.Code != 200 || strings.Contains(tsunamiAdvice(t, decode(t, rec)), "evakuasi mandiri") {
		t.Fatalf("non-coastal: %s", rec.Body)
	}
}

func TestRiskValidation(t *testing.T) {
	e := newEnv(riskStore(), nil)
	for name, target := range map[string]string{
		"missing lat":      "/api/v1/risk?lon=106.82",
		"bad coastal":      riskQ + "&coastal=yes",
		"empty coastal":    riskQ + "&coastal=",
		"duplicate param":  riskQ + "&coastal=true&coastal=false",
		"unknown param":    riskQ + "&foo=1",
		"radius too large": riskQ + "&radius_km=501",
		"bbox rejected":    riskQ + "&bbox=1,2,3,4",
	} {
		if rec := e.do("GET", target, nil); rec.Code != 400 || errCode(t, rec) != "invalid_query" {
			t.Fatalf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	if rec := e.do("POST", riskQ, nil); rec.Code != 405 {
		t.Fatalf("POST: %d", rec.Code)
	}
}

func TestRiskStoreFailuresAndPrivacy(t *testing.T) {
	st := riskStore()
	st.err = quake.ErrUnavailable
	e := newEnv(st, nil)
	if rec := e.do("GET", riskQ, nil); rec.Code != 503 || errCode(t, rec) != "db_unavailable" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if strings.Contains(e.logs.String(), "-6.18") || strings.Contains(e.logs.String(), "106.82") {
		t.Fatal("coordinates logged")
	}
	if rec := newEnv(&fakeStore{}, nil).do("GET", riskQ, nil); rec.Code != 200 ||
		!strings.Contains(rec.Body.String(), `"level":{"id":0,"key":"aman"`) {
		t.Fatalf("empty result must be a calm verdict: %d %s", rec.Code, rec.Body)
	}
}

func TestRiskInvalidCatalogueRow(t *testing.T) {
	bad := mkQuake("demo-bad", fixedNow, 6)
	bad.DepthKM = -5
	e := newEnv(&fakeStore{nearby: []quake.DistanceEvent{{Earthquake: bad}}}, nil)
	if rec := e.do("GET", riskQ, nil); rec.Code == 200 {
		t.Fatalf("accepted invalid row: %s", rec.Body)
	}
}

func TestCapabilitiesAdvertiseRisk(t *testing.T) {
	e := newEnv(&fakeStore{}, nil)
	c := decode(t, e.do("GET", "/api/v1/capabilities", nil))["data"].(map[string]any)
	if c["risk_assessment"] != true || c["location_notifications"] != false {
		t.Fatalf("capabilities: %v", c)
	}
}
