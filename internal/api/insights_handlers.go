package api

import (
	"math"
	"net/http"
	"sort"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

// Insights: database queries, outgoing HTTP calls, cache operations, queue messages and AI model calls,
// from the span rollup (span_hourly and span_daily_hist).

// SpanTotals are the numbers of a set of spans.
type SpanTotals struct {
	Count        int64   `json:"count"`
	Errors       int64   `json:"errors"`
	ClientErrors int64   `json:"clientErrors"`
	SumMs        float64 `json:"sumMs"`
	AvgMs        float64 `json:"avgMs"`
	P50          float64 `json:"p50"`
	P95          float64 `json:"p95"`
	PerMinute    float64 `json:"perMinute"`
	Hits         int64   `json:"hits"`
	Reads        int64   `json:"reads"`
	Bytes        int64   `json:"bytes"`
	WaitMs       float64 `json:"waitMs"`
	TokensIn     int64   `json:"tokensIn"`
	TokensOut    int64   `json:"tokensOut"`
	Cost         float64 `json:"cost"`
}

const spanTotalsCols = `COALESCE(sum(count), 0)::bigint, COALESCE(sum(errors), 0)::bigint, COALESCE(sum(client_errors), 0)::bigint,
	COALESCE(sum(sum_ms), 0), COALESCE(sum(hits), 0)::bigint, COALESCE(sum(reads), 0)::bigint, COALESCE(sum(bytes), 0)::bigint,
	COALESCE(sum(wait_ms), 0), COALESCE(sum(tokens_in), 0)::bigint, COALESCE(sum(tokens_out), 0)::bigint, COALESCE(sum(cost), 0)`

func (t *SpanTotals) dest() []any {
	return []any{&t.Count, &t.Errors, &t.ClientErrors, &t.SumMs, &t.Hits, &t.Reads, &t.Bytes, &t.WaitMs, &t.TokensIn, &t.TokensOut, &t.Cost}
}

func (t *SpanTotals) finish(minutes float64) {
	if t.Count > 0 {
		t.AvgMs = t.SumMs / float64(t.Count)
	}
	if minutes > 0 {
		t.PerMinute = float64(t.Count) / minutes
	}
}

// SpanGroup is one query, URL, key pattern, queue or model.
type SpanGroup struct {
	Group  string `json:"group"`
	System string `json:"system"`
	SpanTotals
}

// SpanTx is one transaction's use of a group.
type SpanTx struct {
	Transaction string `json:"transaction"`
	SampleTrace string `json:"sampleTrace"`
	SpanTotals
}

// SpanPoint is one hour or day.
type SpanPoint struct {
	Time time.Time `json:"time"`
	SpanTotals
}

var insightModules = map[string]bool{"db": true, "http": true, "cache": true, "queue": true, "ai": true}

// bucketMs is the representative duration of a perf_bucket (as perf_bucket_ms in SQL).
func bucketMs(b int16) float64 { return 0.1 * math.Pow(1.08, float64(b)+0.5) }

func histPercentile(h map[int16]int64, p float64) float64 {
	var n int64
	keys := make([]int16, 0, len(h))
	for b, c := range h {
		n += c
		keys = append(keys, b)
	}
	if n == 0 {
		return 0
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	target := int64(math.Ceil(float64(n) * p))
	var seen int64
	for _, b := range keys {
		seen += h[b]
		if seen >= target {
			return bucketMs(b)
		}
	}
	return bucketMs(keys[len(keys)-1])
}

// insights: GET /organizations/{org}/insights/{module}?period=24h &project=slug &system=name &group=…
// Totals, a series, the systems seen, and either the top groups or (with ?group) the transactions using it.
func (s *Server) insights(w http.ResponseWriter, r *http.Request) {
	module := chi.URLParam(r, "module")
	if !insightModules[module] {
		writeError(w, http.StatusNotFound, "unknown module")
		return
	}
	q := r.URL.Query()
	hours := map[string]int{"1h": 1, "24h": 24, "7d": 168, "14d": 336, "30d": 720, "90d": 2160}[q.Get("period")]
	if hours == 0 {
		hours = 24
	}
	project, system, group := q.Get("project"), q.Get("system"), q.Get("group")
	if len(project) > 100 || len(system) > 200 || len(group) > 1000 {
		writeError(w, http.StatusBadRequest, "invalid filter")
		return
	}
	now := time.Now().UTC()
	since := now.Add(-time.Duration(hours) * time.Hour).Truncate(time.Hour)
	step := time.Hour
	if hours > 168 {
		step = 24 * time.Hour
		since = since.Truncate(step)
	}
	minutes := now.Sub(since).Minutes()
	sortBy := map[string]string{"time": "sum(sum_ms)", "count": "sum(count)", "avg": "sum(sum_ms) / sum(count)",
		"errors": "sum(errors)", "tokens": "sum(tokens_in + tokens_out)", "cost": "sum(cost)", "bytes": "sum(bytes)"}[q.Get("sort")]
	if sortBy == "" {
		sortBy = "sum(sum_ms)"
	}

	type response struct {
		Totals       SpanTotals  `json:"totals"`
		Series       []SpanPoint `json:"series"`
		Systems      []string    `json:"systems"`
		Groups       []SpanGroup `json:"groups"`
		Transactions []SpanTx    `json:"transactions"`
	}
	out := response{Series: []SpanPoint{}, Systems: []string{}, Groups: []SpanGroup{}, Transactions: []SpanTx{}}
	where := ` FROM span_hourly h JOIN projects p ON p.id = h.project_id
		WHERE h.module = $1 AND h.hour >= $2 AND ($3 = '' OR p.slug = $3) AND ($4 = '' OR h.system = $4) AND ($5 = '' OR h.grp = $5)`
	args := []any{module, since, project, system, group}
	histWhere := ` FROM span_daily_hist d JOIN projects p ON p.id = d.project_id
		WHERE d.module = $1 AND d.day >= ($2::timestamptz AT TIME ZONE 'UTC')::date AND ($3 = '' OR p.slug = $3) AND ($4 = '' OR d.grp = $4)`

	err := s.db.InScope(r.Context(), scope(r), func(tx pgx.Tx) error {
		ctx := r.Context()
		if err := tx.QueryRow(ctx, `SELECT `+spanTotalsCols+where, args...).Scan(out.Totals.dest()...); err != nil {
			return err
		}
		out.Totals.finish(minutes)

		// series
		trunc := "hour"
		if step > time.Hour {
			trunc = "day"
		}
		rows, err := tx.Query(ctx, `SELECT date_trunc('`+trunc+`', h.hour AT TIME ZONE 'UTC') AT TIME ZONE 'UTC', `+spanTotalsCols+where+` GROUP BY 1 ORDER BY 1`, args...)
		if err != nil {
			return err
		}
		byTime := map[time.Time]SpanTotals{}
		for rows.Next() {
			var t time.Time
			var st SpanTotals
			if err := rows.Scan(append([]any{&t}, st.dest()...)...); err != nil {
				rows.Close()
				return err
			}
			st.finish(step.Minutes())
			byTime[t.UTC()] = st
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for t := since; !t.After(now); t = t.Add(step) {
			out.Series = append(out.Series, SpanPoint{Time: t, SpanTotals: byTime[t]})
		}

		// systems
		rows, err = tx.Query(ctx, `SELECT DISTINCT h.system`+where+` AND h.system <> '' ORDER BY 1 LIMIT 50`, module, since, project, "", group)
		if err != nil {
			return err
		}
		for rows.Next() {
			var sys string
			if err := rows.Scan(&sys); err != nil {
				rows.Close()
				return err
			}
			out.Systems = append(out.Systems, sys)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}

		// percentiles, overall and per group
		hists := map[string]map[int16]int64{}
		rows, err = tx.Query(ctx, `SELECT d.grp, d.bucket, sum(d.count)::bigint`+histWhere+` GROUP BY 1, 2`, module, since, project, group)
		if err != nil {
			return err
		}
		overall := map[int16]int64{}
		for rows.Next() {
			var g string
			var b int16
			var c int64
			if err := rows.Scan(&g, &b, &c); err != nil {
				rows.Close()
				return err
			}
			if hists[g] == nil {
				hists[g] = map[int16]int64{}
			}
			hists[g][b] += c
			overall[b] += c
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if system == "" { // the histogram isn't split by system
			out.Totals.P50, out.Totals.P95 = histPercentile(overall, 0.5), histPercentile(overall, 0.95)
		}

		if group == "" {
			rows, err = tx.Query(ctx, `SELECT h.grp, max(h.system), `+spanTotalsCols+where+` GROUP BY 1 ORDER BY `+sortBy+` DESC NULLS LAST, 1 LIMIT 100`, args...)
			if err != nil {
				return err
			}
			for rows.Next() {
				var g SpanGroup
				if err := rows.Scan(append([]any{&g.Group, &g.System}, g.SpanTotals.dest()...)...); err != nil {
					rows.Close()
					return err
				}
				g.finish(minutes)
				g.P50, g.P95 = histPercentile(hists[g.Group], 0.5), histPercentile(hists[g.Group], 0.95)
				out.Groups = append(out.Groups, g)
			}
			rows.Close()
			return rows.Err()
		}
		out.Totals.P50, out.Totals.P95 = histPercentile(hists[group], 0.5), histPercentile(hists[group], 0.95)
		rows, err = tx.Query(ctx, `SELECT h.transaction, (array_agg(h.sample_trace ORDER BY h.sample_ms DESC))[1], `+spanTotalsCols+where+`
			GROUP BY 1 ORDER BY `+sortBy+` DESC NULLS LAST, 1 LIMIT 100`, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var t SpanTx
			if err := rows.Scan(append([]any{&t.Transaction, &t.SampleTrace}, t.SpanTotals.dest()...)...); err != nil {
				return err
			}
			t.finish(minutes)
			out.Transactions = append(out.Transactions, t)
		}
		return rows.Err()
	})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}
