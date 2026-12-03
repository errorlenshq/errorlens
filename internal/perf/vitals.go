package perf

import (
	"encoding/json"
	"math"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Web vitals: how fast a page loads and responds, as the browser measures it. SDKs send them with page-load
// transactions ("measurements": {"lcp": {"value": 1830, "unit": "millisecond"}, …}); INP, which is only
// known when the visitor leaves, arrives in a standalone "span" item.

// Vital describes one web vital and where Google's "good" and "poor" ratings start.
type Vital struct {
	Key    string  `json:"key"`
	Name   string  `json:"name"`
	Unit   string  `json:"unit"` // "ms" or "" (CLS has no unit)
	Good   float64 `json:"good"` // up to this value: good
	Poor   float64 `json:"poor"` // above this value: poor; between: needs improvement
	Weight float64 `json:"weight"`
	// p10 and median of the log-normal curve that turns a value into a 0–100 score (as Lighthouse does)
	p10, median float64
	max         float64 // larger values are measurement errors
}

// Vitals in display order. The weights add up to 100.
var Vitals = []Vital{
	{Key: "lcp", Name: "Largest Contentful Paint", Unit: "ms", Good: 2500, Poor: 4000, Weight: 30, p10: 2500, median: 4000, max: 600_000},
	{Key: "inp", Name: "Interaction to Next Paint", Unit: "ms", Good: 200, Poor: 500, Weight: 30, p10: 200, median: 500, max: 600_000},
	{Key: "cls", Name: "Cumulative Layout Shift", Unit: "", Good: 0.1, Poor: 0.25, Weight: 15, p10: 0.1, median: 0.25, max: 100},
	{Key: "fcp", Name: "First Contentful Paint", Unit: "ms", Good: 1800, Poor: 3000, Weight: 15, p10: 1800, median: 3000, max: 600_000},
	{Key: "ttfb", Name: "Time to First Byte", Unit: "ms", Good: 800, Poor: 1800, Weight: 10, p10: 800, median: 1800, max: 600_000},
}

// VitalByKey finds a vital, or nil.
func VitalByKey(k string) *Vital {
	for i := range Vitals {
		if Vitals[i].Key == k {
			return &Vitals[i]
		}
	}
	return nil
}

// Rating is "good", "meh" (needs improvement) or "poor".
func (v *Vital) Rating(x float64) string {
	switch {
	case x <= v.Good:
		return "good"
	case x <= v.Poor:
		return "meh"
	}
	return "poor"
}

// Score maps a value to 0–100 on a log-normal curve: the p10 value scores 90 and the median 50.
func (v *Vital) Score(x float64) float64 {
	if x <= 0 {
		return 100
	}
	// solve for the curve's spread from the two control points (z of 0.9 is 1.2816)
	mu := math.Log(v.median)
	sigma := (math.Log(v.median) - math.Log(v.p10)) / 1.2815515655446004
	if sigma <= 0 {
		return 100
	}
	z := (math.Log(x) - mu) / sigma
	// score is the share of the curve above x: 1 - CDF(z)
	return 100 * 0.5 * math.Erfc(z/math.Sqrt2)
}

// PerformanceScore combines the vitals present into one 0–100 score, re-weighting when some are missing
// (a page nobody interacted with has no INP). nil when there are none.
func PerformanceScore(values map[string]float64) *float64 {
	var sum, weights float64
	for _, v := range Vitals {
		if x, ok := values[v.Key]; ok {
			sum += v.Score(x) * v.Weight
			weights += v.Weight
		}
	}
	if weights == 0 {
		return nil
	}
	s := sum / weights
	return &s
}

// Histogram buckets: about 10% wide on a log scale, so a percentile read from them is within ~5%.
// CLS is bucketed in thousandths. Bucket 0 holds values that round to zero.
const bucketBase = 1.1

func scaled(key string, x float64) float64 {
	if key == "cls" {
		return x * 1000
	}
	return x
}

// Bucket returns the histogram bucket for a value.
func Bucket(key string, x float64) int16 {
	s := scaled(key, x)
	if s < 1 {
		return 0
	}
	return int16(math.Ceil(math.Log(s) / math.Log(bucketBase)))
}

// BucketValue is the middle of a bucket (geometric mean of its bounds), in the vital's own unit.
func BucketValue(key string, b int16) float64 {
	if b <= 0 {
		return 0
	}
	v := math.Pow(bucketBase, float64(b)-0.5)
	if key == "cls" {
		return v / 1000
	}
	return v
}

// cleanMeasurements keeps known vitals with plausible values.
func cleanMeasurements(raw map[string]float64) map[string]float64 {
	out := map[string]float64{}
	for k, x := range raw {
		v := VitalByKey(strings.ToLower(k))
		if v == nil || math.IsNaN(x) || math.IsInf(x, 0) || x < 0 || x > v.max {
			continue
		}
		out[v.Key] = x
	}
	return out
}

func number(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	}
	return 0, false
}

// measurementsFromEvent reads the standard "measurements" object and, from our browser SDK's earlier
// versions, the web_vital.* and ttfb_ms trace data.
func measurementsFromEvent(ev map[string]any, traceData map[string]any) map[string]float64 {
	raw := map[string]float64{}
	if m, ok := ev["measurements"].(map[string]any); ok {
		for k, v := range m {
			obj, ok := v.(map[string]any)
			if !ok {
				continue
			}
			x, ok := number(obj["value"])
			if !ok {
				continue
			}
			unit, _ := obj["unit"].(string)
			switch unit {
			case "second":
				x *= 1000
			case "microsecond":
				x /= 1000
			case "nanosecond":
				x /= 1e6
			}
			raw[k] = x
		}
	}
	out := cleanMeasurements(raw)
	fallback := map[string]float64{}
	for k, v := range traceData {
		x, ok := number(v)
		if !ok {
			continue
		}
		if name, found := strings.CutPrefix(k, "web_vital."); found {
			fallback[name] = x
		} else if k == "ttfb_ms" {
			fallback["ttfb"] = x
		}
	}
	for k, x := range cleanMeasurements(fallback) {
		if _, have := out[k]; !have {
			out[k] = x
		}
	}
	return out
}

// FromSpanItem reads a standalone span (envelope item "span") that carries web vitals, such as the INP
// span browser SDKs send when the visitor leaves the page. It returns a vitals-only transaction for the
// page the span belongs to, or nil when the span has no vitals.
func FromSpanItem(payload []byte, header map[string]any) *Transaction {
	var sp struct {
		Op           string                    `json:"op"`
		Description  string                    `json:"description"`
		Start        any                       `json:"start_timestamp"`
		Release      string                    `json:"release"`
		Environment  string                    `json:"environment"`
		TraceID      string                    `json:"trace_id"`
		Data         map[string]any            `json:"data"`
		Measurements map[string]map[string]any `json:"measurements"`
	}
	if len(payload) > 64<<10 || json.Unmarshal(payload, &sp) != nil || len(sp.Measurements) == 0 {
		return nil
	}
	ev := map[string]any{"measurements": map[string]any{}}
	for k, v := range sp.Measurements {
		ev["measurements"].(map[string]any)[k] = v
	}
	m := measurementsFromEvent(ev, nil)
	if len(m) == 0 {
		return nil
	}
	trace, _ := header["trace"].(map[string]any)
	data := func(keys ...string) string {
		for _, k := range keys {
			if s, ok := sp.Data[k].(string); ok && s != "" {
				return s
			}
		}
		return ""
	}
	page := first(data("transaction", "sentry.transaction"), str(trace["transaction"]))
	if page == "" {
		return nil // vitals are kept per page
	}
	start := ts(sp.Start)
	if start.IsZero() {
		start = time.Now().UTC()
	}
	return &Transaction{
		ID:           uuid.New(),
		TraceID:      first(sp.TraceID, str(trace["trace_id"])),
		Name:         PageName(page),
		Op:           clip(sp.Op, 64),
		Status:       "ok",
		Start:        start,
		Release:      clip(first(sp.Release, data("release", "sentry.release"), str(trace["release"])), 250),
		Environment:  clip(first(sp.Environment, data("environment", "sentry.environment"), str(trace["environment"]), "production"), 64),
		Tags:         map[string]string{},
		Measurements: m,
		VitalsOnly:   true,
	}
}

// PageName groups page loads of the same page: the query and fragment are dropped, and path segments
// that are ids (numbers, UUIDs, long hex or random-looking tokens) become ":id", so /orders/1832 and
// /orders/1833 are one page.
func PageName(name string) string {
	if i := strings.IndexAny(name, "?#"); i >= 0 {
		name = name[:i]
	}
	if !strings.HasPrefix(name, "/") {
		return clip(name, 200) // a route name such as "orders.show", already grouped
	}
	segs := strings.Split(name, "/")
	for i, s := range segs {
		if isIDSegment(s) {
			segs[i] = ":id"
		}
	}
	return clip(strings.Join(segs, "/"), 200)
}

func isIDSegment(s string) bool {
	if s == "" {
		return false
	}
	if _, err := uuid.Parse(s); err == nil {
		return true
	}
	digits, hex, letters := 0, 0, 0
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			digits++
		case (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F'):
			hex++
		case (r >= 'g' && r <= 'z') || (r >= 'G' && r <= 'Z'):
			letters++
		case r == '-' || r == '_':
		default:
			return false // words with other characters (dots, @) are names, not ids
		}
	}
	switch {
	case digits == len(s): // 1832
		return true
	case letters == 0 && digits > 0 && len(s) >= 8: // a3f09c21…, long hex
		return true
	case digits >= 2 && len(s) >= 16: // random-looking tokens like k8Qz2mP0aLx91bNe
		return true
	}
	return false
}

func first(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
