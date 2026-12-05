package api

import (
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/errorlenshq/errorlens/internal/usage"
)

// StatsRow is a count of one outcome, per bucket, category or project.
type StatsRow struct {
	Key     string `json:"key"` // bucket time (RFC 3339), category or project slug
	Outcome string `json:"outcome"`
	Count   int64  `json:"count"`
}

// stats: GET /organizations/{org}/stats?period=24h|7d|30d|90d &category=error &project=slug — what happened to
// what SDKs sent: accepted, filtered, rate limited, over quota, discarded by the SDK.
func (s *Server) stats(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	period := q.Get("period")
	hours := map[string]int{"24h": 24, "7d": 168, "30d": 720, "90d": 2160}[period]
	if hours == 0 {
		period, hours = "30d", 720
	}
	bucket := "day"
	if hours <= 24 {
		bucket = "hour"
	}
	category := q.Get("category")
	if category != "" && !usage.Categories[category] {
		writeError(w, http.StatusBadRequest, "unknown category")
		return
	}
	project := q.Get("project")
	if len(project) > 100 {
		writeError(w, http.StatusBadRequest, "invalid project")
		return
	}
	out := struct {
		Period     string     `json:"period"`
		Bucket     string     `json:"bucket"`
		Series     []StatsRow `json:"series"`
		Categories []StatsRow `json:"categories"`
		Projects   []StatsRow `json:"projects"`
	}{Period: period, Bucket: bucket, Series: []StatsRow{}, Categories: []StatsRow{}, Projects: []StatsRow{}}
	ctx := r.Context()
	err := s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		since := time.Now().UTC().Add(-time.Duration(hours) * time.Hour).Truncate(time.Hour)
		where := `s.hour >= $1 AND ($2 = '' OR s.category = $2) AND ($3 = '' OR p.slug = $3)`
		read := func(sql string, dst *[]StatsRow) error {
			rows, err := tx.Query(ctx, sql, since, category, project)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var x StatsRow
				if err := rows.Scan(&x.Key, &x.Outcome, &x.Count); err != nil {
					return err
				}
				*dst = append(*dst, x)
			}
			return rows.Err()
		}
		if err := read(`SELECT to_char(date_trunc('`+bucket+`', s.hour) AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), s.outcome, sum(s.count)::bigint
			FROM stats_hourly s JOIN projects p ON p.id = s.project_id WHERE `+where+` GROUP BY 1, 2 ORDER BY 1`, &out.Series); err != nil {
			return err
		}
		// categories ignore the category filter, so the picker shows them all
		if err := read(`SELECT s.category, s.outcome, sum(s.count)::bigint FROM stats_hourly s JOIN projects p ON p.id = s.project_id
			WHERE s.hour >= $1 AND ($2 = '' OR $2 <> '') AND ($3 = '' OR p.slug = $3) GROUP BY 1, 2 ORDER BY 1`, &out.Categories); err != nil {
			return err
		}
		return read(`SELECT p.slug, s.outcome, sum(s.count)::bigint FROM stats_hourly s JOIN projects p ON p.id = s.project_id
			WHERE `+where+` GROUP BY 1, 2 ORDER BY 1`, &out.Projects)
	})
	s.finish(w, r, err, out)
}
