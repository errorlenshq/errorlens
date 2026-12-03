package api

import (
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
)

// Release health: crash-free sessions and users, and adoption, from the sessions SDKs report.

// crashFree returns the share (0–100) of n that did not crash, or nil when there is nothing to measure.
func crashFree(n, crashed int64) *float64 {
	if n <= 0 {
		return nil
	}
	v := 100 * (1 - float64(min(crashed, n))/float64(n))
	return &v
}

func share(part, whole int64) *float64 {
	if whole <= 0 {
		return nil
	}
	v := 100 * float64(min(part, whole)) / float64(whole)
	return &v
}

// HealthTotals sums a release's sessions and users.
type HealthTotals struct {
	Sessions          int64    `json:"sessions"`
	Errored           int64    `json:"errored"`
	Crashed           int64    `json:"crashed"`
	Abnormal          int64    `json:"abnormal"`
	Users             int64    `json:"users"`
	CrashedUsers      int64    `json:"crashedUsers"`
	CrashFreeSessions *float64 `json:"crashFreeSessions"`
	CrashFreeUsers    *float64 `json:"crashFreeUsers"`
	// Adoption is the release's share of the project's sessions in the last 24 hours.
	Adoption *float64 `json:"adoption"`
}

func (t *HealthTotals) rates(sessions24h, project24h int64) {
	t.CrashFreeSessions = crashFree(t.Sessions, t.Crashed)
	t.CrashFreeUsers = crashFree(t.Users, t.CrashedUsers)
	t.Adoption = share(sessions24h, project24h)
}

// HealthPoint is one hour or day of a release's sessions.
type HealthPoint struct {
	Time     time.Time `json:"t"`
	Sessions int64     `json:"sessions"`
	Errored  int64     `json:"errored"`
	Crashed  int64     `json:"crashed"`
}

// HealthEnv is a release's health in one environment.
type HealthEnv struct {
	Environment       string   `json:"environment"`
	Sessions          int64    `json:"sessions"`
	Crashed           int64    `json:"crashed"`
	CrashFreeSessions *float64 `json:"crashFreeSessions"`
}

// ReleaseHealth is the release page's health section.
type ReleaseHealth struct {
	Release      string        `json:"release"`
	Project      string        `json:"project"`
	Period       string        `json:"period"`
	Totals       HealthTotals  `json:"totals"`
	Series       []HealthPoint `json:"series"`
	Environments []HealthEnv   `json:"environments"`
	NewIssues    int64         `json:"newIssues"`
	FirstEvent   *time.Time    `json:"firstEvent"`
	LastEvent    *time.Time    `json:"lastEvent"`
	CreatedAt    time.Time     `json:"createdAt"`
}

// releaseHealth: GET /organizations/{org}/release-health?project=slug &release=v &period=24h|7d|14d|30d|90d
// &environment=name. Totals cover the period; adoption always covers the last 24 hours.
func (s *Server) releaseHealth(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	project, release, env := q.Get("project"), q.Get("release"), q.Get("environment")
	if project == "" || release == "" || len(release) > 250 || len(env) > 64 {
		writeError(w, http.StatusBadRequest, "project and release are required")
		return
	}
	period := q.Get("period")
	days := map[string]int{"24h": 1, "7d": 7, "14d": 14, "30d": 30, "90d": 90}
	if _, ok := days[period]; !ok {
		period = "14d"
	}
	now := time.Now().UTC()
	since := now.Add(-time.Duration(days[period]) * 24 * time.Hour).Truncate(time.Hour)
	step, stepDur := "hour", time.Hour
	if days[period] > 1 {
		step, stepDur = "day", 24*time.Hour
	}
	out := ReleaseHealth{Release: release, Project: project, Period: period, Series: []HealthPoint{}, Environments: []HealthEnv{}}
	ctx := r.Context()
	err := s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT rl.first_event, rl.last_event, rl.created_at,
				(SELECT count(*) FROM issues i WHERE i.project_id = rl.project_id AND i.first_release = rl.version)
			FROM releases rl JOIN projects p ON p.id = rl.project_id WHERE p.slug = $1 AND rl.version = $2`,
			project, release).Scan(&out.FirstEvent, &out.LastEvent, &out.CreatedAt, &out.NewIssues)
		if err != nil {
			return err // pgx.ErrNoRows: 404
		}
		// the release's sessions in the period, and both its and the project's last 24 hours (adoption)
		var s24, p24 int64
		if err := tx.QueryRow(ctx, `
			SELECT COALESCE(sum(rs.started) FILTER (WHERE rs.release = $2 AND rs.hour >= $3), 0),
			       COALESCE(sum(rs.errored) FILTER (WHERE rs.release = $2 AND rs.hour >= $3), 0),
			       COALESCE(sum(rs.crashed) FILTER (WHERE rs.release = $2 AND rs.hour >= $3), 0),
			       COALESCE(sum(rs.abnormal) FILTER (WHERE rs.release = $2 AND rs.hour >= $3), 0),
			       COALESCE(sum(rs.started) FILTER (WHERE rs.release = $2 AND rs.hour >= $5), 0),
			       COALESCE(sum(rs.started) FILTER (WHERE rs.hour >= $5), 0)
			FROM release_sessions rs JOIN projects p ON p.id = rs.project_id
			WHERE p.slug = $1 AND rs.hour >= LEAST($3, $5) AND ($4 = '' OR rs.environment = $4)`,
			project, release, since, env, now.Add(-24*time.Hour)).Scan(
			&out.Totals.Sessions, &out.Totals.Errored, &out.Totals.Crashed, &out.Totals.Abnormal, &s24, &p24); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `
			SELECT count(DISTINCT ru.user_hash), count(DISTINCT ru.user_hash) FILTER (WHERE ru.crashed)
			FROM release_users ru JOIN projects p ON p.id = ru.project_id
			WHERE p.slug = $1 AND ru.release = $2 AND ru.last_seen >= $3 AND ($4 = '' OR ru.environment = $4)`,
			project, release, since, env).Scan(&out.Totals.Users, &out.Totals.CrashedUsers); err != nil {
			return err
		}
		out.Totals.rates(s24, p24)

		rows, err := tx.Query(ctx, `
			SELECT date_trunc('`+step+`', rs.hour AT TIME ZONE 'UTC') AT TIME ZONE 'UTC', sum(rs.started), sum(rs.errored), sum(rs.crashed)
			FROM release_sessions rs JOIN projects p ON p.id = rs.project_id
			WHERE p.slug = $1 AND rs.release = $2 AND rs.hour >= $3 AND ($4 = '' OR rs.environment = $4)
			GROUP BY 1 ORDER BY 1`, project, release, since, env)
		if err != nil {
			return err
		}
		pts, err := pgx.CollectRows(rows, pgx.RowToStructByPos[HealthPoint])
		if err != nil {
			return err
		}
		out.Series = fillSeries(pts, since, now, stepDur)
		rows, err = tx.Query(ctx, `
			SELECT rs.environment, sum(rs.started), sum(rs.crashed)
			FROM release_sessions rs JOIN projects p ON p.id = rs.project_id
			WHERE p.slug = $1 AND rs.release = $2 AND rs.hour >= $3
			GROUP BY 1 ORDER BY 2 DESC LIMIT 20`, project, release, since)
		if err != nil {
			return err
		}
		out.Environments, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (HealthEnv, error) {
			var e HealthEnv
			err := row.Scan(&e.Environment, &e.Sessions, &e.Crashed)
			e.CrashFreeSessions = crashFree(e.Sessions, e.Crashed)
			return e, err
		})
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "release not found")
		return
	}
	if out.Environments == nil {
		out.Environments = []HealthEnv{}
	}
	s.finish(w, r, err, out)
}

// fillSeries adds the empty hours or days a chart needs between since and now.
func fillSeries(pts []HealthPoint, since, now time.Time, step time.Duration) []HealthPoint {
	have := map[int64]HealthPoint{}
	for _, p := range pts {
		have[p.Time.Unix()] = p
	}
	out := []HealthPoint{}
	start := since.Truncate(step)
	if step == 24*time.Hour {
		start = time.Date(since.Year(), since.Month(), since.Day(), 0, 0, 0, 0, time.UTC)
	}
	for t := start; !t.After(now); t = t.Add(step) {
		if p, ok := have[t.Unix()]; ok {
			p.Time = t
			out = append(out, p)
		} else {
			out = append(out, HealthPoint{Time: t})
		}
	}
	return out
}
