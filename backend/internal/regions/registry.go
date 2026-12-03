// Package regions loads and validates the trusted, read-only region
// inventory (id, name, kind, parent, WGS84 Polygon/MultiPolygon geometry).
// It never downloads data and accepts no user-supplied geometry.
package regions

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"awasgempa/backend/internal/quake"
)

// Bounds frozen by the contract.
const (
	MaxEntries    = 2000
	MaxFileBytes  = 25 << 20
	MaxShapeBytes = 256 << 10
	maxNameBytes  = 200
)

var versionRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

var validKinds = map[string]bool{"province": true, "island": true, "city": true}

// Entry is one region. Geometry is never serialized.
type Entry struct {
	ID       string         `json:"id"`
	Name     string         `json:"name"`
	Kind     string         `json:"kind"`
	ParentID *string        `json:"parent_id"`
	Geometry quake.Geometry `json:"-"`
}

// Registry is an immutable validated inventory, ordered by kind then ID.
type Registry struct {
	Version string
	Entries []Entry

	index map[string]int
}

// Lookup returns the entry with the given ID.
func (r *Registry) Lookup(id string) (Entry, bool) {
	if r == nil {
		return Entry{}, false
	}
	if r.index != nil {
		if i, ok := r.index[id]; ok && i < len(r.Entries) && r.Entries[i].ID == id {
			return r.Entries[i], true
		}
		return Entry{}, false
	}
	for _, e := range r.Entries {
		if e.ID == id {
			return e, true
		}
	}
	return Entry{}, false
}

type fileDoc struct {
	Version string       `json:"version"`
	Regions []fileRegion `json:"regions"`
}

type fileRegion struct {
	ID       string        `json:"id"`
	Name     string        `json:"name"`
	Kind     string        `json:"kind"`
	ParentID *string       `json:"parent_id"`
	Geometry *fileGeometry `json:"geometry"`
}

type fileGeometry struct {
	Type        string          `json:"type"`
	Coordinates json.RawMessage `json:"coordinates"`
}

// Load reads and validates the registry file. An empty path means "not
// configured" and returns (nil, nil). Any problem with a configured file is an
// error; the caller must not silently disable the feature.
func Load(path string) (*Registry, error) {
	if strings.TrimSpace(path) == "" {
		return nil, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("regions: open: %w", err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("regions: stat: %w", err)
	}
	if !st.Mode().IsRegular() {
		return nil, errors.New("regions: not a regular file")
	}
	if st.Size() > MaxFileBytes {
		return nil, errors.New("regions: file too large")
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxFileBytes+1))
	if err != nil {
		return nil, fmt.Errorf("regions: read: %w", err)
	}
	if len(data) > MaxFileBytes {
		return nil, errors.New("regions: file too large")
	}
	return Decode(data)
}

// Decode validates registry JSON held in memory.
func Decode(data []byte) (*Registry, error) {
	if len(data) > MaxFileBytes {
		return nil, errors.New("regions: file too large")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var doc fileDoc
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("regions: invalid JSON: %w", err)
	}
	if err := dec.Decode(new(json.RawMessage)); err != io.EOF {
		return nil, errors.New("regions: unexpected data after JSON document")
	}
	if !versionRe.MatchString(doc.Version) {
		return nil, errors.New("regions: invalid version")
	}
	if len(doc.Regions) == 0 || len(doc.Regions) > MaxEntries {
		return nil, fmt.Errorf("regions: entry count must be 1..%d", MaxEntries)
	}

	reg := &Registry{Version: doc.Version, Entries: make([]Entry, 0, len(doc.Regions))}
	seen := make(map[string]bool, len(doc.Regions))
	for i, r := range doc.Regions {
		if !quake.ValidRegionID(r.ID) {
			return nil, fmt.Errorf("regions: entry %d: invalid id", i)
		}
		if seen[r.ID] {
			return nil, fmt.Errorf("regions: duplicate id %q", r.ID)
		}
		seen[r.ID] = true
		if err := validName(r.Name); err != nil {
			return nil, fmt.Errorf("regions: %q: %w", r.ID, err)
		}
		if !validKinds[r.Kind] {
			return nil, fmt.Errorf("regions: %q: unknown kind", r.ID)
		}
		if r.ParentID != nil && !quake.ValidRegionID(*r.ParentID) {
			return nil, fmt.Errorf("regions: %q: invalid parent_id", r.ID)
		}
		geo, err := parseGeometry(r.Geometry)
		if err != nil {
			return nil, fmt.Errorf("regions: %q: %w", r.ID, err)
		}
		e := Entry{ID: r.ID, Name: r.Name, Kind: r.Kind, Geometry: geo}
		if r.ParentID != nil {
			p := *r.ParentID
			e.ParentID = &p
		}
		reg.Entries = append(reg.Entries, e)
	}

	parents := make(map[string]*string, len(reg.Entries))
	for i := range reg.Entries {
		e := &reg.Entries[i]
		parents[e.ID] = e.ParentID
	}
	for _, e := range reg.Entries {
		if e.ParentID == nil {
			continue
		}
		if _, ok := parents[*e.ParentID]; !ok {
			return nil, fmt.Errorf("regions: %q: unknown parent", e.ID)
		}
	}
	for _, e := range reg.Entries {
		cur := e.ID
		for steps := 0; ; steps++ {
			p := parents[cur]
			if p == nil {
				break
			}
			if steps > len(reg.Entries) || *p == e.ID {
				return nil, fmt.Errorf("regions: %q: parent cycle", e.ID)
			}
			cur = *p
		}
	}

	sort.SliceStable(reg.Entries, func(a, b int) bool {
		x, y := reg.Entries[a], reg.Entries[b]
		if x.Kind != y.Kind {
			return x.Kind < y.Kind
		}
		return x.ID < y.ID
	})
	reg.index = make(map[string]int, len(reg.Entries))
	for i, e := range reg.Entries {
		reg.index[e.ID] = i
	}
	return reg, nil
}

func validName(s string) error {
	if s == "" || len(s) > maxNameBytes || !utf8.ValidString(s) || strings.TrimSpace(s) != s {
		return errors.New("invalid name")
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return errors.New("invalid name")
		}
	}
	return nil
}

func parseGeometry(g *fileGeometry) (quake.Geometry, error) {
	if g == nil {
		return quake.Geometry{}, errors.New("missing geometry")
	}
	var geo quake.Geometry
	switch g.Type {
	case "Polygon":
		var c [][][]float64
		if err := json.Unmarshal(g.Coordinates, &c); err != nil {
			return geo, errors.New("invalid Polygon coordinates")
		}
		if err := validPolygon(c); err != nil {
			return geo, err
		}
		geo = quake.Geometry{Type: "Polygon", Coordinates: c}
	case "MultiPolygon":
		var c [][][][]float64
		if err := json.Unmarshal(g.Coordinates, &c); err != nil {
			return geo, errors.New("invalid MultiPolygon coordinates")
		}
		if len(c) == 0 {
			return geo, errors.New("empty MultiPolygon")
		}
		for _, p := range c {
			if err := validPolygon(p); err != nil {
				return geo, err
			}
		}
		geo = quake.Geometry{Type: "MultiPolygon", Coordinates: c}
	default:
		return geo, errors.New("unsupported geometry type")
	}
	b, err := json.Marshal(geo)
	if err != nil || len(b) > MaxShapeBytes {
		return quake.Geometry{}, errors.New("geometry too large")
	}
	return geo, nil
}

// validPolygon checks ring count, closure, point shape, coordinate ranges and
// rejects outer rings whose longitude extent reaches 180 degrees (a
// conservative guard against hemisphere-sized or antimeridian-wrapping
// shapes). It does not check self-intersection, winding or hole containment.
func validPolygon(rings [][][]float64) error {
	if len(rings) == 0 {
		return errors.New("polygon has no rings")
	}
	for ri, ring := range rings {
		if len(ring) < 4 {
			return errors.New("ring needs at least 4 points")
		}
		distinct := map[[2]float64]bool{}
		minLon, maxLon := math.Inf(1), math.Inf(-1)
		for _, p := range ring {
			if len(p) != 2 {
				return errors.New("point must be [lon,lat]")
			}
			lon, lat := p[0], p[1]
			if math.IsNaN(lon) || math.IsNaN(lat) || lon < -180 || lon > 180 || lat < -90 || lat > 90 {
				return errors.New("coordinate out of range")
			}
			distinct[[2]float64{lon, lat}] = true
			minLon, maxLon = math.Min(minLon, lon), math.Max(maxLon, lon)
		}
		first, last := ring[0], ring[len(ring)-1]
		if first[0] != last[0] || first[1] != last[1] {
			return errors.New("ring is not closed")
		}
		if len(distinct) < 3 {
			return errors.New("ring is degenerate")
		}
		if ri == 0 && maxLon-minLon >= 180 {
			return errors.New("polygon longitude extent too large")
		}
	}
	return nil
}
