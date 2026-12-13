package push

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
)

const (
	MaxInstallations = 100
	MaxBatch         = 20
	MaxAttempts      = 3
	MaxPerHour       = 3
	Window           = 30 * time.Minute
	MaxTTL           = 10 * time.Minute
	OperationTimeout = 5 * time.Second
)

type Control struct {
	Enabled                     bool
	Generation, BaselineRunKey  string
	Cutoff, BaselineIntervalEnd time.Time
}
type Run struct {
	Key, Generation, State              string
	IntervalEnd, FetchedAt, CompletedAt time.Time
}
type Candidate struct {
	Version                     int
	Generation, RunKey, EventID string
	OccurredAt, ExpiresAt       time.Time
	Lat, Lon, Magnitude         float64
}

// Installation is an adapter projection of the B subscription document. Endpoint and
// keys are passed only to Transport; never include them in a payload or error.
type Installation struct {
	ID, Revision, Endpoint, P256DH, Auth, ConsentVersion string
	Revoked                                              bool
	ExpiresAt                                            time.Time
	Lat, Lon, RadiusKM, MinMagnitude                     float64
}
type Snapshot struct {
	Control      Control
	Run          Run
	Candidate    Candidate
	Installation Installation
}

type Payload struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	URL   string `json:"url"`
	Tag   string `json:"tag"`
	Level string `json:"level"`
}
type Status string

const (
	Accepted   Status = "accepted"
	Expired    Status = "expired"
	Retry      Status = "retry"
	Unknown    Status = "unknown"
	Suppressed Status = "suppressed"
)

// Result is the durable, non-sensitive delivery record. Attempt identifies the
// consumed claim; NextAttempt is meaningful only for explicit Retry responses.
type Result struct {
	Key         string
	Attempt     int
	Status      Status
	HTTPStatus  int
	NextAttempt time.Time
}
type Claim struct {
	Key     string
	Attempt int
}

// Repository methods must honor context. A single-worker deployment is required.
// List must enforce at most 100 active installations for the event, without
// truncation that silently hides overflow; return an error on overflow. It returns
// at most limit distinct installation IDs. Cursor advances past every returned ID.
// Claim atomically creates/updates one durable event+installation document,
// checks the 3/hour installation quota atomically, consumes one of 3 attempts,
// and starts in UNKNOWN (never automatically reclaim a crashed/in-flight claim).
// Only a persisted explicit Retry whose NextAttempt has arrived may be reclaimed.
// Snapshot must read current control, run, candidate, and subscription; Revision
// changes on every subscription edit/revocation. Finish conditionally updates the
// exact claim; Expired tombstones only if its revision still matches the sent revision.
// Adapters must fail closed if quota, tombstone or durable writes cannot be ensured;
// no multi-document transaction is assumed. A tombstone can be written first,
// followed by the result, because an unfinished claim remains UNKNOWN.
type Repository interface {
	List(context.Context, string, string, int) (ids []string, next string, err error)
	Snapshot(context.Context, string, string) (Snapshot, error)
	Claim(context.Context, string, string, string, time.Time) (Claim, bool, error)
	Finish(ctx context.Context, claim Claim, result Result, installationID, sentRevision string) error
}

// Transport must honor its context deadline. A nil error and an explicit HTTP
// status is required for classification; every other outcome is ambiguous.
type Transport interface {
	Send(context.Context, Installation, []byte, int) (status int, retryAfter time.Duration, err error)
}
type Worker struct {
	Repo           Repository
	Transport      Transport
	Now            func() time.Time
	ConsentVersion string
}

var ErrWorker = errors.New("push worker operation failed")

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }
func coordinates(lat, lon float64) bool {
	return finite(lat) && finite(lon) && lat >= -90 && lat <= 90 && lon >= -180 && lon <= 180
}
func Eligible(s Snapshot, now time.Time, consent string) bool {
	c, r, e, i := s.Control, s.Run, s.Candidate, s.Installation
	if !c.Enabled || c.Generation == "" || c.BaselineRunKey == "" || c.Cutoff.IsZero() || !c.BaselineIntervalEnd.After(c.Cutoff) || e.Version != 1 || e.EventID == "" || e.RunKey == "" || e.RunKey == c.BaselineRunKey || e.Generation != c.Generation || r.Generation != c.Generation || r.Key != e.RunKey || r.State != "succeeded" || r.CompletedAt.IsZero() || r.IntervalEnd.IsZero() || !r.IntervalEnd.After(c.BaselineIntervalEnd) || r.FetchedAt.IsZero() || r.IntervalEnd.After(r.FetchedAt) || r.FetchedAt.After(r.CompletedAt) || r.CompletedAt.After(now) || e.OccurredAt.IsZero() || !e.OccurredAt.After(c.Cutoff) || e.OccurredAt.After(now) || e.OccurredAt.After(r.FetchedAt) || !e.ExpiresAt.Equal(e.OccurredAt.Add(Window)) || !now.Before(e.ExpiresAt) {
		return false
	}
	if i.ID == "" || i.Revision == "" || i.Revoked || consent == "" || i.ConsentVersion != consent || (!i.ExpiresAt.IsZero() && !now.Before(i.ExpiresAt)) || i.Endpoint == "" || i.P256DH == "" || i.Auth == "" || !coordinates(i.Lat, i.Lon) || !coordinates(e.Lat, e.Lon) || !finite(e.Magnitude) || e.Magnitude < 0 || e.Magnitude > 10 || !finite(i.MinMagnitude) || i.MinMagnitude < 5 || i.MinMagnitude > 8 || !finite(i.RadiusKM) || i.RadiusKM < 25 || i.RadiusKM > 500 || e.Magnitude < i.MinMagnitude {
		return false
	}
	return distanceKM(i.Lat, i.Lon, e.Lat, e.Lon) <= i.RadiusKM
}
func distanceKM(a, b, c, d float64) float64 {
	const rad = math.Pi / 180
	x := math.Sin((c - a) * rad / 2)
	y := math.Sin((d - b) * rad / 2)
	h := x*x + math.Cos(a*rad)*math.Cos(c*rad)*y*y
	return 6371 * 2 * math.Asin(math.Sqrt(math.Min(1, math.Max(0, h))))
}

// segment applies JavaScript encodeURIComponent to UTF-8 bytes.
func segment(s string) string {
	const hexchars = "0123456789ABCDEF"
	var b strings.Builder
	for _, c := range []byte(s) {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("-_.!~*'()", rune(c)) {
			b.WriteByte(c)
		} else {
			b.WriteByte('%')
			b.WriteByte(hexchars[c>>4])
			b.WriteByte(hexchars[c&15])
		}
	}
	return b.String()
}
func MakePayload(e Candidate) Payload {
	return Payload{Title: "Info gempa", Body: fmt.Sprintf("Gempa magnitudo %.1f. Sumber: BMKG. Informasi ini bukan peringatan resmi.", e.Magnitude), URL: "/#/peta/" + segment(e.EventID), Tag: "quake:" + e.EventID, Level: "info"}
}
func DeliveryKey(eventID, installationID string) string {
	h := sha256.New()
	fmt.Fprintf(h, "%d:%s%d:%s", len(eventID), eventID, len(installationID), installationID)
	return hex.EncodeToString(h.Sum(nil))
}
func (w Worker) now() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now()
}
func bounded(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, OperationTimeout)
}

// DispatchBatch processes one page. The caller persists/advances cursor even on
// per-record failure; it must not overlap worker invocations.
func (w Worker) DispatchBatch(ctx context.Context, eventID, cursor string) (string, error) {
	if w.Repo == nil || w.Transport == nil || eventID == "" || w.ConsentVersion == "" {
		return "", ErrWorker
	}
	c, cancel := bounded(ctx)
	ids, next, err := w.Repo.List(c, eventID, cursor, MaxBatch)
	cancel()
	if err != nil || len(ids) > MaxBatch {
		return "", ErrWorker
	}
	var failed bool
	for _, id := range ids {
		if id == "" || w.dispatch(ctx, eventID, id) != nil {
			failed = true
		}
		if ctx.Err() != nil {
			return next, ErrWorker
		}
	}
	if failed {
		return next, ErrWorker
	}
	return next, nil
}
func (w Worker) dispatch(ctx context.Context, eventID, id string) error {
	c, cancel := bounded(ctx)
	s, err := w.Repo.Snapshot(c, eventID, id)
	cancel()
	if err != nil {
		return ErrWorker
	}
	if s.Candidate.EventID != eventID || s.Installation.ID != id || !Eligible(s, w.now(), w.ConsentVersion) {
		return nil
	}
	key := DeliveryKey(eventID, id)
	c, cancel = bounded(ctx)
	claim, ok, err := w.Repo.Claim(c, key, eventID, id, w.now())
	cancel()
	if err != nil {
		return ErrWorker
	}
	if !ok {
		return nil
	}
	if claim.Key != key || claim.Attempt < 1 || claim.Attempt > MaxAttempts {
		return ErrWorker
	}
	result := Result{Key: key, Attempt: claim.Attempt, Status: Suppressed}
	// Refresh after claim, immediately before transport. This cannot eliminate the
	// race with a concurrent revoke without a shared transport gate/transaction.
	c, cancel = bounded(ctx)
	fresh, err := w.Repo.Snapshot(c, eventID, id)
	cancel()
	if err != nil {
		return ErrWorker
	}
	now := w.now()
	if fresh.Candidate.EventID != eventID || fresh.Installation.ID != id || fresh.Control.Generation != s.Control.Generation || fresh.Installation.Revision != s.Installation.Revision || !Eligible(fresh, now, w.ConsentVersion) {
		return w.finish(ctx, claim, result, id, fresh.Installation.Revision)
	}
	ttl := int(fresh.Candidate.ExpiresAt.Sub(now) / time.Second)
	if ttl > int(MaxTTL/time.Second) {
		ttl = int(MaxTTL / time.Second)
	}
	if !fresh.Installation.ExpiresAt.IsZero() {
		n := int(fresh.Installation.ExpiresAt.Sub(now) / time.Second)
		if n < ttl {
			ttl = n
		}
	}
	if ttl <= 0 || ctx.Err() != nil {
		return w.finish(ctx, claim, result, id, fresh.Installation.Revision)
	}
	payload, err := json.Marshal(MakePayload(fresh.Candidate))
	if err != nil {
		return ErrWorker
	}
	c, cancel = context.WithTimeout(ctx, minDuration(OperationTimeout, time.Duration(ttl)*time.Second))
	status, after, sendErr := w.Transport.Send(c, fresh.Installation, payload, ttl)
	cancel()
	result.Status = Unknown
	if sendErr == nil {
		switch {
		case status >= 200 && status < 300:
			result.Status = Accepted
			result.HTTPStatus = status
		case status == 404 || status == 410:
			result.Status = Expired
			result.HTTPStatus = status
		case status == 429 || status >= 500 && status <= 599:
			result.HTTPStatus = status
			if claim.Attempt < MaxAttempts {
				delay := time.Duration(1<<uint(claim.Attempt-1)) * time.Minute
				if after > delay {
					delay = after
				}
				next := w.now().Add(delay)
				if next.Before(fresh.Candidate.ExpiresAt) && (fresh.Installation.ExpiresAt.IsZero() || next.Before(fresh.Installation.ExpiresAt)) {
					result.Status = Retry
					result.NextAttempt = next
				}
			}
		}
	}
	return w.finish(ctx, claim, result, id, fresh.Installation.Revision)
}
func minDuration(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}
func (w Worker) finish(ctx context.Context, claim Claim, r Result, id, revision string) error {
	c, cancel := bounded(ctx)
	defer cancel()
	if w.Repo.Finish(c, claim, r, id, revision) != nil {
		return ErrWorker
	}
	return nil
}
