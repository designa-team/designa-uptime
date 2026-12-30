package monitor

import (
	"math"
	"time"

	"github.com/designa-team/designa-uptime/internal/checker"
)

// Empty intervals contribute neither a success nor a failure. Each observation
// (including a retry sequence) contributes exactly one sample to availability.
type Bucket struct {
	Start     int64 `json:"t"`
	Count     int64 `json:"n"`
	OK        int64 `json:"u"`
	Responses int64 `json:"r"`
	Latency   int64 `json:"ms"`
}

func (b *Bucket) add(v Bucket) {
	b.Count += v.Count
	b.OK += v.OK
	b.Responses += v.Responses
	b.Latency += v.Latency
}
func (b Bucket) uptime() float64 {
	if b.Count == 0 {
		return 0
	}
	return math.Round(10000*float64(b.OK)/float64(b.Count)) / 100
}
func (b Bucket) ms() int64 {
	if b.Responses == 0 {
		return 0
	}
	return (b.Latency + b.Responses/2) / b.Responses
}

type History struct {
	Last                        checker.Result
	DownSince                   *time.Time
	Recent, Hours, Days, Months []Bucket
}

const day = int64(86400)

func insert(series []Bucket, data Bucket, start, cutoff int64) []Bucket {
	for len(series) > 0 && series[0].Start <= cutoff {
		series = series[1:]
	}
	if len(series) == 0 || series[len(series)-1].Start != start {
		series = append(series, Bucket{Start: start})
	}
	series[len(series)-1].add(data)
	return series
}

func (h *History) observe(round time.Time, result checker.Result) {
	h.Last = result
	t := round.Unix()
	b := Bucket{Count: 1}
	if result.Up() {
		b.OK = 1
	}
	if result.Code != 0 {
		b.Responses = 1
		b.Latency = int64(result.MS)
	}
	h.Recent = insert(h.Recent, b, t, t-day)
	h.Hours = insert(h.Hours, b, t/3600*3600, t-30*day)
	h.Days = insert(h.Days, b, t/day*day, t-365*day)
	month := time.Date(round.Year(), round.Month(), 1, 0, 0, 0, 0, time.UTC)
	h.Months = insert(h.Months, b, month.Unix(), 0)
}

type Window struct {
	Uptime       float64      `json:"uptime"`
	ResponseTime int64        `json:"responseTime"`
	Points       [][3]float64 `json:"points"`
}

func window(series []Bucket, cutoff, width int64) Window {
	var sum, point Bucket
	w := Window{Points: make([][3]float64, 0, 48)}
	flush := func() {
		if point.Count > 0 {
			w.Points = append(w.Points, [3]float64{float64(point.Start), float64(point.ms()), point.uptime()})
		}
	}
	for _, v := range series {
		if v.Start <= cutoff {
			continue
		}
		if point.Count == 0 || v.Start/width != point.Start/width {
			flush()
			point = Bucket{Start: v.Start}
		}
		sum.add(v)
		point.add(v)
	}
	flush()
	w.Uptime = sum.uptime()
	w.ResponseTime = sum.ms()
	return w
}

func (h History) windows(t int64) map[string]Window {
	return map[string]Window{
		"day":   window(h.Recent, t-day, 1800),
		"week":  window(h.Hours, t-7*day, 4*3600),
		"month": window(h.Hours, t-30*day, 12*3600),
		"year":  window(h.Days, t-365*day, 7*day),
		"all":   window(h.Months, 0, day),
	}
}
