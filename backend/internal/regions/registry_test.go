package regions

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"awasgempa/backend/internal/quake"
)

const square = `{"type":"Polygon","coordinates":[[[106,-7],[107,-7],[107,-6],[106,-6],[106,-7]]]}`

func region(id, kind, parent, geom string) string {
	p := "null"
	if parent != "" {
		p = `"` + parent + `"`
	}
	return fmt.Sprintf(`{"id":%q,"name":"Name %s","kind":%q,"parent_id":%s,"geometry":%s}`, id, id, kind, p, geom)
}

func doc(version string, regs ...string) string {
	return fmt.Sprintf(`{"version":%q,"regions":[%s]}`, version, strings.Join(regs, ","))
}

func TestDecodeValidSortedAndLookup(t *testing.T) {
	multi := `{"type":"MultiPolygon","coordinates":[[[[106,-7],[107,-7],[107,-6],[106,-6],[106,-7]]],[[[110,-8],[111,-8],[111,-7],[110,-7],[110,-8]]]]}`
	holed := `{"type":"Polygon","coordinates":[[[106,-7],[108,-7],[108,-5],[106,-5],[106,-7]],[[106.5,-6.5],[107,-6.5],[107,-6],[106.5,-6.5]]]}`
	reg, err := Decode([]byte(doc("fixture-v1",
		region("z-city", "city", "demo-province", holed),
		region("demo-province", "province", "", square),
		region("a-island", "island", "demo-province", multi),
		region("b-city", "city", "", square),
	)))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range reg.Entries {
		got = append(got, e.Kind+"/"+e.ID)
	}
	want := "city/b-city city/z-city island/a-island province/demo-province"
	if strings.Join(got, " ") != want {
		t.Fatalf("order %v", got)
	}
	e, ok := reg.Lookup("a-island")
	if !ok || e.Geometry.Type != "MultiPolygon" {
		t.Fatalf("lookup: %v %+v", ok, e)
	}
	if _, ok := e.Geometry.Coordinates.([][][][]float64); !ok {
		t.Fatalf("multipolygon type %T", e.Geometry.Coordinates)
	}
	h, _ := reg.Lookup("z-city")
	if _, ok := h.Geometry.Coordinates.([][][]float64); !ok || len(h.Geometry.Coordinates.([][][]float64)) != 2 {
		t.Fatal("holed polygon not preserved")
	}
	if e, _ := reg.Lookup("demo-province"); e.ParentID != nil {
		t.Fatal("parent should be nil")
	}
	if _, ok := reg.Lookup("missing"); ok {
		t.Fatal("unexpected hit")
	}
	var nilReg *Registry
	if _, ok := nilReg.Lookup("x"); ok {
		t.Fatal("nil registry lookup")
	}
}

func TestEntryJSONOmitsGeometry(t *testing.T) {
	reg, err := Decode([]byte(doc("v1", region("a", "province", "", square))))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(reg.Entries[0])
	if strings.Contains(string(b), "geometry") || !strings.Contains(string(b), `"parent_id":null`) {
		t.Fatalf("json %s", b)
	}
}

func TestDecodeRejects(t *testing.T) {
	ok := region("a", "province", "", square)
	open := `{"type":"Polygon","coordinates":[[[106,-7],[107,-7],[107,-6],[106,-6]]]}`
	short := `{"type":"Polygon","coordinates":[[[106,-7],[107,-7],[106,-7]]]}`
	badLat := `{"type":"Polygon","coordinates":[[[106,-97],[107,-97],[107,-96],[106,-96],[106,-97]]]}`
	badLon := `{"type":"Polygon","coordinates":[[[206,-7],[207,-7],[207,-6],[206,-6],[206,-7]]]}`
	threeD := `{"type":"Polygon","coordinates":[[[106,-7,0],[107,-7,0],[107,-6,0],[106,-6,0],[106,-7,0]]]}`
	point := `{"type":"Point","coordinates":[1,2]}`
	wide := `{"type":"Polygon","coordinates":[[[-90,0],[90,0],[90,10],[-90,10],[-90,0]]]}`
	emptyMulti := `{"type":"MultiPolygon","coordinates":[]}`
	nullCoords := `{"type":"Polygon","coordinates":null}`
	degenerate := `{"type":"Polygon","coordinates":[[[1,1],[2,2],[2,2],[1,1]]]}`

	cases := map[string]string{
		"empty":            ``,
		"trailing":         doc("v", ok) + `{}`,
		"unknown top":      `{"version":"v","regions":[` + ok + `],"x":1}`,
		"unknown entry":    `{"version":"v","regions":[{"id":"a","name":"A","kind":"city","parent_id":null,"geometry":` + square + `,"extra":1}]}`,
		"no version":       doc("", ok),
		"bad version":      doc("bad version", ok),
		"no regions":       doc("v"),
		"upper id":         doc("v", region("Abc", "city", "", square)),
		"leading dash id":  doc("v", region("-abc", "city", "", square)),
		"long id":          doc("v", region(strings.Repeat("a", 65), "city", "", square)),
		"dup id":           doc("v", ok, ok),
		"bad kind":         doc("v", region("a", "district", "", square)),
		"unknown parent":   doc("v", region("a", "city", "nope", square)),
		"self parent":      doc("v", region("a", "city", "a", square)),
		"cycle":            doc("v", region("a", "city", "b", square), region("b", "city", "c", square), region("c", "city", "b", square)),
		"empty name":       `{"version":"v","regions":[{"id":"a","name":"","kind":"city","parent_id":null,"geometry":` + square + `}]}`,
		"control name":     `{"version":"v","regions":[{"id":"a","name":"x\u0007","kind":"city","parent_id":null,"geometry":` + square + `}]}`,
		"missing geometry": `{"version":"v","regions":[{"id":"a","name":"A","kind":"city","parent_id":null}]}`,
		"open ring":        doc("v", region("a", "city", "", open)),
		"short ring":       doc("v", region("a", "city", "", short)),
		"lat range":        doc("v", region("a", "city", "", badLat)),
		"lon range":        doc("v", region("a", "city", "", badLon)),
		"3d point":         doc("v", region("a", "city", "", threeD)),
		"point type":       doc("v", region("a", "city", "", point)),
		"too wide":         doc("v", region("a", "city", "", wide)),
		"empty multi":      doc("v", region("a", "city", "", emptyMulti)),
		"null coords":      doc("v", region("a", "city", "", nullCoords)),
		"degenerate":       doc("v", region("a", "city", "", degenerate)),
	}
	for name, in := range cases {
		if _, err := Decode([]byte(in)); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestDecodeLimits(t *testing.T) {
	var regs []string
	for i := 0; i <= MaxEntries; i++ {
		regs = append(regs, region(fmt.Sprintf("r%d", i), "city", "", square))
	}
	if _, err := Decode([]byte(doc("v", regs...))); err == nil {
		t.Error("too many entries accepted")
	}
	if _, err := Decode([]byte(doc("v", regs[:MaxEntries]...))); err != nil {
		t.Errorf("max entries rejected: %v", err)
	}

	// A shape over 256 KiB serialized.
	var pts []string
	for i := 0; i < 12000; i++ {
		pts = append(pts, fmt.Sprintf("[106.%06d,-6.%06d]", i, i))
	}
	pts = append(pts, "[106.000000,-6.000000]")
	big := `{"type":"Polygon","coordinates":[[` + strings.Join(pts, ",") + `]]}`
	if _, err := Decode([]byte(doc("v", region("a", "city", "", big)))); err == nil {
		t.Error("oversized geometry accepted")
	}
}

func TestLoad(t *testing.T) {
	if r, err := Load(""); r != nil || err != nil {
		t.Fatalf("empty path: %v %v", r, err)
	}
	if _, err := Load(filepath.Join(t.TempDir(), "missing.json")); err == nil {
		t.Error("missing file accepted")
	}
	dir := t.TempDir()
	if _, err := Load(dir); err == nil {
		t.Error("directory accepted")
	}
	good := filepath.Join(dir, "r.json")
	if err := os.WriteFile(good, []byte(doc("fixture-v1", region("demo-province", "province", "", square))), 0o600); err != nil {
		t.Fatal(err)
	}
	reg, err := Load(good)
	if err != nil || reg == nil || reg.Version != "fixture-v1" || len(reg.Entries) != 1 {
		t.Fatalf("load: %v %+v", err, reg)
	}
	big := filepath.Join(dir, "big.json")
	if err := os.WriteFile(big, make([]byte, MaxFileBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(big); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Errorf("oversize file: %v", err)
	}
	bad := filepath.Join(dir, "bad.json")
	_ = os.WriteFile(bad, []byte("{"), 0o600)
	if _, err := Load(bad); err == nil {
		t.Error("invalid file accepted")
	}
}

func TestValidRegionIDSharedWithQuake(t *testing.T) {
	if !quake.ValidRegionID("demo-province") || quake.ValidRegionID("Demo") {
		t.Fatal("region id rule")
	}
}
