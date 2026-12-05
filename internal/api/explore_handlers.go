package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/errorlenshq/errorlens/internal/audit"
	"github.com/errorlenshq/errorlens/internal/explore"
)

// explore: POST /organizations/{org}/explore with an explore.Query — read-only, any member.
func (s *Server) explore(w http.ResponseWriter, r *http.Request) {
	var q explore.Query
	if !decodeJSON(w, r, &q) {
		return
	}
	if err := q.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var res explore.Result
	err := s.db.InScope(r.Context(), scope(r), func(tx pgx.Tx) error {
		// a heavy query must not hold the database for long
		if _, err := tx.Exec(r.Context(), `SET LOCAL statement_timeout = '20s'`); err != nil {
			return err
		}
		var err error
		res, err = q.Run(r.Context(), tx, time.Now().UTC())
		return err
	})
	if err != nil && strings.Contains(err.Error(), "statement timeout") {
		writeError(w, http.StatusUnprocessableEntity, "the query took too long: choose a shorter period or add filters")
		return
	}
	s.finish(w, r, err, res)
}

// Widget is one chart of a dashboard. Source "explore" runs Query; "metric" runs a custom-metric query.
type Widget struct {
	Title   string          `json:"title"`
	Display string          `json:"display"` // line | bar | table | number
	Source  string          `json:"source"`  // explore | metric
	Query   *explore.Query  `json:"query,omitempty"`
	Metric  json.RawMessage `json:"metric,omitempty"` // {name, agg, groupBy, project, period}
	Width   int             `json:"width"`            // 1 or 2 columns
}

// Dashboard as stored and returned.
type Dashboard struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Widgets   []Widget  `json:"widgets"`
	UpdatedAt time.Time `json:"updatedAt"`
}

func validateWidgets(ws []Widget) error {
	if len(ws) > 30 {
		return errors.New("a dashboard has at most 30 widgets")
	}
	for i := range ws {
		w := &ws[i]
		w.Title = strings.TrimSpace(w.Title)
		if len(w.Title) > 200 {
			return errors.New("widget title too long")
		}
		switch w.Display {
		case "line", "bar", "table", "number":
		case "":
			w.Display = "line"
		default:
			return errors.New("widget display must be line, bar, table or number")
		}
		if w.Width != 2 {
			w.Width = 1
		}
		switch w.Source {
		case "explore", "":
			w.Source = "explore"
			w.Metric = nil
			if w.Query == nil {
				return errors.New("widget needs a query")
			}
			if err := w.Query.Validate(); err != nil {
				return err
			}
		case "metric":
			w.Query = nil
			var m struct {
				Name, Agg, GroupBy, Project, Period string
			}
			if len(w.Metric) > 2000 || json.Unmarshal(w.Metric, &m) != nil || m.Name == "" || len(m.Name) > 150 {
				return errors.New("metric widget needs a metric name")
			}
		default:
			return errors.New("widget source must be explore or metric")
		}
	}
	return nil
}

func (s *Server) listDashboards(w http.ResponseWriter, r *http.Request) {
	out := []Dashboard{}
	err := s.db.InScope(r.Context(), scope(r), func(tx pgx.Tx) error {
		rows, err := tx.Query(r.Context(), `SELECT id, title, widgets, updated_at FROM dashboards ORDER BY lower(title) LIMIT 500`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var d Dashboard
			var id uuid.UUID
			if err := rows.Scan(&id, &d.Title, &d.Widgets, &d.UpdatedAt); err != nil {
				return err
			}
			d.ID = id.String()
			out = append(out, d)
		}
		return rows.Err()
	})
	s.finish(w, r, err, out)
}

func (s *Server) getDashboard(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "dashboardID"))
	if err != nil {
		writeError(w, http.StatusNotFound, "dashboard not found")
		return
	}
	d := Dashboard{ID: id.String()}
	err = s.db.InScope(r.Context(), scope(r), func(tx pgx.Tx) error {
		return tx.QueryRow(r.Context(), `SELECT title, widgets, updated_at FROM dashboards WHERE id = $1`, id).Scan(&d.Title, &d.Widgets, &d.UpdatedAt)
	})
	s.finish(w, r, err, d)
}

// saveDashboard: POST /dashboards or PUT /dashboards/{id} {"title", "widgets"} — members and up.
func (s *Server) saveDashboard(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Title   string   `json:"title"`
		Widgets []Widget `json:"widgets"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	req.Title = strings.TrimSpace(req.Title)
	if req.Title == "" || len(req.Title) > 200 {
		writeError(w, http.StatusBadRequest, "title is required")
		return
	}
	if req.Widgets == nil {
		req.Widgets = []Widget{}
	}
	if err := validateWidgets(req.Widgets); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx := r.Context()
	d := Dashboard{Title: req.Title, Widgets: req.Widgets, UpdatedAt: time.Now().UTC()}
	err := s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		if p := chi.URLParam(r, "dashboardID"); p != "" {
			id, err := uuid.Parse(p)
			if err != nil {
				return pgx.ErrNoRows
			}
			d.ID = id.String()
			tag, err := tx.Exec(ctx, `UPDATE dashboards SET title = $2, widgets = $3, updated_at = now() WHERE id = $1`, id, req.Title, req.Widgets)
			if err == nil && tag.RowsAffected() == 0 {
				err = pgx.ErrNoRows
			}
			return err
		}
		id := uuid.New()
		d.ID = id.String()
		var creator *uuid.UUID
		if u := userFrom(ctx); u != nil {
			creator = &u.ID
		}
		_, err := tx.Exec(ctx, `INSERT INTO dashboards (id, org_id, title, widgets, created_by) VALUES ($1, $2, $3, $4, $5)`,
			id, orgFrom(ctx).ID, req.Title, req.Widgets, creator)
		return err
	})
	s.finish(w, r, err, d)
}

func (s *Server) deleteDashboard(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "dashboardID"))
	if err != nil {
		writeError(w, http.StatusNotFound, "dashboard not found")
		return
	}
	ctx := r.Context()
	err = s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		var title string
		if err := tx.QueryRow(ctx, `DELETE FROM dashboards WHERE id = $1 RETURNING title`, id).Scan(&title); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{OrgID: orgFrom(ctx).ID, ActorID: userFrom(ctx).ID, Action: "dashboard.delete", Target: title, IP: clientIP(r)})
	})
	s.finish(w, r, err, nil)
}
