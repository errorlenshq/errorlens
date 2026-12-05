package api

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/errorlenshq/errorlens/internal/audit"
)

// SLO is a service level objective over a project's transactions, with its error budget.
//
//   - availability: the share of transactions that didn't fail (status ok, cancelled or unknown)
//   - latency: the share of transactions that took at most threshold_ms
type SLO struct {
	ID          uuid.UUID `json:"id"`
	Project     string    `json:"project"`
	Name        string    `json:"name"`
	Kind        string    `json:"kind"`
	Target      float64   `json:"target"` // percent, e.g. 99.9
	WindowDays  int       `json:"windowDays"`
	ThresholdMS float64   `json:"thresholdMs"`
	Transaction string    `json:"transaction"`

	// Computed over the window:
	Total           int64    `json:"total"`
	Good            int64    `json:"good"`
	SLI             *float64 `json:"sli"`             // percent good; nil without traffic
	BudgetRemaining *float64 `json:"budgetRemaining"` // percent of the error budget left (negative: overspent)
	BurnRate1h      *float64 `json:"burnRate1h"`      // how fast the budget burns now; 1 = exactly on budget
	BurnRate24h     *float64 `json:"burnRate24h"`
}

func sloGood(kind string) string {
	if kind == "latency" {
		return "t.duration_ms <= s.threshold_ms"
	}
	return "t.status IN ('ok', 'cancelled', 'unknown')"
}

func (s *Server) listSLOs(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	out := []SLO{}
	err := s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL statement_timeout = '20s'`); err != nil {
			return err
		}
		for _, kind := range []string{"availability", "latency"} {
			good := sloGood(kind)
			rows, err := tx.Query(ctx, `
				SELECT s.id, p.slug, s.name, s.kind, s.target, s.window_days, s.threshold_ms, s.transaction,
				       count(t.*), count(t.*) FILTER (WHERE `+good+`),
				       count(t.*) FILTER (WHERE t.start_ts > now() - interval '1 hour'),
				       count(t.*) FILTER (WHERE t.start_ts > now() - interval '1 hour' AND `+good+`),
				       count(t.*) FILTER (WHERE t.start_ts > now() - interval '24 hours'),
				       count(t.*) FILTER (WHERE t.start_ts > now() - interval '24 hours' AND `+good+`)
				FROM slos s JOIN projects p ON p.id = s.project_id
				LEFT JOIN transactions t ON t.project_id = s.project_id AND t.start_ts > now() - make_interval(days => s.window_days)
				     AND (s.transaction = '' OR t.name = s.transaction)
				WHERE s.kind = $1
				GROUP BY s.id, p.slug`, kind)
			if err != nil {
				return err
			}
			for rows.Next() {
				var o SLO
				var h, hGood, d, dGood int64
				if err := rows.Scan(&o.ID, &o.Project, &o.Name, &o.Kind, &o.Target, &o.WindowDays, &o.ThresholdMS, &o.Transaction,
					&o.Total, &o.Good, &h, &hGood, &d, &dGood); err != nil {
					rows.Close()
					return err
				}
				allowed := 1 - o.Target/100 // the error budget, as a share of traffic
				if o.Total > 0 {
					sli := 100 * float64(o.Good) / float64(o.Total)
					bad := float64(o.Total-o.Good) / float64(o.Total)
					rem := 100 * (1 - bad/allowed)
					o.SLI, o.BudgetRemaining = &sli, &rem
				}
				burn := func(total, good int64) *float64 {
					if total == 0 {
						return nil
					}
					b := (float64(total-good) / float64(total)) / allowed
					return &b
				}
				o.BurnRate1h, o.BurnRate24h = burn(h, hGood), burn(d, dGood)
				out = append(out, o)
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
		}
		return nil
	})
	s.finish(w, r, err, out)
}

func (s *Server) saveSLO(w http.ResponseWriter, r *http.Request) {
	var req SLO
	if !decodeJSON(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	switch {
	case req.Name == "" || len(req.Name) > 100:
		writeError(w, http.StatusBadRequest, "a name of at most 100 characters is required")
		return
	case req.Kind != "availability" && req.Kind != "latency":
		writeError(w, http.StatusBadRequest, "kind must be availability or latency")
		return
	case req.Target <= 0 || req.Target >= 100:
		writeError(w, http.StatusBadRequest, "the target must be between 0 and 100 percent, e.g. 99.9")
		return
	case req.WindowDays != 7 && req.WindowDays != 14 && req.WindowDays != 28 && req.WindowDays != 30 && req.WindowDays != 90:
		writeError(w, http.StatusBadRequest, "the window must be 7, 14, 28, 30 or 90 days")
		return
	case req.Kind == "latency" && (req.ThresholdMS <= 0 || req.ThresholdMS > 3_600_000):
		writeError(w, http.StatusBadRequest, "a latency objective needs a threshold in milliseconds")
		return
	case len(req.Transaction) > 200:
		writeError(w, http.StatusBadRequest, "transaction name too long")
		return
	}
	ctx := r.Context()
	id := uuid.New()
	editing := chi.URLParam(r, "sloID") != ""
	if editing {
		var err error
		if id, err = uuid.Parse(chi.URLParam(r, "sloID")); err != nil {
			writeError(w, http.StatusNotFound, "SLO not found")
			return
		}
	}
	err := s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		pid, err := projectIDBySlug(ctx, tx, req.Project)
		if err != nil {
			return err
		}
		if editing {
			tag, err := tx.Exec(ctx, `UPDATE slos SET project_id = $2, name = $3, kind = $4, target = $5, window_days = $6, threshold_ms = $7,
				transaction = $8 WHERE id = $1`, id, pid, req.Name, req.Kind, req.Target, req.WindowDays, req.ThresholdMS, req.Transaction)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				return &httpError{http.StatusNotFound, "SLO not found"}
			}
		} else if _, err := tx.Exec(ctx, `INSERT INTO slos (id, org_id, project_id, name, kind, target, window_days, threshold_ms, transaction)
			VALUES ($1, app_org_id(), $2, $3, $4, $5, $6, $7, $8)`, id, pid, req.Name, req.Kind, req.Target, req.WindowDays, req.ThresholdMS, req.Transaction); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{OrgID: orgFrom(ctx).ID, ActorID: userFrom(ctx).ID, Action: "slo.save", Target: req.Name, IP: clientIP(r)})
	})
	s.finish(w, r, err, map[string]any{"id": id})
}

func (s *Server) deleteSLO(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, err := uuid.Parse(chi.URLParam(r, "sloID"))
	if err != nil {
		writeError(w, http.StatusNotFound, "SLO not found")
		return
	}
	err = s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		var name string
		if err := tx.QueryRow(ctx, `DELETE FROM slos WHERE id = $1 RETURNING name`, id).Scan(&name); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{OrgID: orgFrom(ctx).ID, ActorID: userFrom(ctx).ID, Action: "slo.delete", Target: name, IP: clientIP(r)})
	})
	s.finish(w, r, err, nil)
}
