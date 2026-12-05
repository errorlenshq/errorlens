package api

import (
	"errors"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/errorlenshq/errorlens/internal/audit"
	"github.com/errorlenshq/errorlens/internal/auth"
)

// --- API tokens ------------------------------------------------------------------------

const tokenPrefix = "el_"

// APIToken as listed (the secret is only returned once, on creation).
type APIToken struct {
	ID         uuid.UUID  `json:"id"`
	Name       string     `json:"name"`
	Prefix     string     `json:"prefix"`
	Role       string     `json:"role"`
	CreatedAt  time.Time  `json:"createdAt"`
	LastUsedAt *time.Time `json:"lastUsedAt"`
	Scopes     []string   `json:"scopes"` // null: everything the role allows
	ExpiresAt  *time.Time `json:"expiresAt"`
}

// TokenScopes are what a token can be limited to. Every request needs exactly one of them (neededScope).
var TokenScopes = []string{"read", "issues:write", "releases:write", "admin"}

func (s *Server) listTokens(w http.ResponseWriter, r *http.Request) {
	out := []APIToken{}
	err := s.db.InScope(r.Context(), scope(r), func(tx pgx.Tx) error {
		rows, err := tx.Query(r.Context(), `SELECT id, name, prefix, role, created_at, last_used_at, scopes, expires_at FROM api_tokens ORDER BY created_at DESC`)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, pgx.RowToStructByPos[APIToken])
		return err
	})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if out == nil {
		out = []APIToken{}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) createToken(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name          string   `json:"name"`
		Role          string   `json:"role"`
		Scopes        []string `json:"scopes"`        // omitted: everything the role allows
		ExpiresInDays int      `json:"expiresInDays"` // 0: never
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Name) > 100 {
		writeError(w, http.StatusBadRequest, "name is required (max 100 characters)")
		return
	}
	if req.Role == "" {
		req.Role = "member"
	}
	if req.Role != "admin" && req.Role != "member" && req.Role != "viewer" {
		writeError(w, http.StatusBadRequest, "role must be admin, member or viewer")
		return
	}
	if req.Scopes != nil {
		if len(req.Scopes) == 0 {
			writeError(w, http.StatusBadRequest, "choose at least one scope: "+strings.Join(TokenScopes, ", "))
			return
		}
		for _, sc := range req.Scopes {
			if !slices.Contains(TokenScopes, sc) {
				writeError(w, http.StatusBadRequest, "unknown scope "+sc+": use "+strings.Join(TokenScopes, ", "))
				return
			}
		}
		slices.Sort(req.Scopes)
		req.Scopes = slices.Compact(req.Scopes)
	}
	if req.ExpiresInDays < 0 || req.ExpiresInDays > 3650 {
		writeError(w, http.StatusBadRequest, "expiresInDays must be 0 (never) to 3650")
		return
	}
	var expires *time.Time
	if req.ExpiresInDays > 0 {
		t := time.Now().Add(time.Duration(req.ExpiresInDays) * 24 * time.Hour)
		expires = &t
	}
	raw, _, err := auth.NewToken()
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	token := tokenPrefix + raw
	ctx := r.Context()
	id := uuid.New()
	err = s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO api_tokens (id, org_id, name, token_hash, prefix, role, created_by, scopes, expires_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`, id, orgFrom(ctx).ID, req.Name, auth.HashToken(token), token[:10], req.Role,
			userFrom(ctx).ID, req.Scopes, expires); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{OrgID: orgFrom(ctx).ID, ActorID: userFrom(ctx).ID, Action: "api_token.create", Target: req.Name, IP: clientIP(r)})
	})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "token": token, "scopes": req.Scopes, "expiresAt": expires})
}

func (s *Server) deleteToken(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "tokenID"))
	if err != nil {
		writeError(w, http.StatusNotFound, "token not found")
		return
	}
	ctx := r.Context()
	err = s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		var name string
		if err := tx.QueryRow(ctx, `DELETE FROM api_tokens WHERE id = $1 RETURNING name`, id).Scan(&name); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{OrgID: orgFrom(ctx).ID, ActorID: userFrom(ctx).ID, Action: "api_token.delete", Target: name, IP: clientIP(r)})
	})
	s.finish(w, r, err, nil)
}

// tokenAuth is attached to requests authenticated with an API token.
type tokenAuth struct {
	OrgID  uuid.UUID
	Role   string
	Scopes []string // nil: all
}

// allows reports whether the token's scopes cover scope.
func (t *tokenAuth) allows(scope string) bool {
	return t.Scopes == nil || slices.Contains(t.Scopes, scope)
}

// neededScope is the scope a token needs for a request inside an organization. Reads need "read"; the two
// common automation writes have their own scopes; every other change needs "admin", so a new write route
// is admin-only for scoped tokens until it's given a narrower scope here.
func neededScope(method, path string) string {
	if method == http.MethodGet || method == http.MethodHead || (method == http.MethodPost && explorePath.MatchString(path)) {
		return "read" // an Explore query only reads
	}
	switch {
	case issueWritePath.MatchString(path):
		return "issues:write" // triage: status, assignee, priority, bulk, comments
	case method == http.MethodPost && releaseFilesPath.MatchString(path):
		return "releases:write"
	}
	return "admin"
}

var (
	issueWritePath   = regexp.MustCompile(`^/api/0/organizations/[^/]+/issues(/merge|/[0-9]+(/comments(/[0-9]+)?|/unmerge)?)?$`)
	explorePath      = regexp.MustCompile(`^/api/0/organizations/[^/]+/explore$`)
	releaseFilesPath = regexp.MustCompile(`^/api/0/organizations/[^/]+/projects/[^/]+/releases/[^/]+/(files|commits|deploys)$`)
)

// --- logs --------------------------------------------------------------------------------------

// LogLine as returned by the API.
type LogLine struct {
	ID          int64             `json:"id"`
	Timestamp   time.Time         `json:"timestamp"`
	Project     string            `json:"project"`
	Severity    string            `json:"severity"`
	Body        string            `json:"body"`
	TraceID     string            `json:"traceId"`
	Release     string            `json:"release"`
	Environment string            `json:"environment"`
	Attributes  map[string]string `json:"attributes"`
}

// listLogs: ?project=slug &severity=error (minimum) &query=text &trace=id
// &before=RFC3339 &after=RFC3339 &limit=100. Without &after, only the last
// 30 days are searched.
func (s *Server) listLogs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var minSev *int
	if sev := q.Get("severity"); sev != "" {
		n := map[string]int{"trace": 1, "debug": 5, "info": 9, "warn": 13, "error": 17, "fatal": 21}[sev]
		if n == 0 {
			writeError(w, http.StatusBadRequest, "invalid severity")
			return
		}
		minSev = &n
	}
	var bounds [2]*time.Time // before, after
	for i, param := range []string{"before", "after"} {
		if v := q.Get(param); v != "" {
			t, err := time.Parse(time.RFC3339Nano, v)
			if err != nil {
				writeError(w, http.StatusBadRequest, "invalid "+param)
				return
			}
			bounds[i] = &t
		}
	}
	if bounds[1] == nil {
		t := time.Now().Add(-30 * 24 * time.Hour)
		bounds[1] = &t
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	project, trace := nullIfEmpty(q.Get("project")), nullIfEmpty(q.Get("trace"))
	text := searchText(q.Get("query"))

	const cols = `l.id, l.timestamp, p.slug, l.severity, l.body, l.trace_id, l.release, l.environment, l.attributes`
	var sql string
	args := []any{project, minSev, trace, bounds[0], bounds[1], limit}
	if text != "" {
		// Substring search: log_search finds the matching keys with the
		// trigram index (see migration 0009); rows are then read through RLS.
		like := "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(text) + "%"
		args = append(args, like)
		sql = `SELECT ` + cols + `
			FROM log_search($7, (SELECT id FROM projects WHERE slug = $1), $2, $3, $4, $5, $6) k
			JOIN logs l ON l.project_id = k.project_id AND l.timestamp = k.ts AND l.id = k.id
			JOIN projects p ON p.id = l.project_id
			ORDER BY l.timestamp DESC, l.id DESC`
	} else {
		// Only the filters in use go into the SQL, so every combination gets
		// its own (cached) plan instead of one generic plan for all.
		args = args[:0]
		arg := func(v any) string { args = append(args, v); return "$" + strconv.Itoa(len(args)) }
		where := []string{"l.timestamp > " + arg(*bounds[1])}
		if project != nil {
			where = append(where, "p.slug = "+arg(*project))
		}
		if minSev != nil {
			where = append(where, "l.severity_number >= "+arg(*minSev))
		}
		if trace != nil {
			where = append(where, "l.trace_id = "+arg(*trace))
		}
		if bounds[0] != nil {
			where = append(where, "l.timestamp < "+arg(*bounds[0]))
		}
		sql = `SELECT ` + cols + `
			FROM logs l JOIN projects p ON p.id = l.project_id
			WHERE ` + strings.Join(where, " AND ") + `
			ORDER BY l.timestamp DESC, l.id DESC LIMIT ` + strconv.Itoa(limit)
	}
	out := []LogLine{}
	err := s.db.InScope(r.Context(), scope(r), func(tx pgx.Tx) error {
		rows, err := tx.Query(r.Context(), sql, args...)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, pgx.RowToStructByPos[LogLine])
		return err
	})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if out == nil {
		out = []LogLine{}
	}
	writeJSON(w, http.StatusOK, out)
}

func nullIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// --- releases ------------------------------------------------------------------------------------

// Release summary.
type Release struct {
	Version    string     `json:"version"`
	Project    string     `json:"project"`
	FirstEvent *time.Time `json:"firstEvent"`
	LastEvent  *time.Time `json:"lastEvent"`
	CreatedAt  time.Time  `json:"createdAt"`
	NewIssues  int64      `json:"newIssues"`
	Files      int64      `json:"files"`
	// release health, from sessions (nil when the SDK sends none)
	Sessions          int64      `json:"sessions"`
	CrashFreeSessions *float64   `json:"crashFreeSessions"`
	CrashFreeUsers    *float64   `json:"crashFreeUsers"`
	Adoption          *float64   `json:"adoption"`
	Commits           int64      `json:"commits"`
	DeployEnv         *string    `json:"deployEnv"` // latest deploy
	DeployedAt        *time.Time `json:"deployedAt"`
}

// listReleases: ?project=slug &offset=n, most recently active first.
func (s *Server) listReleases(w http.ResponseWriter, r *http.Request) {
	out := []Release{}
	project := r.URL.Query().Get("project")
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	if offset < 0 || offset > 100_000 {
		offset = 0
	}
	err := s.db.InScope(r.Context(), scope(r), func(tx pgx.Tx) error {
		rows, err := tx.Query(r.Context(), `
			SELECT rl.version, p.slug, rl.first_event, rl.last_event, rl.created_at,
			       (SELECT count(*) FROM issues i WHERE i.project_id = rl.project_id AND i.first_release = rl.version),
			       (SELECT count(*) FROM artifacts a WHERE a.project_id = rl.project_id AND a.release = rl.version),
			       h.started,
			       CASE WHEN h.started > 0 THEN 100 * (1 - LEAST(h.crashed, h.started)::float8 / h.started) END,
			       CASE WHEN u.users > 0 THEN 100 * (1 - u.crashed::float8 / u.users) END,
			       CASE WHEN t.started > 0 THEN 100 * LEAST(h.started24, t.started)::float8 / t.started END,
			       (SELECT count(*) FROM release_commits c WHERE c.project_id = rl.project_id AND c.release = rl.version),
			       d.environment, d.finished_at
			FROM releases rl JOIN projects p ON p.id = rl.project_id
			LEFT JOIN LATERAL (
				SELECT COALESCE(sum(rs.started), 0) AS started, COALESCE(sum(rs.crashed), 0) AS crashed,
				       COALESCE(sum(rs.started) FILTER (WHERE rs.hour >= now() - interval '24 hours'), 0) AS started24
				FROM release_sessions rs WHERE rs.project_id = rl.project_id AND rs.release = rl.version
			) h ON true
			LEFT JOIN LATERAL (
				SELECT count(DISTINCT ru.user_hash) AS users, count(DISTINCT ru.user_hash) FILTER (WHERE ru.crashed) AS crashed
				FROM release_users ru WHERE ru.project_id = rl.project_id AND ru.release = rl.version
			) u ON true
			LEFT JOIN LATERAL (
				SELECT COALESCE(sum(rs.started), 0) AS started FROM release_sessions rs
				WHERE rs.project_id = rl.project_id AND rs.hour >= now() - interval '24 hours'
			) t ON true
			LEFT JOIN LATERAL (
				SELECT environment, finished_at FROM deploys d WHERE d.project_id = rl.project_id AND d.release = rl.version
				ORDER BY finished_at DESC LIMIT 1
			) d ON true
			WHERE ($1 = '' OR p.slug = $1)
			ORDER BY COALESCE(rl.last_event, rl.created_at) DESC LIMIT `+strconv.Itoa(pageSize)+` OFFSET $2`, project, offset)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, pgx.RowToStructByPos[Release])
		return err
	})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if out == nil {
		out = []Release{}
	}
	writeJSON(w, http.StatusOK, out)
}

// uploadArtifact stores a source map or minified file for a release.
// multipart/form-data with fields "file" and "name" (e.g. ~/static/js/app.js.map).
func (s *Server) uploadArtifact(w http.ResponseWriter, r *http.Request) {
	const maxSize = 64 << 20
	r.Body = http.MaxBytesReader(w, r.Body, maxSize)
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		writeError(w, http.StatusBadRequest, "expected multipart form with 'file' and 'name' (max 64 MB)")
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	file, hdr, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "missing file")
		return
	}
	defer file.Close()
	if name == "" {
		name = "~/" + hdr.Filename
	}
	if len(name) > 500 {
		writeError(w, http.StatusBadRequest, "name too long")
		return
	}
	content, err := io.ReadAll(file)
	if err != nil {
		writeError(w, http.StatusBadRequest, "could not read file")
		return
	}
	release := chi.URLParam(r, "release")
	if release == "" || len(release) > 250 {
		writeError(w, http.StatusBadRequest, "invalid release")
		return
	}
	ctx := r.Context()
	err = s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		var pid uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT id FROM projects WHERE slug = $1`, chi.URLParam(r, "project")).Scan(&pid); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return &httpError{http.StatusNotFound, "project not found"}
			}
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO releases (org_id, project_id, version) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`,
			orgFrom(ctx).ID, pid, release); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `
			INSERT INTO artifacts (id, org_id, project_id, release, name, content, size) VALUES ($1, $2, $3, $4, $5, $6, $7)
			ON CONFLICT (project_id, release, name) DO UPDATE SET content = EXCLUDED.content, size = EXCLUDED.size, created_at = now()`,
			uuid.New(), orgFrom(ctx).ID, pid, release, name, content, len(content))
		return err
	})
	if err != nil {
		s.finish(w, r, err, nil)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"name": name, "size": len(content)})
}

type artifactInfo struct {
	Name      string    `json:"name"`
	Size      int       `json:"size"`
	CreatedAt time.Time `json:"createdAt"`
}

func (s *Server) listArtifacts(w http.ResponseWriter, r *http.Request) {
	out := []artifactInfo{}
	err := s.db.InScope(r.Context(), scope(r), func(tx pgx.Tx) error {
		rows, err := tx.Query(r.Context(), `SELECT a.name, a.size, a.created_at FROM artifacts a JOIN projects p ON p.id = a.project_id
			WHERE p.slug = $1 AND a.release = $2 ORDER BY a.name`, chi.URLParam(r, "project"), chi.URLParam(r, "release"))
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, pgx.RowToStructByPos[artifactInfo])
		return err
	})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if out == nil {
		out = []artifactInfo{}
	}
	writeJSON(w, http.StatusOK, out)
}
