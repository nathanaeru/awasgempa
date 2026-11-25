package quake

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"
	"time"
)

// MaxCursorLen is the maximum encoded cursor length in bytes.
const MaxCursorLen = 2048

const cursorVersion = 1

// cursorToken is the JSON payload of a cursor (base64url, unpadded). It is an
// opaque position + filter binding, not a credential.
type cursorToken struct {
	V    int    `json:"v"`
	From string `json:"from"`
	To   string `json:"to"`
	T    string `json:"t"`
	ID   string `json:"id"`
	H    string `json:"h"`
}

type decodedCursor struct {
	from, to time.Time
	key      PageKey
}

func ms(t time.Time) time.Time { return t.UTC().Truncate(time.Millisecond) }

func fmtFloat(v float64) (string, error) {
	if !finite(v) {
		return "", errors.New("non-finite number")
	}
	if v == 0 {
		v = 0 // normalize negative zero
	}
	return strconv.FormatFloat(v, 'g', -1, 64), nil
}

// filterHash is the canonical digest of everything a cursor must stay bound
// to: resolved window (UTC millis), magnitudes, bbox, region ID and version.
// Absent optional fields have a fixed encoding, strings are length-prefixed,
// and zero signs are normalized. The limit is deliberately excluded.
func filterHash(f Filter) (string, error) {
	if !ms(f.From).Before(ms(f.To)) {
		return "", errors.New("invalid window")
	}
	var b strings.Builder
	b.WriteString("awg-filter-v1;")
	b.WriteString(MillisUTC(f.From))
	b.WriteString(";")
	b.WriteString(MillisUTC(f.To))
	b.WriteString(";")
	opt := func(name string, p *float64) error {
		b.WriteString(name)
		if p == nil {
			b.WriteString("=-;")
			return nil
		}
		s, err := fmtFloat(*p)
		if err != nil {
			return err
		}
		b.WriteString("=" + s + ";")
		return nil
	}
	if err := opt("min", f.MinMagnitude); err != nil {
		return "", err
	}
	if err := opt("max", f.MaxMagnitude); err != nil {
		return "", err
	}
	if f.BBox == nil {
		b.WriteString("bbox=-;")
	} else {
		b.WriteString("bbox=")
		for _, v := range f.BBox {
			s, err := fmtFloat(v)
			if err != nil {
				return "", err
			}
			b.WriteString(s + ",")
		}
		b.WriteString(";")
	}
	if f.RegionID == "" {
		b.WriteString("region=-;")
	} else {
		b.WriteString("region=" + strconv.Itoa(len(f.RegionID)) + ":" + f.RegionID + ";")
		b.WriteString("version=" + strconv.Itoa(len(f.RegionVersion)) + ":" + f.RegionVersion + ";")
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:]), nil
}

func checkKey(f Filter, key PageKey) error {
	from, to := ms(f.From), ms(f.To)
	if !from.Before(to) {
		return cerr("invalid window")
	}
	if !ValidEventID(key.EventID) {
		return cerr("invalid position")
	}
	t := ms(key.Datetime)
	if t.Before(from) || !t.Before(to) {
		return cerr("position outside window")
	}
	return nil
}

// EncodeCursor builds the opaque cursor for the page that ends at key.
func EncodeCursor(f Filter, key PageKey) (string, error) {
	if err := checkKey(f, key); err != nil {
		return "", err
	}
	h, err := filterHash(f)
	if err != nil {
		return "", cerr("invalid filter")
	}
	raw, err := json.Marshal(cursorToken{
		V: cursorVersion, From: MillisUTC(f.From), To: MillisUTC(f.To),
		T: MillisUTC(key.Datetime), ID: key.EventID, H: h,
	})
	if err != nil {
		return "", err
	}
	s := base64.RawURLEncoding.EncodeToString(raw)
	if len(s) > MaxCursorLen {
		return "", cerr("cursor too long")
	}
	return s, nil
}

// ValidateCursor compares the filter digest carried by key with the digest of
// f (call after the handler has attached RegionVersion) and re-checks the
// position against the window. A nil key is valid.
func ValidateCursor(f Filter, key *PageKey) error {
	if key == nil {
		return nil
	}
	if err := checkKey(f, *key); err != nil {
		return err
	}
	h, err := filterHash(f)
	if err != nil {
		return cerr("invalid filter")
	}
	if len(key.Hash) != len(h) || subtle.ConstantTimeCompare([]byte(key.Hash), []byte(h)) != 1 {
		return cerr("cursor does not match the request filters")
	}
	return nil
}

func decodeCursor(s string) (decodedCursor, error) {
	var zero decodedCursor
	if s == "" || len(s) > MaxCursorLen {
		return zero, cerr("malformed cursor")
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(s)
	if err != nil {
		return zero, cerr("malformed cursor")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var tok cursorToken
	if err := dec.Decode(&tok); err != nil {
		return zero, cerr("malformed cursor")
	}
	if err := dec.Decode(new(json.RawMessage)); err != io.EOF {
		return zero, cerr("malformed cursor")
	}
	if tok.V != cursorVersion {
		return zero, cerr("unsupported cursor version")
	}
	from, ok1 := parseMillis(tok.From)
	to, ok2 := parseMillis(tok.To)
	t, ok3 := parseMillis(tok.T)
	if !ok1 || !ok2 || !ok3 {
		return zero, cerr("malformed cursor")
	}
	if !from.Before(to) || to.Sub(from) > MaxListSpan {
		return zero, cerr("invalid cursor window")
	}
	if t.Before(from) || !t.Before(to) {
		return zero, cerr("position outside window")
	}
	if !ValidEventID(tok.ID) {
		return zero, cerr("invalid position")
	}
	if len(tok.H) != 64 {
		return zero, cerr("malformed cursor")
	}
	for i := 0; i < len(tok.H); i++ {
		c := tok.H[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return zero, cerr("malformed cursor")
		}
	}
	return decodedCursor{from: from, to: to, key: PageKey{Datetime: t, EventID: tok.ID, Hash: tok.H}}, nil
}
