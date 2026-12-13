package push

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

type fakeRepo struct {
	s                Snapshot
	claimed          bool
	result           Result
	reads            int
	mutate           func(*Snapshot, int)
	finishCount      int
	finishedID       string
	finishedRevision string
}

func (f *fakeRepo) List(ctx context.Context, event, cursor string, limit int) ([]string, string, error) {
	if ctx.Err() != nil {
		return nil, "", ctx.Err()
	}
	if limit != MaxBatch {
		return nil, "", errors.New("bad limit")
	}
	return []string{f.s.Installation.ID}, "", nil
}
func (f *fakeRepo) Snapshot(ctx context.Context, event, id string) (Snapshot, error) {
	if ctx.Err() != nil {
		return Snapshot{}, ctx.Err()
	}
	f.reads++
	s := f.s
	if f.mutate != nil {
		f.mutate(&s, f.reads)
	}
	return s, nil
}
func (f *fakeRepo) Claim(ctx context.Context, key, event, id string, now time.Time) (Claim, bool, error) {
	if ctx.Err() != nil {
		return Claim{}, false, ctx.Err()
	}
	if f.claimed {
		return Claim{}, false, nil
	}
	f.claimed = true
	return Claim{key, 1}, true, nil
}
func (f *fakeRepo) Finish(ctx context.Context, c Claim, r Result, id, revision string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	f.result = r
	f.finishedID = id
	f.finishedRevision = revision
	f.finishCount++
	return nil
}

type fakeTransport struct {
	status   int
	after    time.Duration
	err      error
	calls    int
	payload  []byte
	ttl      int
	deadline bool
}

func (f *fakeTransport) Send(ctx context.Context, i Installation, p []byte, ttl int) (int, time.Duration, error) {
	f.calls++
	f.payload = append([]byte(nil), p...)
	f.ttl = ttl
	_, f.deadline = ctx.Deadline()
	return f.status, f.after, f.err
}
func fixture() (time.Time, Snapshot) {
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	return now, Snapshot{
		Control:      Control{Enabled: true, Generation: "g", BaselineRunKey: "base", Cutoff: now.Add(-2 * time.Hour), BaselineIntervalEnd: now.Add(-time.Hour)},
		Run:          Run{Key: "run", Generation: "g", State: "succeeded", IntervalEnd: now.Add(-time.Minute), FetchedAt: now.Add(-time.Minute), CompletedAt: now},
		Candidate:    Candidate{Version: 1, Generation: "g", RunKey: "run", EventID: "a+b/c é", OccurredAt: now.Add(-2 * time.Minute), ExpiresAt: now.Add(28 * time.Minute), Lat: -6.2, Lon: 106.8, Magnitude: 5.2},
		Installation: Installation{ID: "id", Revision: "rev", Endpoint: "private endpoint", P256DH: "key", Auth: "secret", ConsentVersion: "v1", Lat: -6.2, Lon: 106.8, RadiusKM: 50, MinMagnitude: 5},
	}
}
func worker(r *fakeRepo, tr *fakeTransport, now time.Time) Worker {
	return Worker{Repo: r, Transport: tr, Now: func() time.Time { return now }, ConsentVersion: "v1"}
}
func TestDispatchAndDedupPayload(t *testing.T) {
	now, s := fixture()
	r := &fakeRepo{s: s}
	tr := &fakeTransport{status: 201}
	w := worker(r, tr, now)
	for i := 0; i < 2; i++ {
		if _, err := w.DispatchBatch(context.Background(), s.Candidate.EventID, ""); err != nil {
			t.Fatal(err)
		}
	}
	if tr.calls != 1 || r.result.Status != Accepted || tr.ttl != 600 || !tr.deadline {
		t.Fatalf("calls=%d result=%+v ttl=%d deadline=%v", tr.calls, r.result, tr.ttl, tr.deadline)
	}
	var p Payload
	if err := json.Unmarshal(tr.payload, &p); err != nil {
		t.Fatal(err)
	}
	if p.URL != "/#/peta/a%2Bb%2Fc%20%C3%A9" || p.Tag != "quake:a+b/c é" || p.Level != "info" || !strings.Contains(p.Body, "BMKG") {
		t.Fatalf("payload %+v", p)
	}
	if strings.Contains(string(tr.payload), "private endpoint") || strings.Contains(string(tr.payload), "106.8") || strings.Contains(string(tr.payload), "secret") {
		t.Fatal("sensitive payload")
	}
	if DeliveryKey("ab", "c") == DeliveryKey("a", "bc") {
		t.Fatal("ambiguous key")
	}
}
func TestEligibilityFailClosed(t *testing.T) {
	now, base := fixture()
	if !Eligible(base, now, "v1") {
		t.Fatal("fixture")
	}
	tests := []func(*Snapshot){
		func(s *Snapshot) { s.Control.Enabled = false }, func(s *Snapshot) { s.Control.BaselineRunKey = "" }, func(s *Snapshot) { s.Control.BaselineIntervalEnd = time.Time{} },
		func(s *Snapshot) { s.Run.State = "staged" }, func(s *Snapshot) { s.Run.CompletedAt = time.Time{} }, func(s *Snapshot) { s.Run.Generation = "old" }, func(s *Snapshot) { s.Candidate.Generation = "old" }, func(s *Snapshot) { s.Run.Key = "other" }, func(s *Snapshot) { s.Run.IntervalEnd = s.Control.BaselineIntervalEnd }, func(s *Snapshot) { s.Run.FetchedAt = s.Candidate.OccurredAt.Add(-time.Second) }, func(s *Snapshot) { s.Candidate.ExpiresAt = s.Candidate.ExpiresAt.Add(time.Second) }, func(s *Snapshot) { s.Candidate.OccurredAt = now.Add(time.Second) }, func(s *Snapshot) { s.Installation.ConsentVersion = "old" }, func(s *Snapshot) { s.Installation.Revoked = true }, func(s *Snapshot) { s.Installation.MinMagnitude = 6 }, func(s *Snapshot) { s.Installation.Lat = 80 }, func(s *Snapshot) { s.Installation.ExpiresAt = now },
	}
	for i, mutate := range tests {
		s := base
		mutate(&s)
		if Eligible(s, now, "v1") {
			t.Errorf("case %d accepted", i)
		}
	}
}
func TestOutcomes(t *testing.T) {
	tests := []struct {
		status int
		err    error
		want   Status
		retry  bool
	}{{200, nil, Accepted, false}, {404, nil, Expired, false}, {410, nil, Expired, false}, {429, nil, Retry, true}, {503, nil, Retry, true}, {400, nil, Unknown, false}, {0, errors.New("secret"), Unknown, false}, {200, errors.New("timeout"), Unknown, false}, {0, nil, Unknown, false}}
	for _, tt := range tests {
		now, s := fixture()
		r := &fakeRepo{s: s}
		tr := &fakeTransport{status: tt.status, err: tt.err, after: time.Minute * 2}
		if _, err := worker(r, tr, now).DispatchBatch(context.Background(), s.Candidate.EventID, ""); err != nil {
			t.Fatal(err)
		}
		if r.result.Status != tt.want {
			t.Errorf("%d: %+v", tt.status, r.result)
		}
		if tt.want == Expired && (r.finishedID != s.Installation.ID || r.finishedRevision != s.Installation.Revision) {
			t.Fatal("expiration must target the installation and revision actually sent")
		}
		if tt.retry && !r.result.NextAttempt.Equal(now.Add(2*time.Minute)) {
			t.Errorf("retry: %+v", r.result)
		}
	}
}
func TestRefreshAndExpiry(t *testing.T) {
	now, s := fixture()
	r := &fakeRepo{s: s, mutate: func(s *Snapshot, n int) {
		if n == 2 {
			s.Installation.Revoked = true
		}
	}}
	tr := &fakeTransport{status: 200}
	if _, err := worker(r, tr, now).DispatchBatch(context.Background(), s.Candidate.EventID, ""); err != nil {
		t.Fatal(err)
	}
	if tr.calls != 0 || r.result.Status != Suppressed {
		t.Fatal("revoked dispatch")
	}
	s.Candidate.OccurredAt = now.Add(-Window + 1500*time.Millisecond)
	s.Candidate.ExpiresAt = s.Candidate.OccurredAt.Add(Window)
	r = &fakeRepo{s: s}
	tr = &fakeTransport{status: 200}
	if _, err := worker(r, tr, now).DispatchBatch(context.Background(), s.Candidate.EventID, ""); err != nil {
		t.Fatal(err)
	}
	if tr.ttl != 1 {
		t.Fatalf("ttl=%d", tr.ttl)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r = &fakeRepo{s: s}
	tr = &fakeTransport{status: 200}
	if _, err := worker(r, tr, now).DispatchBatch(ctx, s.Candidate.EventID, ""); err == nil || tr.calls != 0 {
		t.Fatal("cancelled dispatch")
	}
}
func TestRetryDoesNotShortenProviderDelay(t *testing.T) {
	now, s := fixture()
	r := &fakeRepo{s: s}
	tr := &fakeTransport{status: 429, after: 40 * time.Minute}
	if _, err := worker(r, tr, now).DispatchBatch(context.Background(), s.Candidate.EventID, ""); err != nil {
		t.Fatal(err)
	}
	if r.result.Status != Unknown || !r.result.NextAttempt.IsZero() {
		t.Fatal("retry scheduled before provider delay or after freshness")
	}
}
func TestRevisionChangeBeforeSendSuppresses(t *testing.T) {
	now, s := fixture()
	r := &fakeRepo{s: s, mutate: func(fresh *Snapshot, reads int) {
		if reads == 2 {
			fresh.Installation.Revision = "rotated"
		}
	}}
	tr := &fakeTransport{status: 410}
	if _, err := worker(r, tr, now).DispatchBatch(context.Background(), s.Candidate.EventID, ""); err != nil {
		t.Fatal(err)
	}
	if tr.calls != 0 || r.finishCount != 1 || r.result.Status != Suppressed {
		t.Fatal("rotation should stop the claimed send")
	}
}
