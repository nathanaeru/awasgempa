package httpapi

import (
	"net/http"
	"net/url"
	"sort"

	"awasgempa/backend/internal/quake"
)

func keySet(keys ...string) map[string]struct{} {
	m := make(map[string]struct{}, len(keys))
	for _, k := range keys {
		m[k] = struct{}{}
	}
	return m
}

var (
	filterKeys  = []string{"from", "to", "min_magnitude", "max_magnitude"}
	listKeys    = keySet(append([]string{"bbox", "region_id", "limit", "cursor"}, filterKeys...)...)
	nearbyKeys  = keySet(append([]string{"lat", "lon", "radius_km", "limit"}, filterKeys...)...)
	summaryKeys = keySet(append([]string{"bbox", "region_id"}, filterKeys...)...)
	trendsKeys  = keySet(append([]string{"bbox", "region_id", "bucket"}, filterKeys...)...)
	noQueryKeys = map[string]struct{}{}
)

// strictQuery parses RawQuery with url.ParseQuery (malformed encodings are
// errors), allows only the named keys, each at most once.
func strictQuery(r *http.Request, allowed map[string]struct{}) (url.Values, *apiError) {
	raw := r.URL.RawQuery
	if len(raw) > maxRawQueryLen {
		e := errBadQuery("query", "query string too long")
		return nil, &e
	}
	q, err := url.ParseQuery(raw)
	if err != nil {
		e := errBadQuery("query", "malformed query string")
		return nil, &e
	}
	for _, k := range sortedKeys(q) {
		if _, ok := allowed[k]; !ok {
			e := errBadQuery(cleanField(k), "unsupported parameter")
			return nil, &e
		}
		if len(q[k]) != 1 {
			e := errBadQuery(cleanField(k), "parameter must appear once")
			return nil, &e
		}
	}
	return q, nil
}

func noQuery(r *http.Request) *apiError {
	_, e := strictQuery(r, noQueryKeys)
	return e
}

// resolveRegion materializes geometry and version only from the trusted
// registry, discarding anything the parser may have carried.
func (a *API) resolveRegion(f *quake.Filter) *apiError {
	id := f.RegionID
	f.Geometry = nil
	f.RegionVersion = ""
	if id == "" {
		return nil
	}
	if !a.regionsAvailable() {
		e := apiError{status: http.StatusServiceUnavailable, code: "region_data_unavailable", message: "region data is not available"}
		return &e
	}
	entry, ok := a.reg.Lookup(id)
	if !ok {
		e := apiError{status: http.StatusBadRequest, code: "unknown_region", message: "unknown region", fields: map[string]string{"region_id": "unknown region"}}
		return &e
	}
	g := entry.Geometry
	f.Geometry = &g
	f.RegionVersion = a.reg.Version
	return nil
}

func (a *API) noStore(c *call) bool {
	if a.store == nil {
		a.fail(c, apiError{status: http.StatusServiceUnavailable, code: "db_unavailable", message: "database unavailable"})
		return true
	}
	return false
}

type pointDTO struct {
	Type        string     `json:"type"`
	Coordinates [2]float64 `json:"coordinates"`
}

type quakeDTO struct {
	EventID    string   `json:"event_id"`
	Datetime   string   `json:"datetime"`
	Magnitude  float64  `json:"magnitude"`
	DepthKM    float64  `json:"depth_km"`
	Region     string   `json:"region"`
	SourceNote *string  `json:"source_note"`
	Location   pointDTO `json:"location"`
}

type nearbyDTO struct {
	quakeDTO
	DistanceM int64 `json:"distance_m"`
}

func validQuake(e quake.Earthquake) bool {
	lon, lat := e.Location.Coordinates[0], e.Location.Coordinates[1]
	return quake.ValidEventID(e.EventID) &&
		finite(e.Magnitude) && e.Magnitude >= -3 && e.Magnitude <= 10 &&
		finite(e.DepthKM) && e.DepthKM >= 0 &&
		finite(lon) && finite(lat) && lon >= -180 && lon <= 180 && lat >= -90 && lat <= 90 &&
		!e.Datetime.IsZero()
}

func toDTO(e quake.Earthquake) (quakeDTO, bool) {
	if !validQuake(e) {
		return quakeDTO{}, false
	}
	var note *string
	if e.SourceNote != nil {
		if s := cleanNote(*e.SourceNote); s != "" {
			note = &s
		}
	}
	return quakeDTO{
		EventID:    e.EventID,
		Datetime:   quake.MillisUTC(e.Datetime),
		Magnitude:  e.Magnitude,
		DepthKM:    e.DepthKM,
		Region:     e.Region,
		SourceNote: note,
		Location:   pointDTO{Type: "Point", Coordinates: e.Location.Coordinates},
	}, true
}

// cleanNote returns the trimmed note, or "" when blank; text is otherwise
// preserved unclassified.
func cleanNote(s string) string {
	start, end := 0, len(s)
	for start < end && isSpace(s[start]) {
		start++
	}
	for end > start && isSpace(s[end-1]) {
		end--
	}
	return s[start:end]
}

func isSpace(b byte) bool { return b == ' ' || b == '\t' || b == '\n' || b == '\r' }

func (a *API) badRows(c *call) {
	n := a.invalidRows.Add(1)
	a.log.Error("invalid_catalogue_data", "route", c.route, "request_id", c.id, "count", n)
	a.fail(c, errInvalidCatalogue())
}

func (a *API) list(c *call) {
	q, qe := strictQuery(c.r, listKeys)
	if qe != nil {
		a.fail(c, *qe)
		return
	}
	f, key, limit, err := quake.ParseList(q, a.now())
	if err != nil {
		a.fail(c, queryError(err))
		return
	}
	if e := a.resolveRegion(&f); e != nil {
		a.fail(c, *e)
		return
	}
	if key != nil {
		if err := quake.ValidateCursor(f, key); err != nil {
			a.fail(c, cursorError(err))
			return
		}
	}
	if a.noStore(c) {
		return
	}
	items, err := a.store.List(c.ctx, f, key, limit+1)
	if err != nil {
		a.fail(c, storeError(err, c.ctx))
		return
	}
	more := len(items) > limit
	if more {
		items = items[:limit]
	}
	out := make([]quakeDTO, 0, len(items))
	for _, it := range items {
		d, ok := toDTO(it)
		if !ok {
			a.badRows(c)
			return
		}
		out = append(out, d)
	}
	var next *string
	if more && len(items) > 0 {
		last := items[len(items)-1]
		cur, err := quake.EncodeCursor(f, quake.PageKey{Datetime: last.Datetime, EventID: last.EventID})
		if err != nil {
			a.fail(c, errInternal())
			return
		}
		next = &cur
	}
	a.ok(c, out, map[string]any{
		"from":        quake.MillisUTC(f.From),
		"to":          quake.MillisUTC(f.To),
		"limit":       limit,
		"next_cursor": next,
	})
}

func (a *API) detailH(c *call) {
	if e := noQuery(c.r); e != nil {
		a.fail(c, *e)
		return
	}
	id, err := url.PathUnescape(c.param)
	if err != nil || id == "nearby" || !quake.ValidEventID(id) {
		a.fail(c, errBadQuery("event_id", "invalid event id"))
		return
	}
	if a.noStore(c) {
		return
	}
	e, err := a.store.ByID(c.ctx, id)
	if err != nil {
		a.fail(c, storeError(err, c.ctx))
		return
	}
	d, ok := toDTO(e)
	if !ok {
		a.badRows(c)
		return
	}
	a.ok(c, d, emptyMeta{})
}

func (a *API) nearby(c *call) {
	q, qe := strictQuery(c.r, nearbyKeys)
	if qe != nil {
		a.fail(c, *qe)
		return
	}
	f, pt, meters, limit, err := quake.ParseNearby(q, a.now())
	if err != nil {
		a.fail(c, queryError(err))
		return
	}
	// Nearby never takes a region or bbox; drop anything the parser carried.
	f.Geometry, f.RegionID, f.RegionVersion, f.BBox = nil, "", "", nil
	if a.noStore(c) {
		return
	}
	items, err := a.store.Nearby(c.ctx, f, pt, meters, limit+1)
	if err != nil {
		a.fail(c, storeError(err, c.ctx))
		return
	}
	truncated := len(items) > limit
	if truncated {
		items = items[:limit]
	}
	out := make([]nearbyDTO, 0, len(items))
	for _, it := range items {
		d, ok := toDTO(it.Earthquake)
		if !ok || it.DistanceM < 0 {
			a.badRows(c)
			return
		}
		out = append(out, nearbyDTO{quakeDTO: d, DistanceM: it.DistanceM})
	}
	a.ok(c, out, map[string]any{
		"from":      quake.MillisUTC(f.From),
		"to":        quake.MillisUTC(f.To),
		"limit":     limit,
		"truncated": truncated,
	})
}

type regionDTO struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	Kind     string  `json:"kind"`
	ParentID *string `json:"parent_id"`
}

func kindRank(k string) int {
	switch k {
	case "province":
		return 0
	case "island":
		return 1
	case "city":
		return 2
	}
	return 3
}

func (a *API) regionList(c *call) {
	if e := noQuery(c.r); e != nil {
		a.fail(c, *e)
		return
	}
	out := []regionDTO{}
	if !a.regionsAvailable() {
		a.ok(c, out, map[string]any{"available": false, "version": nil})
		return
	}
	for _, e := range a.reg.Entries {
		out = append(out, regionDTO{ID: e.ID, Name: e.Name, Kind: e.Kind, ParentID: e.ParentID})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if ri, rj := kindRank(out[i].Kind), kindRank(out[j].Kind); ri != rj {
			return ri < rj
		}
		return out[i].ID < out[j].ID
	})
	a.ok(c, out, map[string]any{"available": true, "version": a.reg.Version})
}
