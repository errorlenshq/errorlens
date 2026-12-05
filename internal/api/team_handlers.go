package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/errorlenshq/errorlens/internal/audit"
)

// Team groups members and the projects they work on. With team project access on (Settings → Security),
// members and viewers only see their teams' projects; row-level security enforces it.
type Team struct {
	ID       uuid.UUID    `json:"id"`
	Slug     string       `json:"slug"`
	Name     string       `json:"name"`
	Members  []TeamMember `json:"members"`
	Projects []string     `json:"projects"` // slugs
}

// TeamMember is a member of a team.
type TeamMember struct {
	ID    uuid.UUID `json:"id"`
	Email string    `json:"email"`
	Name  string    `json:"name"`
}

func (s *Server) listTeams(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	teams := []Team{}
	err := s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT t.id, t.slug, t.name,
			COALESCE((SELECT json_agg(json_build_object('id', u.id, 'email', u.email, 'name', u.name) ORDER BY u.email)
			          FROM team_members m JOIN users u ON u.id = m.user_id WHERE m.team_id = t.id), '[]'),
			COALESCE((SELECT array_agg(p.slug ORDER BY p.slug) FROM team_projects tp JOIN projects p ON p.id = tp.project_id
			          WHERE tp.team_id = t.id), '{}')
			FROM teams t ORDER BY t.name`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var t Team
			if err := rows.Scan(&t.ID, &t.Slug, &t.Name, &t.Members, &t.Projects); err != nil {
				return err
			}
			teams = append(teams, t)
		}
		return rows.Err()
	})
	s.finish(w, r, err, teams)
}

// saveTeam creates a team or replaces its name, members (user ids) and projects (slugs).
func (s *Server) saveTeam(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name     string      `json:"name"`
		Members  []uuid.UUID `json:"members"`
		Projects []string    `json:"projects"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Name) > 64 {
		writeError(w, http.StatusBadRequest, "a team needs a name of at most 64 characters")
		return
	}
	if len(req.Members) > 1000 || len(req.Projects) > 1000 {
		writeError(w, http.StatusBadRequest, "too many members or projects")
		return
	}
	ctx := r.Context()
	o, u := orgFrom(ctx), userFrom(ctx)
	id := uuid.New()
	if p := chi.URLParam(r, "teamID"); p != "" {
		var err error
		if id, err = uuid.Parse(p); err != nil {
			writeError(w, http.StatusNotFound, "team not found")
			return
		}
	}
	err := s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		if chi.URLParam(r, "teamID") == "" {
			slug := slugify(req.Name)
			if slug == "" {
				return &httpError{http.StatusBadRequest, "the team name needs letters or digits"}
			}
			if _, err := tx.Exec(ctx, `INSERT INTO teams (id, org_id, slug, name) VALUES ($1, app_org_id(), $2, $3)`, id, slug, req.Name); err != nil {
				return err
			}
		} else {
			tag, err := tx.Exec(ctx, `UPDATE teams SET name = $2 WHERE id = $1`, id, req.Name)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				return &httpError{http.StatusNotFound, "team not found"}
			}
		}
		if _, err := tx.Exec(ctx, `DELETE FROM team_members WHERE team_id = $1`, id); err != nil {
			return err
		}
		// Only members of this organization can join its teams.
		if _, err := tx.Exec(ctx, `INSERT INTO team_members (team_id, org_id, user_id)
			SELECT $1, app_org_id(), m.user_id FROM memberships m WHERE m.org_id = app_org_id() AND m.user_id = ANY($2)`,
			id, req.Members); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM team_projects WHERE team_id = $1`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO team_projects (team_id, org_id, project_id)
			SELECT $1, app_org_id(), p.id FROM projects p WHERE p.slug = ANY($2)`, id, req.Projects); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{OrgID: o.ID, ActorID: u.ID, Action: "team.save", Target: req.Name, IP: clientIP(r),
			Data: map[string]any{"members": len(req.Members), "projects": req.Projects}})
	})
	s.finish(w, r, err, map[string]any{"id": id})
}

func (s *Server) deleteTeam(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, err := uuid.Parse(chi.URLParam(r, "teamID"))
	if err != nil {
		writeError(w, http.StatusNotFound, "team not found")
		return
	}
	err = s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		var name string
		if err := tx.QueryRow(ctx, `DELETE FROM teams WHERE id = $1 RETURNING name`, id).Scan(&name); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return &httpError{http.StatusNotFound, "team not found"}
			}
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{OrgID: orgFrom(ctx).ID, ActorID: userFrom(ctx).ID, Action: "team.delete", Target: name, IP: clientIP(r)})
	})
	s.finish(w, r, err, nil)
}
