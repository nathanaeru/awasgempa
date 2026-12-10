package httpapi

import (
	"net/http"
	"strconv"
	"time"

	"awasgempa/backend/internal/evacuation"
	"awasgempa/backend/internal/quake"
)

var riskKeys = keySet(append([]string{"lat", "lon", "radius_km", "limit", "coastal"}, filterKeys...)...)

// riskItem pairs a catalogue event with the engine's verdict for the site.
type riskItem struct {
	Event      nearbyDTO             `json:"event"`
	Assessment evacuation.Assessment `json:"assessment"`
}

type riskSite struct {
	Lat     float64 `json:"lat"`
	Lon     float64 `json:"lon"`
	Coastal *bool   `json:"coastal"`
}

// riskData is the response body: the overall verdict plus per-event detail.
type riskData struct {
	evacuation.Summary
	Site        riskSite   `json:"site"`
	Assessments []riskItem `json:"assessments"`
}

func fmtNum(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

// risk serves GET /api/v1/risk: nearby earthquakes run through the
// evacuation rule engine for the given location.
//
// Defaults come from the rule set policy: radius, look-back window and
// minimum magnitude (the lower bound of the ground-motion model's validity,
// so strong distant events are not crowded out by small nearby ones).
func (a *API) risk(c *call) {
	if a.eng == nil {
		a.fail(c, apiError{status: http.StatusServiceUnavailable, code: "risk_unavailable", message: "risk assessment unavailable"})
		return
	}
	q, qe := strictQuery(c.r, riskKeys)
	if qe != nil {
		a.fail(c, *qe)
		return
	}
	var coastal *bool
	if q.Has("coastal") {
		v := q.Get("coastal")
		switch v {
		case "true":
			t := true
			coastal = &t
		case "false":
			f := false
			coastal = &f
		default:
			a.fail(c, errBadQuery("coastal", "must be true or false"))
			return
		}
	}
	q.Del("coastal")

	pol := a.eng.Policy()
	if !q.Has("radius_km") {
		q.Set("radius_km", fmtNum(pol.DefaultRadiusKM))
	}
	if !q.Has("limit") {
		q.Set("limit", strconv.Itoa(quake.MaxNearbyLimit))
	}
	now := a.now()
	windowGiven := q.Has("from") || q.Has("to")
	f, pt, meters, limit, err := quake.ParseNearby(q, now)
	if err != nil {
		a.fail(c, queryError(err))
		return
	}
	if !windowGiven {
		f.From = f.To.Add(-time.Duration(pol.DefaultLookbackHours * float64(time.Hour)))
	}
	if f.MinMagnitude == nil {
		m := pol.DefaultMinMagnitude
		f.MinMagnitude = &m
	}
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

	site := evacuation.Site{Lat: pt.Coordinates[1], Lon: pt.Coordinates[0], Coastal: coastal}
	events := make([]evacuation.Event, 0, len(items))
	dtos := make(map[string]nearbyDTO, len(items))
	for _, it := range items {
		d, ok := toDTO(it.Earthquake)
		if !ok || it.DistanceM < 0 {
			a.badRows(c)
			return
		}
		dtos[d.EventID] = nearbyDTO{quakeDTO: d, DistanceM: it.DistanceM}
		events = append(events, evacuation.Event{
			ID: d.EventID, Magnitude: d.Magnitude, DepthKM: d.DepthKM,
			Lat: d.Location.Coordinates[1], Lon: d.Location.Coordinates[0], Time: it.Datetime,
		})
	}
	summary, assessed, err := a.eng.Evaluate(events, site, now)
	if err != nil {
		a.fail(c, errInternal())
		return
	}
	out := make([]riskItem, 0, len(assessed))
	for _, as := range assessed {
		out = append(out, riskItem{Event: dtos[as.EventID], Assessment: as})
	}
	a.ok(c, riskData{Summary: summary, Site: riskSite{Lat: site.Lat, Lon: site.Lon, Coastal: coastal}, Assessments: out}, map[string]any{
		"from":            quake.MillisUTC(f.From),
		"to":              quake.MillisUTC(f.To),
		"radius_km":       meters / 1000,
		"min_magnitude":   *f.MinMagnitude,
		"limit":           limit,
		"truncated":       truncated,
	})
}
