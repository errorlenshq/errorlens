package api

import (
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// SavedSearch is a named issue search: personal (only its owner sees it) or shared with the organization.
type SavedSearch struct {
	ID        uuid.UUID `json:"id"`
	Name      string    `json:"name"`
	Query     string    `json:"query"`
	Sort      string    `json:"sort"`
	Shared    bool      `json:"shared"`
	Mine      bool      `json:"mine"`
	CreatedAt time.Time `json:"createdAt"`
}

const maxSavedSearches = 50 // per person, plus as many shared ones

var issueSorts = map[string]bool{"last_seen": true, "first_seen": true, "count": true, "users": true, "priority": true}

// listSavedSearches: the caller's own searches and the organization's shared ones.
func (s *Server) listSavedSearches(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	me := userFrom(ctx).ID
	out := []SavedSearch{}
	err := s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, name, query, sort, user_id IS NULL, user_id IS NOT DISTINCT FROM $1, created_at
			FROM saved_searches WHERE user_id IS NULL OR user_id = $1
			ORDER BY user_id IS NULL, lower(name)`, me)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, pgx.RowToStructByPos[SavedSearch])
		return err
	})
	s.finish(w, r, err, out)
}

// createSavedSearch: anyone can save a search for themselves; admins and owners can share one.
func (s *Server) createSavedSearch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name   string `json:"name"`
		Query  string `json:"query"`
		Sort   string `json:"sort"`
		Shared bool   `json:"shared"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	ctx := r.Context()
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || utf8.RuneCountInString(req.Name) > 80 {
		writeError(w, http.StatusBadRequest, "name must be 1 to 80 characters")
		return
	}
	if req.Sort == "" {
		req.Sort = "last_seen"
	}
	if !issueSorts[req.Sort] {
		writeError(w, http.StatusBadRequest, "invalid sort")
		return
	}
	// a saved search must work when it's opened
	if _, err := parseIssueSearch(req.Query, uuid.Nil, time.Now(), func(any) string { return "$1" }); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	role := orgFrom(ctx).Role
	if req.Shared && role != "owner" && role != "admin" {
		writeError(w, http.StatusForbidden, "only admins and owners can share a search with the organization")
		return
	}
	saved := SavedSearch{ID: uuid.New(), Name: req.Name, Query: strings.TrimSpace(req.Query), Sort: req.Sort, Shared: req.Shared, Mine: true}
	var owner *uuid.UUID
	if !req.Shared {
		me := userFrom(ctx).ID
		owner = &me
	}
	err := s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM saved_searches WHERE user_id IS NOT DISTINCT FROM $1`, owner).Scan(&n); err != nil {
			return err
		}
		if n >= maxSavedSearches {
			return &httpError{http.StatusBadRequest, "too many saved searches; delete some first"}
		}
		return tx.QueryRow(ctx, `INSERT INTO saved_searches (id, org_id, user_id, name, query, sort) VALUES ($1, $2, $3, $4, $5, $6)
			RETURNING created_at`, saved.ID, orgFrom(ctx).ID, owner, saved.Name, saved.Query, saved.Sort).Scan(&saved.CreatedAt)
	})
	if err != nil {
		s.finish(w, r, err, nil)
		return
	}
	writeJSON(w, http.StatusCreated, saved)
}

// deleteSavedSearch: your own, or (as an admin or owner) a shared one.
func (s *Server) deleteSavedSearch(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "searchID"))
	if err != nil {
		writeError(w, http.StatusNotFound, "saved search not found")
		return
	}
	ctx := r.Context()
	role := orgFrom(ctx).Role
	err = s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		var owner *uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT user_id FROM saved_searches WHERE id = $1 AND (user_id IS NULL OR user_id = $2) FOR UPDATE`,
			id, userFrom(ctx).ID).Scan(&owner); err != nil {
			return err
		}
		if owner == nil && role != "owner" && role != "admin" {
			return &httpError{http.StatusForbidden, "only admins and owners can delete a shared search"}
		}
		_, err := tx.Exec(ctx, `DELETE FROM saved_searches WHERE id = $1`, id)
		return err
	})
	s.finish(w, r, err, nil)
}

// listEnvironments: the environments the organization's issues have been seen in, for the environment filter.
func (s *Server) listEnvironments(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	envs := []string{}
	err := s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT DISTINCT environment FROM issue_environments ORDER BY 1 LIMIT 200`)
		if err != nil {
			return err
		}
		envs, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	s.finish(w, r, err, envs)
}
