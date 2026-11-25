package mongostore

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"awasgempa/backend/internal/quake"
)

const maxBuckets = 8000 // hard guard; the HTTP layer enforces tighter ranges

func round2(v float64) float64 { return math.Round(v*100) / 100 }

func round2p(v *float64) *float64 {
	if v == nil {
		return nil
	}
	r := round2(*v)
	return &r
}

// MongoDB's $avg ignores missing/non-numeric values; count invalid rows so
// the API cannot accidentally return a mean over fewer records than count.
func countInvalidAggregateRows() bson.D {
	valid := bson.D{{Key: "$and", Value: bson.A{
		bson.D{{Key: "$in", Value: bson.A{bson.D{{Key: "$type", Value: "$magnitude"}}, bson.A{"double", "int", "long"}}}},
		bson.D{{Key: "$gte", Value: bson.A{"$magnitude", quake.MagnitudeFloor}}},
		bson.D{{Key: "$lte", Value: bson.A{"$magnitude", quake.MagnitudeCeil}}},
		bson.D{{Key: "$eq", Value: bson.A{bson.D{{Key: "$type", Value: "$datetime"}}, "date"}}},
	}}}
	return bson.D{{Key: "$sum", Value: bson.D{{Key: "$cond", Value: bson.A{valid, 0, 1}}}}}
}

func invalidAggregate(count int64, invalid int64, avg, max *float64) bool {
	return count <= 0 || invalid != 0 || avg == nil || max == nil || !finite(*avg) || !finite(*max)
}

// Summary aggregates the filtered catalogue in Mongo. The average is computed
// from source values and rounded to 2 decimals only after aggregation.
func (s *Store) Summary(ctx context.Context, f quake.Filter) (quake.Summary, error) {
	flt, err := buildFilter(f)
	if err != nil {
		return quake.Summary{}, err
	}
	pipeline := mongo.Pipeline{
		{{Key: "$match", Value: flt}},
		{{Key: "$group", Value: bson.D{
			{Key: "_id", Value: nil},
			{Key: "count", Value: bson.D{{Key: "$sum", Value: 1}}},
			{Key: "invalid", Value: countInvalidAggregateRows()},
			{Key: "avg", Value: bson.D{{Key: "$avg", Value: "$magnitude"}}},
			{Key: "max", Value: bson.D{{Key: "$max", Value: "$magnitude"}}},
			{Key: "latest", Value: bson.D{{Key: "$max", Value: "$datetime"}}},
		}}},
	}
	cur, err := s.eq.Aggregate(ctx, pipeline, options.Aggregate().SetCollation(simpleCollation()))
	if err != nil {
		return quake.Summary{}, mapErr(err)
	}
	defer cur.Close(ctx)

	var rows []struct {
		Count   int64      `bson:"count"`
		Invalid int64      `bson:"invalid"`
		Avg     *float64   `bson:"avg"`
		Max     *float64   `bson:"max"`
		Latest  *time.Time `bson:"latest"`
	}
	if err := cur.All(ctx, &rows); err != nil {
		if isDecode(err) {
			return quake.Summary{}, invalidDoc("undecodable aggregate")
		}
		return quake.Summary{}, mapErr(err)
	}
	if len(rows) == 0 {
		return quake.Summary{}, nil
	}
	r := rows[0]
	if r.Latest == nil || invalidAggregate(r.Count, r.Invalid, r.Avg, r.Max) {
		return quake.Summary{}, invalidDoc("invalid aggregate input")
	}
	out := quake.Summary{Count: r.Count, AverageMagnitude: round2p(r.Avg), MaxMagnitude: round2p(r.Max)}
	if r.Latest != nil {
		t := r.Latest.UTC()
		out.LatestEventAt = &t
	}
	return out, nil
}

// isDecode reports whether err came from BSON decoding rather than the
// transport; cursor.All wraps both.
func isDecode(err error) bool {
	var se mongo.ServerError
	if errors.As(err, &se) || mongo.IsNetworkError(err) || mongo.IsTimeout(err) ||
		errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	return true
}

func truncUnit(t time.Time, unit string) time.Time {
	y, m, d := t.In(quake.Jakarta).Date()
	if unit == "month" {
		d = 1
	}
	return time.Date(y, m, d, 0, 0, 0, 0, quake.Jakarta)
}

func nextUnit(t time.Time, unit string) time.Time {
	if unit == "month" {
		return t.AddDate(0, 1, 0)
	}
	return t.AddDate(0, 0, 1)
}

// Trend groups by WIB calendar day or month in Mongo ($dateTrunc) and
// zero-fills in Go, generating only buckets intersecting [From, To).
func (s *Store) Trend(ctx context.Context, f quake.Filter, interval string) ([]quake.Bucket, error) {
	if interval != "day" && interval != "month" {
		return nil, fmt.Errorf("mongostore: unsupported interval %q", interval)
	}
	if f.From.IsZero() || f.To.IsZero() || !f.From.Before(f.To) {
		return nil, errors.New("mongostore: trend requires a non-empty [from,to) window")
	}
	var starts []time.Time
	for b := truncUnit(f.From, interval); b.Before(f.To); b = nextUnit(b, interval) {
		if len(starts) >= maxBuckets {
			return nil, errors.New("mongostore: too many buckets")
		}
		starts = append(starts, b)
	}
	flt, err := buildFilter(f)
	if err != nil {
		return nil, err
	}
	pipeline := mongo.Pipeline{
		{{Key: "$match", Value: flt}},
		{{Key: "$group", Value: bson.D{
			{Key: "_id", Value: bson.D{{Key: "$dateTrunc", Value: bson.D{
				{Key: "date", Value: bson.D{{Key: "$convert", Value: bson.D{{Key: "input", Value: "$datetime"}, {Key: "to", Value: "date"}, {Key: "onError", Value: nil}, {Key: "onNull", Value: nil}}}}},
				{Key: "unit", Value: interval},
				{Key: "timezone", Value: analyticsTZ},
			}}}},
			{Key: "count", Value: bson.D{{Key: "$sum", Value: 1}}},
			{Key: "invalid", Value: countInvalidAggregateRows()},
			{Key: "avg", Value: bson.D{{Key: "$avg", Value: "$magnitude"}}},
			{Key: "max", Value: bson.D{{Key: "$max", Value: "$magnitude"}}},
		}}},
		{{Key: "$sort", Value: bson.D{{Key: "_id", Value: 1}}}},
	}
	cur, err := s.eq.Aggregate(ctx, pipeline, options.Aggregate().SetCollation(simpleCollation()))
	if err != nil {
		return nil, mapErr(err)
	}
	defer cur.Close(ctx)

	var rows []struct {
		ID      time.Time `bson:"_id"`
		Count   int64     `bson:"count"`
		Invalid int64     `bson:"invalid"`
		Avg     *float64  `bson:"avg"`
		Max     *float64  `bson:"max"`
	}
	if err := cur.All(ctx, &rows); err != nil {
		if isDecode(err) {
			return nil, invalidDoc("undecodable aggregate")
		}
		return nil, mapErr(err)
	}
	byStart := make(map[int64]int, len(rows))
	for i, r := range rows {
		if r.ID.IsZero() || invalidAggregate(r.Count, r.Invalid, r.Avg, r.Max) {
			return nil, invalidDoc("invalid aggregate input")
		}
		byStart[r.ID.UnixMilli()] = i
	}
	out := make([]quake.Bucket, 0, len(starts))
	for _, st := range starts {
		b := quake.Bucket{Start: st}
		if i, ok := byStart[st.UnixMilli()]; ok {
			r := rows[i]
			b.Count = r.Count
			b.AverageMagnitude = round2p(r.Avg)
			b.MaxMagnitude = round2p(r.Max)
		}
		out = append(out, b)
	}
	return out, nil
}
