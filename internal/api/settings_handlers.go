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
	"github.com/errorlenshq/errorlens/internal/auth"
	"github.com/errorlenshq/errorlens/internal/ingest"
)

// ProjectSettings is the editable configuration of a project.
type ProjectSettings struct {
	ID              uuid.UUID    `json:"id"`
	Name            string       `json:"name"`
	Slug            string       `json:"slug"`
	Platform        string       `json:"platform"`
	RetentionDays   int          `json:"retentionDays"`
	ScrubDefaults   bool         `json:"scrubDefaults"`
	ScrubIP         string       `json:"scrubIp"`
	SensitiveFields []string     `json:"sensitiveFields"`
	SafeFields      []string     `json:"safeFields"`
	Filters         Filters      `json:"filters"`
	Keys            []ProjectKey `json:"keys"`

	StoreAttachments bool `json:"storeAttachments"`
	StoreReplays     bool `json:"storeReplays"`
	// DetectPerformanceIssues turns transactions' N+1 queries, slow queries … into issues.
	DetectPerformanceIssues bool `json:"detectPerformanceIssues"`
}

// Filters are a project's inbound filters (see ingest.Filters).
type Filters struct {
	BrowserExtensions bool     `json:"browserExtensions"`
	Localhost         bool     `json:"localhost"`
	WebCrawlers       bool     `json:"webCrawlers"`
	ErrorMessages     []string `json:"errorMessages"`
	Releases          []string `json:"releases"`
}

// RateLimit allows Count events per Window seconds for a DSN key.
type RateLimit struct {
	Count  int `json:"count"`
	Window int `json:"window"`
}

// ProjectKey is a DSN key.
type ProjectKey struct {
	ID        uuid.UUID  `json:"id"`
	Label     string     `json:"label"`
	DSN       string     `json:"dsn"`
	Active    bool       `json:"active"`
	CreatedAt time.Time  `json:"createdAt"`
	RateLimit *RateLimit `json:"rateLimit"` // null: no per-key limit
}

func (s *Server) getProjectSettings(w http.ResponseWriter, r *http.Request) {
	var ps ProjectSettings
	err := s.db.InScope(r.Context(), scope(r), func(tx pgx.Tx) error {
		var seq int64
		if err := tx.QueryRow(r.Context(), `
			SELECT id, name, slug, platform, retention_days, scrub_defaults, scrub_ip, sensitive_fields, safe_fields, seq,
			       filter_browser_extensions, filter_localhost, filter_web_crawlers, filter_error_messages, filter_releases,
			       store_attachments, store_replays, detect_performance_issues
			FROM projects WHERE slug = $1`, chi.URLParam(r, "project"),
		).Scan(&ps.ID, &ps.Name, &ps.Slug, &ps.Platform, &ps.RetentionDays, &ps.ScrubDefaults, &ps.ScrubIP,
			&ps.SensitiveFields, &ps.SafeFields, &seq, &ps.Filters.BrowserExtensions, &ps.Filters.Localhost,
			&ps.Filters.WebCrawlers, &ps.Filters.ErrorMessages, &ps.Filters.Releases, &ps.StoreAttachments, &ps.StoreReplays, &ps.DetectPerformanceIssues); err != nil {
			return err
		}
		rows, err := tx.Query(r.Context(), `SELECT id, label, public_key, is_active, created_at, rate_limit_count, rate_limit_window
			FROM project_keys WHERE project_id = $1 ORDER BY created_at`, ps.ID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var k ProjectKey
			var pub string
			var rc, rw *int
			if err := rows.Scan(&k.ID, &k.Label, &pub, &k.Active, &k.CreatedAt, &rc, &rw); err != nil {
				return err
			}
			if rc != nil && rw != nil {
				k.RateLimit = &RateLimit{Count: *rc, Window: *rw}
			}
			k.DSN = s.dsn(pub, seq)
			ps.Keys = append(ps.Keys, k)
		}
		return rows.Err()
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if ps.Keys == nil {
		ps.Keys = []ProjectKey{}
	}
	writeJSON(w, http.StatusOK, ps)
}

type projectSettingsRequest struct {
	Name            string   `json:"name"`
	Platform        string   `json:"platform"`
	RetentionDays   int      `json:"retentionDays"`
	ScrubDefaults   bool     `json:"scrubDefaults"`
	ScrubIP         string   `json:"scrubIp"`
	SensitiveFields []string `json:"sensitiveFields"`
	SafeFields      []string `json:"safeFields"`
	Filters         *Filters `json:"filters"` // omitted: unchanged

	StoreAttachments        *bool `json:"storeAttachments"` // omitted: unchanged
	StoreReplays            *bool `json:"storeReplays"`
	DetectPerformanceIssues *bool `json:"detectPerformanceIssues"`
}

func cleanList(in []string, max int) ([]string, bool) {
	out := []string{}
	for _, v := range in {
		if v = strings.TrimSpace(v); v != "" {
			if len(v) > 100 {
				return nil, false
			}
			out = append(out, v)
		}
	}
	return out, len(out) <= max
}

func (s *Server) updateProjectSettings(w http.ResponseWriter, r *http.Request) {
	var req projectSettingsRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	var ok1, ok2 bool
	req.SensitiveFields, ok1 = cleanList(req.SensitiveFields, 100)
	req.SafeFields, ok2 = cleanList(req.SafeFields, 100)
	switch {
	case req.Name == "" || len(req.Name) > 100:
		writeError(w, http.StatusBadRequest, "project name is required (max 100 characters)")
		return
	case !platforms[req.Platform]:
		writeError(w, http.StatusBadRequest, "unknown platform")
		return
	case req.RetentionDays < 1 || req.RetentionDays > 3650:
		writeError(w, http.StatusBadRequest, "retention must be between 1 and 3650 days")
		return
	case req.ScrubIP != "keep" && req.ScrubIP != "truncate" && req.ScrubIP != "drop":
		writeError(w, http.StatusBadRequest, "scrubIp must be keep, truncate or drop")
		return
	case !ok1 || !ok2:
		writeError(w, http.StatusBadRequest, "field lists allow up to 100 entries of 100 characters")
		return
	}
	if f := req.Filters; f != nil {
		f.ErrorMessages, f.Releases = trimList(f.ErrorMessages), trimList(f.Releases)
		for _, list := range [][]string{f.ErrorMessages, f.Releases} {
			if err := ingest.ValidateGlobs(list); err != nil {
				writeError(w, http.StatusBadRequest, "inbound filters: "+err.Error())
				return
			}
		}
	}
	ctx := r.Context()
	err := s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE projects SET name=$2, platform=$3, retention_days=$4, scrub_defaults=$5,
			scrub_ip=$6, sensitive_fields=$7, safe_fields=$8 WHERE slug=$1`,
			chi.URLParam(r, "project"), req.Name, req.Platform, req.RetentionDays, req.ScrubDefaults, req.ScrubIP,
			req.SensitiveFields, req.SafeFields)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return pgx.ErrNoRows
		}
		if req.StoreAttachments != nil {
			if _, err := tx.Exec(ctx, `UPDATE projects SET store_attachments = $2 WHERE slug = $1`,
				chi.URLParam(r, "project"), *req.StoreAttachments); err != nil {
				return err
			}
		}
		if req.StoreReplays != nil {
			if _, err := tx.Exec(ctx, `UPDATE projects SET store_replays = $2 WHERE slug = $1`,
				chi.URLParam(r, "project"), *req.StoreReplays); err != nil {
				return err
			}
		}
		if req.DetectPerformanceIssues != nil {
			if _, err := tx.Exec(ctx, `UPDATE projects SET detect_performance_issues = $2 WHERE slug = $1`,
				chi.URLParam(r, "project"), *req.DetectPerformanceIssues); err != nil {
				return err
			}
		}
		if f := req.Filters; f != nil {
			if _, err := tx.Exec(ctx, `UPDATE projects SET filter_browser_extensions=$2, filter_localhost=$3,
				filter_web_crawlers=$4, filter_error_messages=$5, filter_releases=$6 WHERE slug=$1`,
				chi.URLParam(r, "project"), f.BrowserExtensions, f.Localhost, f.WebCrawlers, f.ErrorMessages, f.Releases); err != nil {
				return err
			}
		}
		return audit.Record(ctx, tx, audit.Entry{OrgID: orgFrom(ctx).ID, ActorID: userFrom(ctx).ID,
			Action: "project.update", Target: chi.URLParam(r, "project"), IP: clientIP(r),
			Data: map[string]any{"scrubDefaults": req.ScrubDefaults, "scrubIp": req.ScrubIP, "retentionDays": req.RetentionDays, "filters": req.Filters,
				"storeAttachments": req.StoreAttachments, "storeReplays": req.StoreReplays, "detectPerformanceIssues": req.DetectPerformanceIssues}})
	})
	s.ingestKeysChanged() // ingest caches scrubbing and filter settings with the key
	s.finish(w, r, err, map[string]bool{"ok": true})
}

// trimList drops empty entries and surrounding spaces; nil becomes empty.
func trimList(in []string) []string {
	out := []string{}
	for _, v := range in {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func (s *Server) deleteProject(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	slug := chi.URLParam(r, "project")
	err := s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		var id uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT id FROM projects WHERE slug = $1`, slug).Scan(&id); err != nil {
			return err
		}
		// Events are not FK-linked (partitioned), so delete them explicitly.
		if _, err := tx.Exec(ctx, `DELETE FROM events WHERE project_id = $1`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM projects WHERE id = $1`, id); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{OrgID: orgFrom(ctx).ID, ActorID: userFrom(ctx).ID, Action: "project.delete", Target: slug, IP: clientIP(r)})
	})
	s.finish(w, r, err, nil)
}

func (s *Server) createKey(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Label string `json:"label"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	req.Label = strings.TrimSpace(req.Label)
	if req.Label == "" {
		req.Label = "Key " + time.Now().UTC().Format("2006-01-02")
	}
	if len(req.Label) > 100 {
		writeError(w, http.StatusBadRequest, "label too long")
		return
	}
	pub, err := auth.NewPublicKey()
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	ctx := r.Context()
	err = s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		var pid uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT id FROM projects WHERE slug = $1`, chi.URLParam(r, "project")).Scan(&pid); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO project_keys (id, org_id, project_id, label, public_key) VALUES ($1,$2,$3,$4,$5)`,
			uuid.New(), orgFrom(ctx).ID, pid, req.Label, pub); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{OrgID: orgFrom(ctx).ID, ActorID: userFrom(ctx).ID, Action: "project_key.create", Target: chi.URLParam(r, "project"), IP: clientIP(r)})
	})
	s.finish(w, r, err, map[string]bool{"ok": true})
}

func (s *Server) updateKey(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "keyID"))
	if err != nil {
		writeError(w, http.StatusNotFound, "key not found")
		return
	}
	var req struct {
		Active    *bool           `json:"active"`    // omitted: unchanged
		RateLimit json.RawMessage `json:"rateLimit"` // omitted: unchanged; null: no limit; {"count":n,"window":seconds}
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	var limit *RateLimit
	setLimit := len(req.RateLimit) > 0
	if setLimit && string(req.RateLimit) != "null" {
		limit = &RateLimit{}
		if err := json.Unmarshal(req.RateLimit, limit); err != nil || limit.Count < 1 || limit.Count > 1_000_000 ||
			limit.Window < 1 || limit.Window > 86400 {
			writeError(w, http.StatusBadRequest, "rateLimit needs count (1–1,000,000) and window (1–86,400 seconds), or null for no limit")
			return
		}
	}
	ctx := r.Context()
	err = s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		var keyID uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT k.id FROM project_keys k JOIN projects p ON p.id = k.project_id
			WHERE k.id = $1 AND p.slug = $2`, id, chi.URLParam(r, "project")).Scan(&keyID); err != nil {
			return err
		}
		data := map[string]any{}
		if req.Active != nil {
			if _, err := tx.Exec(ctx, `UPDATE project_keys SET is_active = $2 WHERE id = $1`, id, *req.Active); err != nil {
				return err
			}
			data["active"] = *req.Active
		}
		if setLimit {
			var count, window *int
			if limit != nil {
				count, window = &limit.Count, &limit.Window
			}
			if _, err := tx.Exec(ctx, `UPDATE project_keys SET rate_limit_count = $2, rate_limit_window = $3 WHERE id = $1`,
				id, count, window); err != nil {
				return err
			}
			data["rateLimit"] = limit
		}
		return audit.Record(ctx, tx, audit.Entry{OrgID: orgFrom(ctx).ID, ActorID: userFrom(ctx).ID, Action: "project_key.update",
			Target: id.String(), IP: clientIP(r), Data: data})
	})
	s.ingestKeysChanged()
	s.finish(w, r, err, map[string]bool{"ok": true})
}
