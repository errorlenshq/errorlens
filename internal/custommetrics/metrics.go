// Package custommetrics ingests and stores application metrics sent by SDKs: counters, gauges and
// distributions with tags, in the statsd line format of envelope "statsd" items:
//
//	name@unit:value[:value…]|type|#tag:value,tag:value|T1700000000
//
// Points are rolled up per hour (count, sum, min, max, last) and, for distributions, into a daily
// histogram for percentiles.
package custommetrics

import (
	"context"
	"encoding/json"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/errorlenshq/errorlens/internal/db"
	"github.com/errorlenshq/errorlens/internal/queue"
	"github.com/errorlenshq/errorlens/internal/scrub"
)

// JobKind stores a batch of metric points.
const JobKind = "metrics.store"

// Types.
const (
	Counter      = "c"
	Gauge        = "g"
	Distribution = "d"
)

const (
	maxLinesPerItem   = 1000
	maxValuesPerLine  = 1000
	maxTags           = 10
	maxNamesPerProj   = 500  // distinct metric names a project can have
	maxSeriesPerHour  = 1000 // distinct tag sets of one metric in one hour
	maxPastAge        = 7 * 24 * time.Hour
	maxFutureSkew     = time.Hour
	maxTagKeyLength   = 32
	maxTagValueLength = 200
)

var (
	nameRe   = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_.\-/]{0,149}$`)
	unitRe   = regexp.MustCompile(`^[a-zA-Z0-9_]{1,15}$`)
	tagKeyRe = regexp.MustCompile(`^[a-zA-Z0-9_.\-/]{1,32}$`)
)

// Point is one metric line: all values of one metric with one tag set at one time.
type Point struct {
	Name   string            `json:"name"`
	Unit   string            `json:"unit"`
	Type   string            `json:"type"`
	Tags   map[string]string `json:"tags"`
	Time   time.Time         `json:"time"`
	Count  int64             `json:"count"`
	Sum    float64           `json:"sum"`
	Min    float64           `json:"min"`
	Max    float64           `json:"max"`
	Last   float64           `json:"last"`
	Values []float64         `json:"values,omitempty"` // distributions: kept for the histogram
}

// TagsKey is the canonical form of a tag set, part of a series' identity.
func TagsKey(tags map[string]string) string {
	keys := make([]string, 0, len(tags))
	for k := range tags {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for i, k := range keys {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(tags[k])
	}
	return b.String()
}

func finite(f float64) bool { return !math.IsNaN(f) && !math.IsInf(f, 0) && math.Abs(f) < 1e15 }

// unescapeTag reverses the statsd tag value escapes.
func unescapeTag(v string) string {
	if !strings.Contains(v, `\`) {
		return v
	}
	r := strings.NewReplacer(`\n`, "\n", `\r`, "\r", `\t`, "\t", `\\`, `\`, `\u{2c}`, ",", `\u{7c}`, "|")
	return r.Replace(v)
}

// ParseStatsd reads a statsd item. Invalid lines are skipped; sets ("s") are not supported and skipped.
func ParseStatsd(payload []byte, now time.Time, s *scrub.Scrubber) []Point {
	var out []Point
	for _, line := range strings.Split(string(payload), "\n") {
		if len(out) >= maxLinesPerItem {
			break
		}
		if p, ok := parseLine(strings.TrimSpace(line), now, s); ok {
			out = append(out, p)
		}
	}
	return out
}

func parseLine(line string, now time.Time, s *scrub.Scrubber) (Point, bool) {
	var p Point
	parts := strings.Split(line, "|")
	if len(parts) < 2 {
		return p, false
	}
	head := parts[0]
	colon := strings.IndexByte(head, ':')
	if colon <= 0 {
		return p, false
	}
	name, rawValues := head[:colon], head[colon+1:]
	if at := strings.IndexByte(name, '@'); at >= 0 {
		p.Unit = name[at+1:]
		name = name[:at]
		if p.Unit != "" && !unitRe.MatchString(p.Unit) {
			return p, false
		}
	}
	if !nameRe.MatchString(name) {
		return p, false
	}
	p.Name = name
	p.Type = parts[1]
	if p.Type != Counter && p.Type != Gauge && p.Type != Distribution {
		return p, false
	}
	p.Time = now
	p.Tags = map[string]string{}
	for _, part := range parts[2:] {
		switch {
		case strings.HasPrefix(part, "#"):
			for _, kv := range strings.Split(part[1:], ",") {
				k, v, _ := strings.Cut(kv, ":")
				v = unescapeTag(v)
				if !tagKeyRe.MatchString(k) || v == "" || len(p.Tags) >= maxTags {
					continue
				}
				if len(v) > maxTagValueLength {
					v = v[:maxTagValueLength]
				}
				p.Tags[k] = v
			}
		case strings.HasPrefix(part, "T"):
			if sec, err := strconv.ParseInt(part[1:], 10, 64); err == nil {
				p.Time = time.Unix(sec, 0).UTC()
			}
		}
	}
	if p.Time.Before(now.Add(-maxPastAge)) || p.Time.After(now.Add(maxFutureSkew)) {
		return p, false
	}
	if s != nil && len(p.Tags) > 0 {
		tags := map[string]any{}
		for k, v := range p.Tags {
			tags[k] = v
		}
		scrubbed := s.Event(map[string]any{"extra": tags})["extra"].(map[string]any)
		for k, v := range scrubbed {
			if str, ok := v.(string); ok {
				p.Tags[k] = str
			}
		}
	}
	var vals []float64
	for _, raw := range strings.Split(rawValues, ":") {
		if len(vals) >= maxValuesPerLine {
			break
		}
		f, err := strconv.ParseFloat(raw, 64)
		if err != nil || !finite(f) {
			return p, false
		}
		vals = append(vals, f)
	}
	if len(vals) == 0 {
		return p, false
	}
	if p.Type == Gauge && len(vals) == 5 { // last:min:max:sum:count
		p.Last, p.Min, p.Max, p.Sum, p.Count = vals[0], vals[1], vals[2], vals[3], int64(vals[4])
		if p.Count <= 0 || p.Count > 1e9 {
			return p, false
		}
		return p, true
	}
	p.Min, p.Max = vals[0], vals[0]
	for _, v := range vals {
		p.Sum += v
		p.Min = math.Min(p.Min, v)
		p.Max = math.Max(p.Max, v)
	}
	p.Count = int64(len(vals))
	p.Last = vals[len(vals)-1]
	if p.Type == Distribution {
		p.Values = vals
	}
	return p, true
}

// Bucket maps a value to a histogram bucket: 5% wide on a log scale, signed, 0 for zero.
func Bucket(x float64) int16 {
	if math.Abs(x) < 1e-9 {
		return 0
	}
	b := math.Floor(math.Log(math.Abs(x))/math.Log(1.05)) + 500
	b = math.Max(1, math.Min(b, 1400))
	if x < 0 {
		return -int16(b)
	}
	return int16(b)
}

// BucketValue is a bucket's representative value.
func BucketValue(b int16) float64 {
	if b == 0 {
		return 0
	}
	sign := 1.0
	if b < 0 {
		sign, b = -1, -b
	}
	return sign * math.Pow(1.05, float64(b)-500+0.5)
}

// series limits how many tag sets a metric gets per hour, per process.
type seriesLimiter struct {
	mu   sync.Mutex
	hour time.Time
	seen map[string]map[string]bool // project/name -> tag sets
}

var limit = &seriesLimiter{seen: map[string]map[string]bool{}}

func (l *seriesLimiter) allow(project uuid.UUID, p Point) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	hour := time.Now().UTC().Truncate(time.Hour)
	if !hour.Equal(l.hour) {
		l.hour, l.seen = hour, map[string]map[string]bool{}
	}
	k := project.String() + "/" + p.Name
	set := l.seen[k]
	if set == nil {
		set = map[string]bool{}
		l.seen[k] = set
	}
	tk := TagsKey(p.Tags)
	if set[tk] {
		return true
	}
	if len(set) >= maxSeriesPerHour {
		return false
	}
	set[tk] = true
	return true
}

// Limit drops points over a metric's tag-set limit.
func Limit(project uuid.UUID, ps []Point) []Point {
	out := ps[:0]
	for _, p := range ps {
		if limit.allow(project, p) {
			out = append(out, p)
		}
	}
	return out
}

// Job is the queued batch.
type Job struct {
	OrgID     uuid.UUID `json:"org_id"`
	ProjectID uuid.UUID `json:"project_id"`
	Points    []Point   `json:"points"`
}

// Enqueue queues points for storage.
func Enqueue(ctx context.Context, d *db.DB, org, project uuid.UUID, ps []Point) error {
	if len(ps) == 0 {
		return nil
	}
	_, err := queue.Enqueue(ctx, d.Pool, JobKind, Job{OrgID: org, ProjectID: project, Points: ps}, time.Time{})
	return err
}

// Store is the queue handler.
func Store(d *db.DB) queue.Handler {
	return func(ctx context.Context, j queue.Job) error {
		var job Job
		if err := json.Unmarshal(j.Payload, &job); err != nil {
			return err
		}
		return d.InScope(ctx, db.Scope{OrgID: job.OrgID}, func(tx pgx.Tx) error {
			// names the project already has, and room for new ones
			known := map[string]bool{}
			rows, err := tx.Query(ctx, `SELECT name FROM metric_names WHERE project_id = $1`, job.ProjectID)
			if err != nil {
				return err
			}
			for rows.Next() {
				var n string
				if err := rows.Scan(&n); err != nil {
					rows.Close()
					return err
				}
				known[n] = true
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
			var (
				names, units, types, tagKeys, tagsJSON []string
				hours                                  []time.Time
				counts                                 []int64
				sums, mins, maxs, lasts                []float64
				lastTs                                 []time.Time
				hName, hTags                           []string
				hDays                                  []time.Time
				hBuckets                               []int16
			)
			newNames := map[string][2]string{}
			for _, p := range job.Points {
				if !known[p.Name] {
					if len(known) >= maxNamesPerProj {
						continue
					}
					known[p.Name] = true
					newNames[p.Name] = [2]string{p.Type, p.Unit}
				}
				tk := TagsKey(p.Tags)
				tj, _ := json.Marshal(p.Tags)
				names, units, types, tagKeys, tagsJSON = append(names, p.Name), append(units, p.Unit), append(types, p.Type), append(tagKeys, tk), append(tagsJSON, string(tj))
				hours = append(hours, p.Time.UTC().Truncate(time.Hour))
				counts, sums, mins, maxs, lasts = append(counts, p.Count), append(sums, p.Sum), append(mins, p.Min), append(maxs, p.Max), append(lasts, p.Last)
				lastTs = append(lastTs, p.Time)
				day := p.Time.UTC().Truncate(24 * time.Hour)
				for _, v := range p.Values {
					hName, hTags, hDays, hBuckets = append(hName, p.Name), append(hTags, tk), append(hDays, day), append(hBuckets, Bucket(v))
				}
			}
			for n, tu := range newNames {
				if _, err := tx.Exec(ctx, `INSERT INTO metric_names (org_id, project_id, name, type, unit) VALUES ($1, $2, $3, $4, $5)
					ON CONFLICT (project_id, name) DO NOTHING`, job.OrgID, job.ProjectID, n, tu[0], tu[1]); err != nil {
					return err
				}
			}
			if len(names) == 0 {
				return nil
			}
			_, err = tx.Exec(ctx, `
				INSERT INTO metric_hourly AS m (org_id, project_id, name, type, tags_key, hour, unit, tags, count, sum, min, max, last, last_ts)
				SELECT $1, $2, name, type, tk, hour, max(unit), (array_agg(tags::jsonb))[1], sum(cnt), sum(s), min(mn), max(mx),
					(array_agg(lst ORDER BY ts DESC))[1], max(ts)
				FROM unnest($3::text[], $4::text[], $5::text[], $6::text[], $7::text[], $8::timestamptz[], $9::int8[], $10::float8[],
					$11::float8[], $12::float8[], $13::float8[], $14::timestamptz[])
					AS u(name, unit, type, tk, tags, hour, cnt, s, mn, mx, lst, ts)
				GROUP BY name, type, tk, hour ORDER BY name, type, tk, hour
				ON CONFLICT (project_id, name, type, tags_key, hour) DO UPDATE SET
					count = m.count + EXCLUDED.count, sum = m.sum + EXCLUDED.sum,
					min = LEAST(m.min, EXCLUDED.min), max = GREATEST(m.max, EXCLUDED.max),
					last = CASE WHEN EXCLUDED.last_ts >= m.last_ts THEN EXCLUDED.last ELSE m.last END,
					last_ts = GREATEST(m.last_ts, EXCLUDED.last_ts)`,
				job.OrgID, job.ProjectID, names, units, types, tagKeys, tagsJSON, hours, counts, sums, mins, maxs, lasts, lastTs)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE metric_names SET last_seen = now() WHERE project_id = $1 AND name = ANY($2) AND last_seen < now() - interval '1 minute'`,
				job.ProjectID, names); err != nil {
				return err
			}
			if len(hName) == 0 {
				return nil
			}
			_, err = tx.Exec(ctx, `
				INSERT INTO metric_daily_hist AS h (org_id, project_id, name, tags_key, day, bucket, count)
				SELECT $1, $2, name, tk, day, b, count(*) FROM unnest($3::text[], $4::text[], $5::date[], $6::int2[]) AS u(name, tk, day, b)
				GROUP BY 3, 4, 5, 6 ORDER BY 3, 4, 5, 6
				ON CONFLICT (project_id, name, tags_key, day, bucket) DO UPDATE SET count = h.count + EXCLUDED.count`,
				job.OrgID, job.ProjectID, hName, hTags, hDays, hBuckets)
			return err
		})
	}
}
