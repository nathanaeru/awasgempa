package quake

import (
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Limits and defaults frozen by the API contract.
const (
	MagnitudeFloor = -3.0
	MagnitudeCeil  = 10.0

	DefaultListLimit   = 100
	MaxListLimit       = 200
	DefaultNearbyLimit = 25
	MaxNearbyLimit     = 100

	MaxRadiusKM = 500.0

	DefaultWindow  = 30 * 24 * time.Hour
	MaxListSpan    = 366 * 24 * time.Hour
	MaxSummarySpan = 7320 * 24 * time.Hour
	MaxDaySpan     = 366 * 24 * time.Hour
	MaxMonthSpan   = 7320 * 24 * time.Hour

	maxParams   = 16
	maxValueLen = 256
)

var (
	minTime = time.Date(1900, 1, 1, 0, 0, 0, 0, time.UTC)
	maxTime = time.Date(2200, 1, 1, 0, 0, 0, 0, time.UTC)

	tsRe     = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]{1,3})?(Z|[+-]([01][0-9]|2[0-3]):[0-5][0-9])$`)
	msRe     = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}\.[0-9]{3}Z$`)
	numRe    = regexp.MustCompile(`^-?[0-9]{1,4}(\.[0-9]{1,15})?$`)
	intRe    = regexp.MustCompile(`^[0-9]{1,4}$`)
	regionRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
)

// QueryError is a client-correctable request error. Code is "invalid_query"
// or "invalid_cursor"; Field names the offending parameter (may be empty).
// Message never echoes raw input.
type QueryError struct {
	Code    string
	Field   string
	Message string
}

func (e *QueryError) Error() string {
	if e.Field != "" {
		return e.Code + ": " + e.Field + ": " + e.Message
	}
	return e.Code + ": " + e.Message
}

func qerr(field, msg string) *QueryError {
	return &QueryError{Code: "invalid_query", Field: field, Message: msg}
}

func cerr(msg string) *QueryError {
	return &QueryError{Code: "invalid_cursor", Field: "cursor", Message: msg}
}

// ValidEventID reports whether s is an acceptable opaque event ID: 1-256
// bytes of valid UTF-8, no slash, no control characters, no leading/trailing
// whitespace.
func ValidEventID(s string) bool {
	if s == "" || len(s) > 256 || !utf8.ValidString(s) {
		return false
	}
	if strings.TrimSpace(s) != s {
		return false
	}
	for _, r := range s {
		if r == '/' || unicode.IsControl(r) || r == utf8.RuneError {
			return false
		}
	}
	return true
}

// ValidRegionID reports whether s matches [a-z0-9][a-z0-9_-]{0,63}.
func ValidRegionID(s string) bool { return regionRe.MatchString(s) }

func safeField(k string) string {
	if len(k) == 0 || len(k) > 64 {
		return ""
	}
	for i := 0; i < len(k); i++ {
		if k[i] < 0x21 || k[i] > 0x7e {
			return ""
		}
	}
	return k
}

func checkKeys(q url.Values, allowed ...string) error {
	if len(q) > maxParams {
		return qerr("", "too many parameters")
	}
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if !slices.Contains(allowed, k) {
			return qerr(safeField(k), "unknown parameter")
		}
	}
	return nil
}

// single returns the one value of key; ok=false when absent.
func single(q url.Values, key string, max int) (string, bool, error) {
	vs, present := q[key]
	if !present {
		return "", false, nil
	}
	if len(vs) != 1 {
		return "", false, qerr(key, "parameter must be given exactly once")
	}
	v := vs[0]
	if v == "" {
		return "", false, qerr(key, "must not be empty")
	}
	if len(v) > max {
		return "", false, qerr(key, "value too long")
	}
	if !utf8.ValidString(v) {
		return "", false, qerr(key, "must be valid UTF-8")
	}
	for _, r := range v {
		if unicode.IsControl(r) {
			return "", false, qerr(key, "contains control characters")
		}
	}
	return v, true, nil
}

func required(q url.Values, key string) (string, error) {
	v, ok, err := single(q, key, maxValueLen)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", qerr(key, "required")
	}
	return v, nil
}

func parseTime(field, s string) (time.Time, error) {
	if !tsRe.MatchString(s) {
		return time.Time{}, qerr(field, "must be RFC3339 with explicit offset and at most millisecond precision (URL-encode '+' as %2B)")
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, qerr(field, "invalid timestamp")
	}
	t = t.UTC()
	if t.Before(minTime) || !t.Before(maxTime) {
		return time.Time{}, qerr(field, "timestamp out of supported range")
	}
	return t, nil
}

func parseMillis(s string) (time.Time, bool) {
	if !msRe.MatchString(s) {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, false
	}
	t = t.UTC()
	if t.Before(minTime) || !t.Before(maxTime) || MillisUTC(t) != s {
		return time.Time{}, false
	}
	return t, true
}

func parseDecimal(field, s string) (float64, error) {
	if !numRe.MatchString(s) {
		return 0, qerr(field, "must be a plain decimal number")
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || !finite(v) {
		return 0, qerr(field, "must be a finite number")
	}
	if v == 0 {
		v = 0 // normalize negative zero
	}
	return v, nil
}

func optFloat(q url.Values, key string, lo, hi float64) (*float64, error) {
	s, ok, err := single(q, key, maxValueLen)
	if err != nil || !ok {
		return nil, err
	}
	v, err := parseDecimal(key, s)
	if err != nil {
		return nil, err
	}
	if v < lo || v > hi {
		return nil, qerr(key, "out of range")
	}
	return &v, nil
}

func reqFloat(q url.Values, key string, lo, hi float64) (float64, error) {
	p, err := optFloat(q, key, lo, hi)
	if err != nil {
		return 0, err
	}
	if p == nil {
		return 0, qerr(key, "required")
	}
	return *p, nil
}

func parseLimit(q url.Values, def, max int) (int, error) {
	s, ok, err := single(q, "limit", maxValueLen)
	if err != nil {
		return 0, err
	}
	if !ok {
		return def, nil
	}
	if !intRe.MatchString(s) {
		return 0, qerr("limit", "must be an integer")
	}
	n, _ := strconv.Atoi(s)
	if n < 1 || n > max {
		return 0, qerr("limit", "out of range")
	}
	return n, nil
}

type window struct {
	from, to time.Time
	given    bool
}

func parseWindowPair(q url.Values) (window, error) {
	fs, hasF, err := single(q, "from", maxValueLen)
	if err != nil {
		return window{}, err
	}
	ts, hasT, err := single(q, "to", maxValueLen)
	if err != nil {
		return window{}, err
	}
	if hasF != hasT {
		missing := "to"
		if !hasF {
			missing = "from"
		}
		return window{}, qerr(missing, "from and to must be provided together")
	}
	if !hasF {
		return window{}, nil
	}
	from, err := parseTime("from", fs)
	if err != nil {
		return window{}, err
	}
	to, err := parseTime("to", ts)
	if err != nil {
		return window{}, err
	}
	return window{from, to, true}, nil
}

func checkSpan(from, to time.Time, max time.Duration) error {
	if !from.Before(to) {
		return qerr("from", "from must be before to")
	}
	if to.Sub(from) > max {
		return qerr("to", "time window too large")
	}
	return nil
}

func parseMagnitudes(q url.Values, f *Filter) error {
	var err error
	if f.MinMagnitude, err = optFloat(q, "min_magnitude", MagnitudeFloor, MagnitudeCeil); err != nil {
		return err
	}
	if f.MaxMagnitude, err = optFloat(q, "max_magnitude", MagnitudeFloor, MagnitudeCeil); err != nil {
		return err
	}
	if f.MinMagnitude != nil && f.MaxMagnitude != nil && *f.MinMagnitude > *f.MaxMagnitude {
		return qerr("min_magnitude", "must not exceed max_magnitude")
	}
	return nil
}

func parseBBox(q url.Values, f *Filter) error {
	s, ok, err := single(q, "bbox", maxValueLen)
	if err != nil || !ok {
		return err
	}
	parts := strings.Split(s, ",")
	if len(parts) != 4 {
		return qerr("bbox", "must be west,south,east,north")
	}
	var b [4]float64
	for i, p := range parts {
		v, err := parseDecimal("bbox", p)
		if err != nil {
			return err
		}
		b[i] = v
	}
	if b[0] < -180 || b[2] > 180 || b[0] >= b[2] || b[1] < -90 || b[3] > 90 || b[1] >= b[3] {
		return qerr("bbox", "must satisfy -180<=west<east<=180 and -90<=south<north<=90")
	}
	f.BBox = &b
	return nil
}

func parseRegion(q url.Values, f *Filter) error {
	s, ok, err := single(q, "region_id", maxValueLen)
	if err != nil || !ok {
		return err
	}
	if !ValidRegionID(s) {
		return qerr("region_id", "invalid region id")
	}
	f.RegionID = s
	return nil
}

// ParseList parses GET /earthquakes. The returned PageKey is non-nil only
// when a cursor was supplied; it carries the cursor's filter digest, which the
// handler must compare with ValidateCursor after attaching the region
// version. When from/to are omitted and a cursor is present, the cursor's
// window is restored.
func ParseList(q url.Values, now time.Time) (Filter, *PageKey, int, error) {
	if err := checkKeys(q, "from", "to", "min_magnitude", "max_magnitude", "bbox", "region_id", "limit", "cursor"); err != nil {
		return Filter{}, nil, 0, err
	}
	w, err := parseWindowPair(q)
	if err != nil {
		return Filter{}, nil, 0, err
	}
	var key *PageKey
	if cs, ok, err := single(q, "cursor", MaxCursorLen); err != nil {
		return Filter{}, nil, 0, err
	} else if ok {
		tok, err := decodeCursor(cs)
		if err != nil {
			return Filter{}, nil, 0, err
		}
		if w.given {
			if !w.from.Equal(tok.from) || !w.to.Equal(tok.to) {
				return Filter{}, nil, 0, cerr("cursor does not match the requested window")
			}
		} else {
			w = window{tok.from, tok.to, true}
		}
		k := tok.key
		key = &k
	}
	if !w.given {
		w.to = now.UTC().Truncate(time.Millisecond)
		w.from = w.to.Add(-DefaultWindow)
	}
	if err := checkSpan(w.from, w.to, MaxListSpan); err != nil {
		return Filter{}, nil, 0, err
	}
	f := Filter{From: w.from, To: w.to}
	if err := parseMagnitudes(q, &f); err != nil {
		return Filter{}, nil, 0, err
	}
	if err := parseBBox(q, &f); err != nil {
		return Filter{}, nil, 0, err
	}
	if err := parseRegion(q, &f); err != nil {
		return Filter{}, nil, 0, err
	}
	limit, err := parseLimit(q, DefaultListLimit, MaxListLimit)
	if err != nil {
		return Filter{}, nil, 0, err
	}
	return f, key, limit, nil
}

// ParseNearby parses GET /earthquakes/nearby. The radius is returned in meters.
func ParseNearby(q url.Values, now time.Time) (Filter, Point, float64, int, error) {
	fail := func(err error) (Filter, Point, float64, int, error) {
		return Filter{}, Point{}, 0, 0, err
	}
	if err := checkKeys(q, "from", "to", "min_magnitude", "max_magnitude", "lat", "lon", "radius_km", "limit"); err != nil {
		return fail(err)
	}
	w, err := parseWindowPair(q)
	if err != nil {
		return fail(err)
	}
	if !w.given {
		w.to = now.UTC().Truncate(time.Millisecond)
		w.from = w.to.Add(-DefaultWindow)
	}
	if err := checkSpan(w.from, w.to, MaxListSpan); err != nil {
		return fail(err)
	}
	f := Filter{From: w.from, To: w.to}
	if err := parseMagnitudes(q, &f); err != nil {
		return fail(err)
	}
	lat, err := reqFloat(q, "lat", -90, 90)
	if err != nil {
		return fail(err)
	}
	lon, err := reqFloat(q, "lon", -180, 180)
	if err != nil {
		return fail(err)
	}
	km, err := reqFloat(q, "radius_km", 0, MaxRadiusKM)
	if err != nil {
		return fail(err)
	}
	if km <= 0 {
		return fail(qerr("radius_km", "must be greater than 0"))
	}
	limit, err := parseLimit(q, DefaultNearbyLimit, MaxNearbyLimit)
	if err != nil {
		return fail(err)
	}
	return f, Point{Type: "Point", Coordinates: [2]float64{lon, lat}}, km * 1000, limit, nil
}

// ParseAnalytics parses summary (trend=false) and trends (trend=true). from
// and to are required. For trends the bucket ("day"|"month") is returned;
// otherwise it is "".
func ParseAnalytics(q url.Values, trend bool) (Filter, string, error) {
	allowed := []string{"from", "to", "min_magnitude", "max_magnitude", "bbox", "region_id"}
	if trend {
		allowed = append(allowed, "bucket")
	}
	if err := checkKeys(q, allowed...); err != nil {
		return Filter{}, "", err
	}
	w, err := parseWindowPair(q)
	if err != nil {
		return Filter{}, "", err
	}
	if !w.given {
		return Filter{}, "", qerr("from", "from and to are required")
	}
	bucket := ""
	span := MaxSummarySpan
	if trend {
		bucket, err = required(q, "bucket")
		if err != nil {
			return Filter{}, "", err
		}
		switch bucket {
		case IntervalDay:
			span = MaxDaySpan
		case IntervalMonth:
			span = MaxMonthSpan
		default:
			return Filter{}, "", qerr("bucket", "must be day or month")
		}
	}
	if err := checkSpan(w.from, w.to, span); err != nil {
		return Filter{}, "", err
	}
	f := Filter{From: w.from, To: w.to}
	if err := parseMagnitudes(q, &f); err != nil {
		return Filter{}, "", err
	}
	if err := parseBBox(q, &f); err != nil {
		return Filter{}, "", err
	}
	if err := parseRegion(q, &f); err != nil {
		return Filter{}, "", err
	}
	return f, bucket, nil
}
