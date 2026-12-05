package api

import (
	"errors"
	"html/template"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/errorlenshq/errorlens/internal/audit"
)

// Public status pages: chosen uptime monitors with their current state and 90 days of daily uptime.
// Only monitor names are shown; the URLs being checked stay private.

var statusSlugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,47}$`)

// StatusPage as configured by an admin.
type StatusPage struct {
	ID         uuid.UUID   `json:"id"`
	Slug       string      `json:"slug"`
	Title      string      `json:"title"`
	MonitorIDs []uuid.UUID `json:"monitorIds"`
	Published  bool        `json:"published"`
	URL        string      `json:"url"`
}

func (s *Server) listStatusPages(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	out := []StatusPage{}
	err := s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, slug, title, monitor_ids, published FROM status_pages ORDER BY title`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var p StatusPage
			if err := rows.Scan(&p.ID, &p.Slug, &p.Title, &p.MonitorIDs, &p.Published); err != nil {
				return err
			}
			p.URL = s.cfg.PublicURL.String() + "/status/" + p.Slug
			out = append(out, p)
		}
		return rows.Err()
	})
	s.finish(w, r, err, out)
}

func (s *Server) saveStatusPage(w http.ResponseWriter, r *http.Request) {
	var req StatusPage
	if !decodeJSON(w, r, &req) {
		return
	}
	req.Title = strings.TrimSpace(req.Title)
	req.Slug = strings.ToLower(strings.TrimSpace(req.Slug))
	if req.Title == "" || len(req.Title) > 100 {
		writeError(w, http.StatusBadRequest, "a title of at most 100 characters is required")
		return
	}
	if !statusSlugRe.MatchString(req.Slug) {
		writeError(w, http.StatusBadRequest, "the address must be 2-48 lowercase letters, digits or dashes")
		return
	}
	if len(req.MonitorIDs) == 0 || len(req.MonitorIDs) > 50 {
		writeError(w, http.StatusBadRequest, "choose between 1 and 50 uptime monitors")
		return
	}
	ctx := r.Context()
	id := uuid.New()
	editing := chi.URLParam(r, "pageID") != ""
	if editing {
		var err error
		if id, err = uuid.Parse(chi.URLParam(r, "pageID")); err != nil {
			writeError(w, http.StatusNotFound, "status page not found")
			return
		}
	}
	err := s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		var n int
		// Only this organization's uptime monitors (row-level security hides the rest).
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM monitors WHERE id = ANY($1) AND kind = 'uptime'`, req.MonitorIDs).Scan(&n); err != nil {
			return err
		}
		if n != len(req.MonitorIDs) {
			return &httpError{http.StatusBadRequest, "unknown uptime monitor"}
		}
		var err error
		if editing {
			var tag interface{ RowsAffected() int64 }
			tag, err = tx.Exec(ctx, `UPDATE status_pages SET slug = $2, title = $3, monitor_ids = $4, published = $5 WHERE id = $1`,
				id, req.Slug, req.Title, req.MonitorIDs, req.Published)
			if err == nil && tag.RowsAffected() == 0 {
				return &httpError{http.StatusNotFound, "status page not found"}
			}
		} else {
			_, err = tx.Exec(ctx, `INSERT INTO status_pages (id, org_id, slug, title, monitor_ids, published) VALUES ($1, app_org_id(), $2, $3, $4, $5)`,
				id, req.Slug, req.Title, req.MonitorIDs, req.Published)
		}
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{OrgID: orgFrom(ctx).ID, ActorID: userFrom(ctx).ID, Action: "status_page.save", Target: req.Slug, IP: clientIP(r)})
	})
	s.statusCache.Delete(req.Slug)
	s.finish(w, r, err, map[string]any{"id": id})
}

func (s *Server) deleteStatusPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, err := uuid.Parse(chi.URLParam(r, "pageID"))
	if err != nil {
		writeError(w, http.StatusNotFound, "status page not found")
		return
	}
	err = s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		var slug string
		if err := tx.QueryRow(ctx, `DELETE FROM status_pages WHERE id = $1 RETURNING slug`, id).Scan(&slug); err != nil {
			return err
		}
		s.statusCache.Delete(slug)
		return audit.Record(ctx, tx, audit.Entry{OrgID: orgFrom(ctx).ID, ActorID: userFrom(ctx).ID, Action: "status_page.delete", Target: slug, IP: clientIP(r)})
	})
	s.finish(w, r, err, nil)
}

type statusDay struct {
	Day    time.Time
	Uptime float64 // percent; -1 = no checks
}

type statusMonitor struct {
	Name   string
	Status string // operational | down | unknown
	Uptime float64
	Days   []statusDay
}

type statusView struct {
	Title    string
	Overall  string
	Monitors []statusMonitor
	Updated  time.Time
}

type statusCacheEntry struct {
	v   *statusView
	exp time.Time
}

func (s *Server) loadStatus(r *http.Request, slug string) (*statusView, error) {
	if c, ok := s.statusCache.Load(slug); ok && time.Now().Before(c.(statusCacheEntry).exp) {
		return c.(statusCacheEntry).v, nil
	}
	ctx := r.Context()
	v := &statusView{Updated: time.Now().UTC()}
	err := s.db.System(ctx, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT sp.title FROM status_pages sp JOIN organizations o ON o.id = sp.org_id
			WHERE sp.slug = $1 AND sp.published AND o.deleted_at IS NULL`, slug).Scan(&v.Title); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `
			SELECT m.name, m.status, d.day::timestamptz,
			       COALESCE(100.0 * count(c.id) FILTER (WHERE c.status = 'ok') / NULLIF(count(c.id), 0), -1)
			FROM status_pages sp
			JOIN LATERAL unnest(sp.monitor_ids) WITH ORDINALITY AS u(id, n) ON true
			JOIN monitors m ON m.id = u.id AND m.org_id = sp.org_id AND m.kind = 'uptime'
			CROSS JOIN generate_series(current_date - 89, current_date, interval '1 day') AS d(day)
			LEFT JOIN monitor_checkins c ON c.monitor_id = m.id AND c.started_at >= d.day AND c.started_at < d.day + interval '1 day'
			WHERE sp.slug = $1
			GROUP BY u.n, m.id, m.name, m.status, d.day ORDER BY u.n, d.day`, slug)
		if err != nil {
			return err
		}
		defer rows.Close()
		var cur *statusMonitor
		var lastName string
		for rows.Next() {
			var name, status string
			var d statusDay
			if err := rows.Scan(&name, &status, &d.Day, &d.Uptime); err != nil {
				return err
			}
			if cur == nil || name != lastName || len(cur.Days) == 90 {
				st := "unknown"
				switch status {
				case "ok":
					st = "operational"
				case "error", "timeout", "missed":
					st = "down"
				}
				v.Monitors = append(v.Monitors, statusMonitor{Name: name, Status: st})
				cur, lastName = &v.Monitors[len(v.Monitors)-1], name
			}
			cur.Days = append(cur.Days, d)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	v.Overall = "All systems operational"
	for i := range v.Monitors {
		m := &v.Monitors[i]
		var sum float64
		var n int
		for _, d := range m.Days {
			if d.Uptime >= 0 {
				sum += d.Uptime
				n++
			}
		}
		m.Uptime = -1
		if n > 0 {
			m.Uptime = sum / float64(n)
		}
		if m.Status == "down" {
			v.Overall = "Some systems are down"
		}
	}
	s.statusCache.Store(slug, statusCacheEntry{v: v, exp: time.Now().Add(time.Minute)})
	return v, nil
}

var statusTmpl = template.Must(template.New("status").Funcs(template.FuncMap{
	"pct": func(f float64) string {
		if f < 0 {
			return "no data"
		}
		return strconv.FormatFloat(f, 'f', 2, 64) + "%"
	},
	"color": func(f float64) string {
		switch {
		case f < 0:
			return "#d4d4d8"
		case f >= 99.9:
			return "#22c55e"
		case f >= 99:
			return "#84cc16"
		case f >= 95:
			return "#f59e0b"
		}
		return "#ef4444"
	},
}).Parse(`<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>{{.Title}} status</title><meta name="robots" content="noindex">
<style>body{font:15px/1.5 system-ui,sans-serif;max-width:760px;margin:40px auto;padding:0 16px;color:#18181b}
h1{font-size:24px}.overall{padding:14px 18px;border-radius:8px;color:#fff;background:#16a34a;font-weight:600}.overall.down{background:#dc2626}
.m{margin:28px 0}.row{display:flex;justify-content:space-between}.bars{display:flex;gap:2px;margin-top:6px}.bars span{flex:1;height:28px;border-radius:2px}
.st{font-size:13px}.st.operational{color:#16a34a}.st.down{color:#dc2626}.st.unknown{color:#71717a}.muted{color:#71717a;font-size:13px}
@media (prefers-color-scheme:dark){body{background:#18181b;color:#f4f4f5}}</style></head><body>
<h1>{{.Title}}</h1><div class="overall{{if ne .Overall "All systems operational"}} down{{end}}">{{.Overall}}</div>
{{range .Monitors}}<div class="m"><div class="row"><strong>{{.Name}}</strong><span class="st {{.Status}}">{{.Status}}</span></div>
<div class="bars">{{range .Days}}<span title="{{.Day.Format "Jan 2"}}: {{pct .Uptime}}" style="background:{{color .Uptime}}"></span>{{end}}</div>
<div class="row muted"><span>90 days ago</span><span>{{pct .Uptime}} uptime</span><span>today</span></div></div>{{end}}
<p class="muted">Updated {{.Updated.Format "2006-01-02 15:04 UTC"}}.</p></body></html>`))

func (s *Server) publicStatusPage(w http.ResponseWriter, r *http.Request) {
	slug := strings.TrimSuffix(chi.URLParam(r, "slug"), ".json")
	if !statusSlugRe.MatchString(slug) {
		http.NotFound(w, r)
		return
	}
	v, err := s.loadStatus(r, slug)
	if errors.Is(err, pgx.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=60")
	if strings.HasSuffix(chi.URLParam(r, "slug"), ".json") {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		type day struct {
			Day    string   `json:"day"`
			Uptime *float64 `json:"uptime"`
		}
		type mon struct {
			Name   string   `json:"name"`
			Status string   `json:"status"`
			Uptime *float64 `json:"uptime"`
			Days   []day    `json:"days"`
		}
		opt := func(f float64) *float64 {
			if f < 0 {
				return nil
			}
			return &f
		}
		out := struct {
			Title    string `json:"title"`
			Overall  string `json:"overall"`
			Monitors []mon  `json:"monitors"`
		}{Title: v.Title, Overall: v.Overall, Monitors: []mon{}}
		for _, m := range v.Monitors {
			mm := mon{Name: m.Name, Status: m.Status, Uptime: opt(m.Uptime)}
			for _, d := range m.Days {
				mm.Days = append(mm.Days, day{d.Day.Format("2006-01-02"), opt(d.Uptime)})
			}
			out.Monitors = append(out.Monitors, mm)
		}
		writeJSON(w, http.StatusOK, out)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	statusTmpl.Execute(w, v)
}
