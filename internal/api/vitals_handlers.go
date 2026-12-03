package api

import (
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/errorlenshq/errorlens/internal/perf"
)

// Web vitals pages: p75 of each vital (the value 75% of page loads beat, as Google reports them), the share
// of good / needs-improvement / poor page loads, and a 0–100 performance score.

// histogram is bucket -> count for one vital.
type histogram map[int16]int64

func (h histogram) total() int64 {
	var n int64
	for _, c := range h {
		n += c
	}
	return n
}

// percentile reads the value below which p (0–1) of the samples fall.
func (h histogram) percentile(key string, p float64) float64 {
	n := h.total()
	if n == 0 {
		return 0
	}
	buckets := make([]int16, 0, len(h))
	for b := range h {
		buckets = append(buckets, b)
	}
	sort.Slice(buckets, func(i, j int) bool { return buckets[i] < buckets[j] })
	target := int64(float64(n)*p + 0.999999) // the ceil(n*p)-th sample
	var seen int64
	for _, b := range buckets {
		seen += h[b]
		if seen >= target {
			return perf.BucketValue(key, b)
		}
	}
	return perf.BucketValue(key, buckets[len(buckets)-1])
}

// VitalStat is one vital's numbers over a set of page loads.
type VitalStat struct {
	P75   float64 `json:"p75"`
	Count int64   `json:"count"`
	Good  float64 `json:"good"` // shares, 0–100
	Meh   float64 `json:"meh"`
	Poor  float64 `json:"poor"`
}

func statOf(key string, h histogram) *VitalStat {
	n := h.total()
	if n == 0 {
		return nil
	}
	v := perf.VitalByKey(key)
	s := &VitalStat{P75: h.percentile(key, 0.75), Count: n}
	for b, c := range h {
		switch v.Rating(perf.BucketValue(key, b)) {
		case "good":
			s.Good += float64(c)
		case "meh":
			s.Meh += float64(c)
		default:
			s.Poor += float64(c)
		}
	}
	s.Good, s.Meh, s.Poor = 100*s.Good/float64(n), 100*s.Meh/float64(n), 100*s.Poor/float64(n)
	return s
}

// VitalsSummary is a set of page loads: every vital's numbers and the score.
type VitalsSummary struct {
	Vitals    map[string]*VitalStat `json:"vitals"`
	Score     *float64              `json:"score"`
	Pageloads int64                 `json:"pageloads"`
}

func summarize(hs map[string]histogram) VitalsSummary {
	out := VitalsSummary{Vitals: map[string]*VitalStat{}}
	p75 := map[string]float64{}
	for k, h := range hs {
		if s := statOf(k, h); s != nil {
			out.Vitals[k] = s
			p75[k] = s.P75
			if k != "inp" && s.Count > out.Pageloads { // INP comes later, not with every page load
				out.Pageloads = s.Count
			}
		}
	}
	out.Score = perf.PerformanceScore(p75)
	return out
}

// PageVitals is one page's summary.
type PageVitals struct {
	Project string `json:"project"`
	Page    string `json:"page"`
	VitalsSummary
}

// VitalsDay is one day's p75 of each vital.
type VitalsDay struct {
	Day   time.Time          `json:"day"`
	P75   map[string]float64 `json:"p75"`
	Score *float64           `json:"score"`
}

type vitalsQuery struct {
	since       time.Time
	project     string
	environment string
	page        string
}

func vitalsParams(w http.ResponseWriter, r *http.Request) (vitalsQuery, bool) {
	q := r.URL.Query()
	days := map[string]int{"24h": 1, "7d": 7, "14d": 14, "30d": 30, "90d": 90}[q.Get("period")]
	if days == 0 {
		days = 14
	}
	vq := vitalsQuery{project: q.Get("project"), environment: q.Get("environment"), page: q.Get("page")}
	if len(vq.environment) > 64 || len(vq.page) > 250 {
		writeError(w, http.StatusBadRequest, "invalid filter")
		return vq, false
	}
	// days are UTC dates: "24h" covers today and yesterday
	today := time.Now().UTC().Truncate(24 * time.Hour)
	vq.since = today.AddDate(0, 0, -days)
	if days == 1 {
		vq.since = today.AddDate(0, 0, -1)
	}
	return vq, true
}

const vitalsWhere = `v.day >= $1 AND ($2 = '' OR p.slug = $2) AND ($3 = '' OR v.environment = $3) AND ($4 = '' OR v.page = $4)`

// readHistograms runs a grouped histogram query and hands each row to add.
func readHistograms(r *http.Request, tx pgx.Tx, vq vitalsQuery, groupCols, extraWhere string, extraArgs []any,
	add func(group []any, vital string, bucket int16, count int64)) error {
	ctx := r.Context()
	sql := `SELECT ` + groupCols + `, v.vital, v.bucket, sum(v.count)::bigint
		FROM vitals_daily v JOIN projects p ON p.id = v.project_id
		WHERE ` + vitalsWhere + extraWhere + `
		GROUP BY ` + groupCols + `, v.vital, v.bucket`
	args := append([]any{vq.since, vq.project, vq.environment, vq.page}, extraArgs...)
	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		vals, err := rows.Values()
		if err != nil {
			return err
		}
		n := len(vals)
		vital, _ := vals[n-3].(string)
		bucket, _ := vals[n-2].(int16)
		count, _ := vals[n-1].(int64)
		add(vals[:n-3], vital, bucket, count)
	}
	return rows.Err()
}

func addTo(m map[string]histogram, vital string, bucket int16, count int64) {
	if m[vital] == nil {
		m[vital] = histogram{}
	}
	m[vital][bucket] += count
}

// webVitals: GET /organizations/{org}/web-vitals?period=7d &project=slug &environment=name &page=/path
// Totals, a daily series, and (without ?page) the 50 busiest pages.
func (s *Server) webVitals(w http.ResponseWriter, r *http.Request) {
	vq, ok := vitalsParams(w, r)
	if !ok {
		return
	}
	type response struct {
		Vitals      []perf.Vital  `json:"vitals"`
		Overall     VitalsSummary `json:"overall"`
		Series      []VitalsDay   `json:"series"`
		Pages       []PageVitals  `json:"pages"`
		Environment []string      `json:"environments"`
	}
	out := response{Vitals: perf.Vitals, Series: []VitalsDay{}, Pages: []PageVitals{}, Environment: []string{}}
	err := s.db.InScope(r.Context(), scope(r), func(tx pgx.Tx) error {
		overall := map[string]histogram{}
		if err := readHistograms(r, tx, vq, "1", "", nil, func(_ []any, v string, b int16, c int64) { addTo(overall, v, b, c) }); err != nil {
			return err
		}
		out.Overall = summarize(overall)

		days := map[string]map[string]histogram{} // by date, 2006-01-02
		if err := readHistograms(r, tx, vq, "v.day", "", nil, func(g []any, v string, b int16, c int64) {
			t, _ := g[0].(time.Time)
			d := t.Format(time.DateOnly)
			if days[d] == nil {
				days[d] = map[string]histogram{}
			}
			addTo(days[d], v, b, c)
		}); err != nil {
			return err
		}
		today := time.Now().UTC().Truncate(24 * time.Hour)
		for d := vq.since; !d.After(today); d = d.AddDate(0, 0, 1) {
			day := VitalsDay{Day: d, P75: map[string]float64{}}
			for k, h := range days[d.Format(time.DateOnly)] {
				if h.total() > 0 {
					day.P75[k] = h.percentile(k, 0.75)
				}
			}
			day.Score = perf.PerformanceScore(day.P75)
			out.Series = append(out.Series, day)
		}

		rows, err := tx.Query(r.Context(), `SELECT DISTINCT v.environment FROM vitals_daily v JOIN projects p ON p.id = v.project_id
			WHERE v.day >= $1 AND ($2 = '' OR p.slug = $2) ORDER BY 1 LIMIT 50`, vq.since, vq.project)
		if err != nil {
			return err
		}
		if out.Environment, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
			return err
		}
		if vq.page != "" {
			return nil
		}

		// the busiest pages: by their most-reported vital other than INP
		rows, err = tx.Query(r.Context(), `
			SELECT project_id, page FROM (
				SELECT v.project_id, v.page, v.vital, sum(v.count) AS n
				FROM vitals_daily v JOIN projects p ON p.id = v.project_id
				WHERE `+vitalsWhere+` AND v.vital <> 'inp'
				GROUP BY 1, 2, 3
			) t GROUP BY 1, 2 ORDER BY max(n) DESC, 2 LIMIT 50`, vq.since, vq.project, vq.environment, vq.page)
		if err != nil {
			return err
		}
		type key struct {
			project uuid.UUID
			page    string
		}
		var top []key
		var projectIDs []uuid.UUID
		var pageNames []string
		for rows.Next() {
			var k key
			if err := rows.Scan(&k.project, &k.page); err != nil {
				return err
			}
			top = append(top, k)
			projectIDs, pageNames = append(projectIDs, k.project), append(pageNames, k.page)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if len(top) == 0 {
			return nil
		}
		byPage := map[key]map[string]histogram{}
		slugs := map[uuid.UUID]string{}
		if err := readHistograms(r, tx, vq, "v.project_id, p.slug, v.page",
			` AND (v.project_id, v.page) IN (SELECT * FROM unnest($5::uuid[], $6::text[]))`, []any{projectIDs, pageNames},
			func(g []any, v string, b int16, c int64) {
				id := uuid.UUID(g[0].([16]byte))
				k := key{id, g[2].(string)}
				slugs[id] = g[1].(string)
				if byPage[k] == nil {
					byPage[k] = map[string]histogram{}
				}
				addTo(byPage[k], v, b, c)
			}); err != nil {
			return err
		}
		for _, k := range top {
			out.Pages = append(out.Pages, PageVitals{Project: slugs[k.project], Page: k.page, VitalsSummary: summarize(byPage[k])})
		}
		return nil
	})
	s.finish(w, r, err, out)
}

// PageLoad is one page load with its vitals, for the slowest-page-loads list.
type PageLoad struct {
	ID           uuid.UUID          `json:"id"`
	TraceID      string             `json:"traceId"`
	Start        time.Time          `json:"start"`
	DurationMs   float64            `json:"durationMs"`
	Release      string             `json:"release"`
	Measurements map[string]float64 `json:"measurements"`
	Tags         map[string]string  `json:"tags"`
}

// pageLoads: GET /organizations/{org}/web-vitals/pageloads?project=slug &page=/path &period=7d &sort=lcp
// The page's slowest page loads by one vital, to open their traces.
func (s *Server) pageLoads(w http.ResponseWriter, r *http.Request) {
	vq, ok := vitalsParams(w, r)
	if !ok {
		return
	}
	if vq.project == "" || vq.page == "" {
		writeError(w, http.StatusBadRequest, "project and page are required")
		return
	}
	sortBy := r.URL.Query().Get("sort")
	if perf.VitalByKey(sortBy) == nil || sortBy == "inp" { // INP isn't on page loads
		sortBy = "lcp"
	}
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	if offset < 0 || offset > 1000 {
		offset = 0
	}
	out := []PageLoad{}
	err := s.db.InScope(r.Context(), scope(r), func(tx pgx.Tx) error {
		rows, err := tx.Query(r.Context(), `
			SELECT t.id, t.trace_id, t.start_ts, t.duration_ms, t.release, t.measurements, t.tags
			FROM transactions t JOIN projects p ON p.id = t.project_id
			WHERE t.org_id = $1 AND t.name = $2 AND t.start_ts >= $3 AND p.slug = $4 AND ($5 = '' OR t.environment = $5)
			  AND t.measurements ? $6
			ORDER BY (t.measurements->>$6)::float8 DESC, t.id LIMIT 25 OFFSET `+strconv.Itoa(offset),
			orgFrom(r.Context()).ID, vq.page, vq.since, vq.project, vq.environment, sortBy)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, pgx.RowToStructByPos[PageLoad])
		return err
	})
	s.finish(w, r, err, out)
}
