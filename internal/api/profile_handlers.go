package api

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/errorlenshq/errorlens/internal/profiles"
)

// Profiles: sampled call stacks of transactions, as flame graphs, and the functions that take the most time.

// ProfileRow is one profile in a list.
type ProfileRow struct {
	ID            string    `json:"id"`
	Project       string    `json:"project"`
	TransactionID string    `json:"transactionId"`
	Transaction   string    `json:"transaction"`
	TraceID       string    `json:"traceId"`
	Start         time.Time `json:"start"`
	DurationMs    float64   `json:"durationMs"`
	Samples       int       `json:"samples"`
	Platform      string    `json:"platform"`
	Release       string    `json:"release"`
	Environment   string    `json:"environment"`
}

const profileColumns = `x.id, p.slug, x.transaction_id, x.transaction_name, x.trace_id, x.started_at, x.duration_ms, x.samples, x.platform,
	x.release, x.environment`

func scanProfile(row pgx.Row, extra ...any) (ProfileRow, error) {
	var x ProfileRow
	var id uuid.UUID
	var tx *uuid.UUID
	err := row.Scan(append([]any{&id, &x.Project, &tx, &x.Transaction, &x.TraceID, &x.Start, &x.DurationMs, &x.Samples, &x.Platform,
		&x.Release, &x.Environment}, extra...)...)
	x.ID = hexID(id)
	if tx != nil {
		x.TransactionID = hexID(*tx)
	}
	return x, err
}

func hexID(id uuid.UUID) string { return strings.ReplaceAll(id.String(), "-", "") }

func periodDays(r *http.Request, def int) int {
	d := map[string]int{"24h": 1, "7d": 7, "14d": 14, "30d": 30, "90d": 90}[r.URL.Query().Get("period")]
	if d == 0 {
		return def
	}
	return d
}

// listProfiles: GET /organizations/{org}/profiles?transaction=name &project=slug &period=7d
func (s *Server) listProfiles(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	name, project := q.Get("transaction"), q.Get("project")
	if len(name) > 200 || len(project) > 100 {
		writeError(w, http.StatusBadRequest, "invalid filter")
		return
	}
	out := []ProfileRow{}
	err := s.db.InScope(r.Context(), scope(r), func(tx pgx.Tx) error {
		rows, err := tx.Query(r.Context(), `SELECT `+profileColumns+` FROM profiles x JOIN projects p ON p.id = x.project_id
			WHERE x.started_at >= now() - make_interval(days => $1) AND ($2 = '' OR x.transaction_name = $2) AND ($3 = '' OR p.slug = $3)
			ORDER BY x.started_at DESC LIMIT 100`, periodDays(r, 7), name, project)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			x, err := scanProfile(rows)
			if err != nil {
				return err
			}
			out = append(out, x)
		}
		return rows.Err()
	})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// getProfile: GET /organizations/{org}/profiles/{profileID} — the profile with its flame graph.
func (s *Server) getProfile(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "profileID"))
	if err != nil {
		writeError(w, http.StatusNotFound, "profile not found")
		return
	}
	ctx := r.Context()
	var row ProfileRow
	var tree *profiles.Node
	err = s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		var sealed bool
		var data []byte
		row, err = scanProfile(tx.QueryRow(ctx, `SELECT `+profileColumns+`, x.sealed, x.data FROM profiles x JOIN projects p ON p.id = x.project_id
			WHERE x.id = $1`, id), &sealed, &data)
		if err != nil {
			return err
		}
		if sealed {
			if s.keyring == nil {
				return errors.New("profile is encrypted but ERRORLENS_ENCRYPTION_KEY is not set")
			}
			if data, err = s.keyring.Open(ctx, orgFrom(ctx).ID, data, id[:]); err != nil {
				return err
			}
		}
		p, err := profiles.Decode(data)
		if err != nil {
			return err
		}
		tree = p.Tree()
		return nil
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "profile not found")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"profile": row, "tree": tree})
}

// ProfileFunction is a function's time across profiles.
type ProfileFunction struct {
	Function     string  `json:"function"`
	Package      string  `json:"package"`
	InApp        bool    `json:"inApp"`
	SelfMs       float64 `json:"selfMs"`
	TotalMs      float64 `json:"totalMs"`
	Profiles     int64   `json:"profiles"`
	AvgSelfMs    float64 `json:"avgSelfMs"`
	WorstProfile string  `json:"worstProfile"`
	Transactions int64   `json:"transactions"`
}

// profileFunctions: GET /organizations/{org}/profiles/functions?transaction=name &project=slug &period=7d &inApp=1
// The functions with the most time of their own, over all profiles of the period.
func (s *Server) profileFunctions(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	name, project := q.Get("transaction"), q.Get("project")
	if len(name) > 200 || len(project) > 100 {
		writeError(w, http.StatusBadRequest, "invalid filter")
		return
	}
	out := []ProfileFunction{}
	err := s.db.InScope(r.Context(), scope(r), func(tx pgx.Tx) error {
		rows, err := tx.Query(r.Context(), `
			SELECT f.function, f.package, bool_or(f.in_app), sum(f.self_ms), sum(f.total_ms), sum(f.profiles)::bigint,
				(array_agg(f.worst_profile ORDER BY f.worst_ms DESC))[1], count(DISTINCT f.transaction)
			FROM profile_functions_daily f JOIN projects p ON p.id = f.project_id
			WHERE f.day >= (now() - make_interval(days => $1))::date AND ($2 = '' OR f.transaction = $2) AND ($3 = '' OR p.slug = $3)
			  AND (NOT $4 OR f.in_app)
			GROUP BY 1, 2 ORDER BY 4 DESC LIMIT 100`, periodDays(r, 7), name, project, q.Get("inApp") == "1")
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var f ProfileFunction
			var worst *uuid.UUID
			if err := rows.Scan(&f.Function, &f.Package, &f.InApp, &f.SelfMs, &f.TotalMs, &f.Profiles, &worst, &f.Transactions); err != nil {
				return err
			}
			if f.Profiles > 0 {
				f.AvgSelfMs = f.SelfMs / float64(f.Profiles)
			}
			if worst != nil {
				f.WorstProfile = hexID(*worst)
			}
			out = append(out, f)
		}
		return rows.Err()
	})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}
