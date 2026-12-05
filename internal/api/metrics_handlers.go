package api

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/errorlenshq/errorlens/internal/custommetrics"
)

// Custom metrics: the metrics a project sends, and queries over them (an aggregate per hour or day,
// optionally grouped by a tag).

// MetricName is one metric a project sends.
type MetricName struct {
	Project  string    `json:"project"`
	Name     string    `json:"name"`
	Type     string    `json:"type"`
	Unit     string    `json:"unit"`
	LastSeen time.Time `json:"lastSeen"`
}

// listMetrics: GET /organizations/{org}/metrics?project=slug
func (s *Server) listMetrics(w http.ResponseWriter, r *http.Request) {
	project := r.URL.Query().Get("project")
	out := []MetricName{}
	err := s.db.InScope(r.Context(), scope(r), func(tx pgx.Tx) error {
		rows, err := tx.Query(r.Context(), `SELECT p.slug, m.name, m.type, m.unit, m.last_seen
			FROM metric_names m JOIN projects p ON p.id = m.project_id
			WHERE ($1 = '' OR p.slug = $1) ORDER BY m.name, p.slug LIMIT 1000`, project)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var m MetricName
			if err := rows.Scan(&m.Project, &m.Name, &m.Type, &m.Unit, &m.LastSeen); err != nil {
				return err
			}
			out = append(out, m)
		}
		return rows.Err()
	})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// MetricSeries is one group's values.
type MetricSeries struct {
	Group  string        `json:"group"`
	Value  *float64      `json:"value"` // over the whole period
	Points []MetricPoint `json:"points"`
}

// MetricPoint is one hour's or day's value; nil when there was no data.
type MetricPoint struct {
	Time  time.Time `json:"time"`
	Value *float64  `json:"value"`
}

var (
	metricAggs = map[string]string{"sum": "sum(sum)", "count": "sum(count)", "avg": "sum(sum) / NULLIF(sum(count), 0)",
		"min": "min(min)", "max": "max(max)", "last": "(array_agg(last ORDER BY last_ts DESC))[1]"}
	metricPercentiles = map[string]float64{"p50": 0.5, "p75": 0.75, "p90": 0.9, "p95": 0.95, "p99": 0.99}
	tagKeyRe          = regexp.MustCompile(`^[a-zA-Z0-9_.\-/]{1,32}$`)
)

// MetricQuery is what queryMetric computes; it is shared with metric alerts.
type MetricQuery struct {
	Project, Name, Agg, GroupBy string
	Filters                     map[string]string
	Since, Until                time.Time
	Step                        time.Duration
}

// parseMetricQuery reads ?name &project &agg &groupBy &filter=tag:value (repeated) &period.
func parseMetricQuery(r *http.Request) (MetricQuery, string) {
	q := r.URL.Query()
	mq := MetricQuery{Project: q.Get("project"), Name: q.Get("name"), Agg: q.Get("agg"), GroupBy: q.Get("groupBy"), Filters: map[string]string{}}
	if mq.Name == "" || len(mq.Name) > 150 || len(mq.Project) > 100 {
		return mq, "name is required"
	}
	if mq.Agg == "" {
		mq.Agg = "sum"
	}
	if metricAggs[mq.Agg] == "" && metricPercentiles[mq.Agg] == 0 {
		return mq, "unknown aggregate"
	}
	if mq.GroupBy != "" && !tagKeyRe.MatchString(mq.GroupBy) {
		return mq, "invalid group by"
	}
	for _, f := range q["filter"] {
		k, v, ok := strings.Cut(f, ":")
		if !ok || !tagKeyRe.MatchString(k) || len(v) > 200 || len(mq.Filters) >= 10 {
			return mq, "invalid filter"
		}
		mq.Filters[k] = v
	}
	hours := map[string]int{"1h": 1, "24h": 24, "7d": 168, "14d": 336, "30d": 720, "90d": 2160}[q.Get("period")]
	if hours == 0 {
		hours = 24
	}
	mq.Until = time.Now().UTC()
	mq.Since = mq.Until.Add(-time.Duration(hours) * time.Hour).Truncate(time.Hour)
	mq.Step = time.Hour
	if hours > 168 || metricPercentiles[mq.Agg] > 0 { // percentiles come from the daily histogram
		mq.Step = 24 * time.Hour
		mq.Since = mq.Since.Truncate(mq.Step)
	}
	return mq, ""
}

// Run computes the query: up to 10 groups (the largest), each with a value per step and one overall.
func (mq MetricQuery) Run(ctx context.Context, tx pgx.Tx) (unit, typ string, out []MetricSeries, tagKeys []string, err error) {
	filters, _ := json.Marshal(mq.Filters)
	group := "''"
	if mq.GroupBy != "" {
		group = "COALESCE(m.tags->>$5, '')"
	}
	tagKeys = []string{}
	if err = tx.QueryRow(ctx, `SELECT m.unit, m.type FROM metric_names m JOIN projects p ON p.id = m.project_id
		WHERE m.name = $1 AND ($2 = '' OR p.slug = $2) ORDER BY m.last_seen DESC LIMIT 1`, mq.Name, mq.Project).Scan(&unit, &typ); err != nil {
		if err == pgx.ErrNoRows {
			return "", "", []MetricSeries{}, tagKeys, nil
		}
		return
	}
	args := []any{mq.Name, mq.Project, mq.Since, string(filters), mq.GroupBy}
	where := ` FROM metric_hourly m JOIN projects p ON p.id = m.project_id
		WHERE m.name = $1 AND ($2 = '' OR p.slug = $2) AND m.hour >= $3 AND m.tags @> $4::jsonb AND ($5 = '' OR true)`

	// tag keys, for the group-by picker
	rows, err := tx.Query(ctx, `SELECT DISTINCT jsonb_object_keys(m.tags)`+where+` LIMIT 50`, args...)
	if err != nil {
		return
	}
	for rows.Next() {
		var k string
		if err = rows.Scan(&k); err != nil {
			rows.Close()
			return
		}
		tagKeys = append(tagKeys, k)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return
	}
	sort.Strings(tagKeys)

	byGroup := map[string]*MetricSeries{}
	var order []string
	steps := map[string]map[time.Time]float64{}
	trunc := "hour"
	if mq.Step > time.Hour {
		trunc = "day"
	}
	if p := metricPercentiles[mq.Agg]; p > 0 {
		hgroup := "''"
		if mq.GroupBy != "" {
			hgroup = "COALESCE(s.tags->>$5, '')"
		}
		// the tag sets matching the filter, then their histograms
		rows, err = tx.Query(ctx, `
			WITH sets AS (SELECT DISTINCT m.project_id, m.tags_key, m.tags`+where+`)
			SELECT `+hgroup+`, h.day::timestamptz, h.bucket, sum(h.count)::bigint
			FROM metric_daily_hist h JOIN sets s ON s.project_id = h.project_id AND s.tags_key = h.tags_key
			WHERE h.name = $1 AND h.day >= ($3::timestamptz AT TIME ZONE 'UTC')::date
			GROUP BY 1, 2, 3`, args...)
		if err != nil {
			return
		}
		hist := map[string]map[time.Time]map[int16]int64{}
		total := map[string]map[int16]int64{}
		for rows.Next() {
			var g string
			var day time.Time
			var b int16
			var c int64
			if err = rows.Scan(&g, &day, &b, &c); err != nil {
				rows.Close()
				return
			}
			if hist[g] == nil {
				hist[g], total[g] = map[time.Time]map[int16]int64{}, map[int16]int64{}
			}
			day = day.UTC()
			if hist[g][day] == nil {
				hist[g][day] = map[int16]int64{}
			}
			hist[g][day][b] += c
			total[g][b] += c
		}
		rows.Close()
		if err = rows.Err(); err != nil {
			return
		}
		for g, days := range hist {
			v := metricPercentile(total[g], p)
			byGroup[g] = &MetricSeries{Group: g, Value: &v}
			steps[g] = map[time.Time]float64{}
			for d, h := range days {
				steps[g][d] = metricPercentile(h, p)
			}
			order = append(order, g)
		}
		sort.Slice(order, func(i, j int) bool { return *byGroup[order[i]].Value > *byGroup[order[j]].Value })
	} else {
		agg := metricAggs[mq.Agg]
		rows, err = tx.Query(ctx, `SELECT `+group+`, `+agg+where+` GROUP BY 1 ORDER BY 2 DESC NULLS LAST, 1 LIMIT 10`, args...)
		if err != nil {
			return
		}
		for rows.Next() {
			var g string
			var v *float64
			if err = rows.Scan(&g, &v); err != nil {
				rows.Close()
				return
			}
			byGroup[g] = &MetricSeries{Group: g, Value: v}
			steps[g] = map[time.Time]float64{}
			order = append(order, g)
		}
		rows.Close()
		if err = rows.Err(); err != nil {
			return
		}
		rows, err = tx.Query(ctx, `SELECT `+group+`, date_trunc('`+trunc+`', m.hour AT TIME ZONE 'UTC') AT TIME ZONE 'UTC', `+agg+where+` GROUP BY 1, 2`, args...)
		if err != nil {
			return
		}
		for rows.Next() {
			var g string
			var t time.Time
			var v *float64
			if err = rows.Scan(&g, &t, &v); err != nil {
				rows.Close()
				return
			}
			if steps[g] != nil && v != nil {
				steps[g][t.UTC()] = *v
			}
		}
		rows.Close()
		if err = rows.Err(); err != nil {
			return
		}
	}
	if len(order) > 10 {
		order = order[:10]
	}
	out = []MetricSeries{}
	for _, g := range order {
		ser := byGroup[g]
		ser.Points = []MetricPoint{}
		for t := mq.Since; !t.After(mq.Until); t = t.Add(mq.Step) {
			pt := MetricPoint{Time: t}
			if v, ok := steps[g][t]; ok {
				v := v
				pt.Value = &v
			}
			ser.Points = append(ser.Points, pt)
		}
		out = append(out, *ser)
	}
	return
}

func metricPercentile(h map[int16]int64, p float64) float64 {
	keys := make([]int16, 0, len(h))
	var n int64
	for b, c := range h {
		keys = append(keys, b)
		n += c
	}
	if n == 0 {
		return 0
	}
	sort.Slice(keys, func(i, j int) bool { return custommetrics.BucketValue(keys[i]) < custommetrics.BucketValue(keys[j]) })
	target := int64(float64(n)*p + 0.999999)
	var seen int64
	for _, b := range keys {
		seen += h[b]
		if seen >= target {
			return custommetrics.BucketValue(b)
		}
	}
	return custommetrics.BucketValue(keys[len(keys)-1])
}

// queryMetric: GET /organizations/{org}/metrics/query?name=… &agg=sum|count|avg|min|max|last|p50|p75|p90|p95|p99
// &groupBy=tag &filter=tag:value &project=slug &period=24h
func (s *Server) queryMetric(w http.ResponseWriter, r *http.Request) {
	mq, bad := parseMetricQuery(r)
	if bad != "" {
		writeError(w, http.StatusBadRequest, bad)
		return
	}
	type response struct {
		Unit    string         `json:"unit"`
		Type    string         `json:"type"`
		Series  []MetricSeries `json:"series"`
		TagKeys []string       `json:"tagKeys"`
	}
	var out response
	err := s.db.InScope(r.Context(), scope(r), func(tx pgx.Tx) error {
		var err error
		out.Unit, out.Type, out.Series, out.TagKeys, err = mq.Run(r.Context(), tx)
		return err
	})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}
