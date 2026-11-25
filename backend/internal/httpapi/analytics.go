package httpapi

import (
	"time"

	"awasgempa/backend/internal/quake"
)

const analyticsTZ = "Asia/Jakarta"

type summaryDTO struct {
	Count         int64    `json:"count"`
	AverageMagnit *float64 `json:"average_magnitude"`
	MaxMagnitude  *float64 `json:"max_magnitude"`
	LatestEventAt *string  `json:"latest_event_at"`
}

type bucketDTO struct {
	BucketStart   string   `json:"bucket_start"`
	Count         int64    `json:"count"`
	AverageMagnit *float64 `json:"average_magnitude"`
	MaxMagnitude  *float64 `json:"max_magnitude"`
}

// cleanMag validates an optional aggregate magnitude; ok=false means corrupt.
func cleanMag(p *float64, round bool) (*float64, bool) {
	if p == nil {
		return nil, true
	}
	v := *p
	if !finite(v) {
		return nil, false
	}
	if round {
		v = round2(v)
	}
	return &v, true
}

func (a *API) analyticsFilter(c *call, trend bool) (quake.Filter, string, bool) {
	keys := summaryKeys
	if trend {
		keys = trendsKeys
	}
	q, qe := strictQuery(c.r, keys)
	if qe != nil {
		a.fail(c, *qe)
		return quake.Filter{}, "", false
	}
	f, bucket, err := quake.ParseAnalytics(q, trend)
	if err != nil {
		a.fail(c, queryError(err))
		return quake.Filter{}, "", false
	}
	if e := a.resolveRegion(&f); e != nil {
		a.fail(c, *e)
		return quake.Filter{}, "", false
	}
	if a.noStore(c) {
		return quake.Filter{}, "", false
	}
	return f, bucket, true
}

func (a *API) summary(c *call) {
	f, _, ok := a.analyticsFilter(c, false)
	if !ok {
		return
	}
	s, err := a.store.Summary(c.ctx, f)
	if err != nil {
		a.fail(c, storeError(err, c.ctx))
		return
	}
	avg, ok1 := cleanMag(s.AverageMagnitude, true)
	mx, ok2 := cleanMag(s.MaxMagnitude, false)
	if !ok1 || !ok2 || s.Count < 0 {
		a.badRows(c)
		return
	}
	var latest *string
	if s.LatestEventAt != nil {
		v := quake.MillisUTC(*s.LatestEventAt)
		latest = &v
	}
	a.ok(c, summaryDTO{Count: s.Count, AverageMagnit: avg, MaxMagnitude: mx, LatestEventAt: latest}, map[string]any{
		"from":     quake.MillisUTC(f.From),
		"to":       quake.MillisUTC(f.To),
		"timezone": analyticsTZ,
	})
}

func (a *API) trends(c *call) {
	f, bucket, ok := a.analyticsFilter(c, true)
	if !ok {
		return
	}
	rows, err := a.store.Trend(c.ctx, f, bucket)
	if err != nil {
		a.fail(c, storeError(err, c.ctx))
		return
	}
	out := make([]bucketDTO, 0, len(rows))
	for _, b := range rows {
		avg, ok1 := cleanMag(b.AverageMagnitude, true)
		mx, ok2 := cleanMag(b.MaxMagnitude, false)
		if !ok1 || !ok2 || b.Count < 0 {
			a.badRows(c)
			return
		}
		out = append(out, bucketDTO{
			BucketStart:   b.Start.In(quake.Jakarta).Format(time.RFC3339),
			Count:         b.Count,
			AverageMagnit: avg,
			MaxMagnitude:  mx,
		})
	}
	a.ok(c, out, map[string]any{
		"from":     quake.MillisUTC(f.From),
		"to":       quake.MillisUTC(f.To),
		"timezone": analyticsTZ,
		"bucket":   bucket,
	})
}
