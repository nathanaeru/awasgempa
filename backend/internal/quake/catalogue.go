package quake

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Sentinel errors a Store maps driver failures onto.
var (
	ErrNotFound         = errors.New("quake: not found")
	ErrUnavailable      = errors.New("quake: store unavailable")
	ErrTimeout          = errors.New("quake: query timeout")
	ErrInvalidCatalogue = errors.New("quake: invalid catalogue data")
)

// Store is the read contract. limit is the actual database limit; the HTTP
// layer requests limit+1 itself to detect truncation.
type Store interface {
	List(ctx context.Context, f Filter, after *PageKey, limit int) ([]Earthquake, error)
	ByID(ctx context.Context, id string) (Earthquake, error)
	Nearby(ctx context.Context, f Filter, center Point, maxMeters float64, limit int) ([]DistanceEvent, error)
	Summary(ctx context.Context, f Filter) (Summary, error)
	Trend(ctx context.Context, f Filter, interval string) ([]Bucket, error)
}

// Trend intervals.
const (
	IntervalDay   = "day"
	IntervalMonth = "month"
)

// BucketStart returns the start of the WIB calendar bucket containing t.
func BucketStart(t time.Time, interval string) (time.Time, error) {
	t = t.In(Jakarta)
	switch interval {
	case IntervalDay:
		return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, Jakarta), nil
	case IntervalMonth:
		return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, Jakarta), nil
	}
	return time.Time{}, fmt.Errorf("quake: unknown interval %q", interval)
}

const maxFillBuckets = 10000

// FillBuckets zero-fills the buckets intersecting [from,to) in ascending
// order. Rows in got are matched by instant; empty buckets get count 0 and nil
// magnitudes. No bucket is generated when `to` falls exactly on a boundary.
// Rows not intersecting the window are dropped.
func FillBuckets(from, to time.Time, interval string, got []Bucket) ([]Bucket, error) {
	start, err := BucketStart(from, interval)
	if err != nil {
		return nil, err
	}
	byStart := make(map[int64]Bucket, len(got))
	for _, b := range got {
		byStart[b.Start.UnixMilli()] = b
	}
	out := []Bucket{}
	for start.Before(to) {
		if len(out) >= maxFillBuckets {
			return nil, errors.New("quake: too many buckets")
		}
		b := Bucket{Start: start}
		if g, ok := byStart[start.UnixMilli()]; ok {
			b.Count, b.AverageMagnitude, b.MaxMagnitude = g.Count, g.AverageMagnitude, g.MaxMagnitude
		}
		out = append(out, b)
		if interval == IntervalDay {
			start = start.AddDate(0, 0, 1)
		} else {
			start = start.AddDate(0, 1, 0)
		}
	}
	return out, nil
}
