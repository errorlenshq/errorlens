package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/errorlenshq/errorlens/internal/audit"
	"github.com/errorlenshq/errorlens/internal/rules"
)

type projectRules struct {
	Ownership string `json:"ownership"`
	Grouping  string `json:"grouping"`
}

// getProjectRules: GET /projects/{project}/rules.
func (s *Server) getProjectRules(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var out projectRules
	err := s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT ownership_rules, grouping_rules FROM projects WHERE slug = $1`,
			chi.URLParam(r, "project")).Scan(&out.Ownership, &out.Grouping)
	})
	s.finish(w, r, err, out)
}

// updateProjectRules: PUT /projects/{project}/rules {"ownership": "...", "grouping": "..."}. Both are checked
// before anything is saved; every owner must be a member of the organization.
func (s *Server) updateProjectRules(w http.ResponseWriter, r *http.Request) {
	var req projectRules
	if !decodeJSON(w, r, &req) {
		return
	}
	req.Ownership, req.Grouping = strings.TrimSpace(req.Ownership), strings.TrimSpace(req.Grouping)
	own, err := rules.ParseOwnership(req.Ownership)
	if err != nil {
		writeError(w, http.StatusBadRequest, "ownership rules, "+err.Error())
		return
	}
	if _, err := rules.ParseGrouping(req.Grouping); err != nil {
		writeError(w, http.StatusBadRequest, "grouping rules, "+err.Error())
		return
	}
	ctx := r.Context()
	org := orgFrom(ctx)
	err = s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		if owners := own.AllOwners(); len(owners) > 0 {
			rows, err := tx.Query(ctx, `SELECT o FROM unnest($1::text[]) o WHERE NOT EXISTS (
				SELECT 1 FROM memberships m JOIN users u ON u.id = m.user_id WHERE m.org_id = $2 AND lower(u.email) = o)`, owners, org.ID)
			if err != nil {
				return err
			}
			missing, err := pgx.CollectRows(rows, pgx.RowTo[string])
			if err != nil {
				return err
			}
			if len(missing) > 0 {
				return &httpError{http.StatusBadRequest, "ownership rules: not members of this organization: " + strings.Join(missing, ", ")}
			}
		}
		var id string
		if err := tx.QueryRow(ctx, `UPDATE projects SET ownership_rules = $2, grouping_rules = $3 WHERE slug = $1 RETURNING id::text`,
			chi.URLParam(r, "project"), req.Ownership, req.Grouping).Scan(&id); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{OrgID: org.ID, ActorID: userFrom(ctx).ID, Action: "project.rules", Target: id, IP: clientIP(r)})
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	s.finish(w, r, err, req)
}
