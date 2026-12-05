package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/errorlenshq/errorlens/internal/audit"
)

// Commits and deploys: the commits in each release (sent by CI with `errorlens releases set-commits`),
// deploys per environment, suspect commits for an issue and links from stack frames to source files.

const (
	maxCommits      = 1000
	maxCommitFiles  = 1000
	maxCommitMsg    = 4000
	maxSuspects     = 3
	suspectReleases = 3 // the issue's first release and the ones before it
)

// Repository is a source repository linked to the organization.
type Repository struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	URL      string `json:"url"`
	Provider string `json:"provider"`
}

// Commit is one commit of a release.
type Commit struct {
	SHA         string     `json:"sha"`
	Repository  string     `json:"repository"`
	Message     string     `json:"message"`
	AuthorName  string     `json:"authorName"`
	AuthorEmail string     `json:"authorEmail"`
	Timestamp   *time.Time `json:"timestamp"`
	Files       []string   `json:"files"`
	URL         string     `json:"url"` // link to the commit, when the repository has a URL
}

// Deploy is a release deployed to an environment.
type Deploy struct {
	ID          int64      `json:"id"`
	Release     string     `json:"release"`
	Environment string     `json:"environment"`
	Name        string     `json:"name"`
	URL         string     `json:"url"`
	StartedAt   *time.Time `json:"startedAt"`
	FinishedAt  time.Time  `json:"finishedAt"`
}

var (
	shaPattern    = regexp.MustCompile(`^[0-9a-fA-F]{7,64}$`)
	branchPattern = regexp.MustCompile(`^[A-Za-z0-9._/+-]{1,200}$`)
	// "Fixes EL-123", "closes errorlens-123", "resolved EL-7": resolves that issue when the commit is sent.
	fixesPattern = regexp.MustCompile(`(?i)\b(?:fix(?:e[sd])?|close[sd]?|resolve[sd]?)\s+(?:errorlens|el)-(\d{1,18})\b`)
)

// cleanRepoURL accepts only https URLs without credentials, query or fragment, so links stay safe to render.
func cleanRepoURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || len(raw) > 500 {
		return "", errors.New("repository URL must be an https:// address without credentials")
	}
	u.Path = strings.TrimSuffix(strings.TrimRight(u.Path, "/"), ".git")
	return u.String(), nil
}

func guessProvider(repoURL string) string {
	u, err := url.Parse(repoURL)
	if err != nil {
		return "other"
	}
	h := strings.ToLower(u.Hostname())
	switch {
	case h == "github.com" || strings.HasPrefix(h, "github."):
		return "github"
	case h == "gitlab.com" || strings.HasPrefix(h, "gitlab."):
		return "gitlab"
	case h == "bitbucket.org":
		return "bitbucket"
	}
	return "other"
}

func commitURL(provider, repoURL, sha string) string {
	if repoURL == "" {
		return ""
	}
	switch provider {
	case "github":
		return repoURL + "/commit/" + sha
	case "gitlab":
		return repoURL + "/-/commit/" + sha
	case "bitbucket":
		return repoURL + "/commits/" + sha
	}
	return ""
}

// blobBase is the URL files of ref are under, with a trailing slash; "" when the provider is unknown.
func blobBase(provider, repoURL, ref string) string {
	if repoURL == "" {
		return ""
	}
	ref = url.PathEscape(ref)
	switch provider {
	case "github":
		return repoURL + "/blob/" + ref + "/"
	case "gitlab":
		return repoURL + "/-/blob/" + ref + "/"
	case "bitbucket":
		return repoURL + "/src/" + ref + "/"
	}
	return ""
}

func lineAnchor(provider string) string {
	if provider == "bitbucket" {
		return "#lines-"
	}
	return "#L"
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

func cleanText(s string, n int) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, clip(strings.ToValidUTF8(s, ""), n))
}

func projectIDBySlug(ctx context.Context, tx pgx.Tx, slug string) (uuid.UUID, error) {
	var pid uuid.UUID
	err := tx.QueryRow(ctx, `SELECT id FROM projects WHERE slug = $1`, slug).Scan(&pid)
	if errors.Is(err, pgx.ErrNoRows) {
		return pid, &httpError{http.StatusNotFound, "project not found"}
	}
	return pid, err
}

func releaseParam(r *http.Request) (string, error) {
	v := chi.URLParam(r, "release")
	if u, err := url.PathUnescape(v); err == nil {
		v = u
	}
	if v == "" || len(v) > 250 {
		return "", &httpError{http.StatusBadRequest, "invalid release"}
	}
	return v, nil
}

// --- repositories -----------------------------------------------------------------------------------

func (s *Server) listRepositories(w http.ResponseWriter, r *http.Request) {
	out := []Repository{}
	err := s.db.InScope(r.Context(), scope(r), func(tx pgx.Tx) error {
		rows, err := tx.Query(r.Context(), `SELECT id, name, url, provider FROM repositories ORDER BY name`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var x Repository
			var id uuid.UUID
			if err := rows.Scan(&id, &x.Name, &x.URL, &x.Provider); err != nil {
				return err
			}
			x.ID = id.String()
			out = append(out, x)
		}
		return rows.Err()
	})
	s.finish(w, r, err, out)
}

func (s *Server) saveRepository(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name     string `json:"name"`
		URL      string `json:"url"`
		Provider string `json:"provider"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	repoURL, err := cleanRepoURL(req.URL)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Name == "" && repoURL != "" {
		u, _ := url.Parse(repoURL)
		req.Name = strings.Trim(u.Path, "/")
	}
	if req.Name == "" || len(req.Name) > 200 || strings.ContainsAny(req.Name, "\x00\r\n") {
		writeError(w, http.StatusBadRequest, "name is required (e.g. acme/web)")
		return
	}
	switch req.Provider {
	case "":
		req.Provider = guessProvider(repoURL)
	case "github", "gitlab", "bitbucket", "other":
	default:
		writeError(w, http.StatusBadRequest, "provider must be github, gitlab, bitbucket or other")
		return
	}
	ctx := r.Context()
	out := Repository{Name: req.Name, URL: repoURL, Provider: req.Provider}
	err = s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		if idParam := chi.URLParam(r, "repoID"); idParam != "" {
			id, err := uuid.Parse(idParam)
			if err != nil {
				return pgx.ErrNoRows
			}
			out.ID = id.String()
			tag, err := tx.Exec(ctx, `UPDATE repositories SET name = $2, url = $3, provider = $4 WHERE id = $1`, id, req.Name, repoURL, req.Provider)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				return pgx.ErrNoRows
			}
		} else {
			id := uuid.New()
			out.ID = id.String()
			if _, err := tx.Exec(ctx, `INSERT INTO repositories (id, org_id, name, url, provider) VALUES ($1, $2, $3, $4, $5)`,
				id, orgFrom(ctx).ID, req.Name, repoURL, req.Provider); err != nil {
				return err
			}
		}
		return audit.Record(ctx, tx, audit.Entry{OrgID: orgFrom(ctx).ID, ActorID: userFrom(ctx).ID, Action: "repository.save", Target: req.Name, IP: clientIP(r)})
	})
	s.finish(w, r, err, out)
}

func (s *Server) deleteRepository(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "repoID"))
	if err != nil {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	ctx := r.Context()
	err = s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		var name string
		if err := tx.QueryRow(ctx, `DELETE FROM repositories WHERE id = $1 RETURNING name`, id).Scan(&name); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{OrgID: orgFrom(ctx).ID, ActorID: userFrom(ctx).ID, Action: "repository.delete", Target: name, IP: clientIP(r)})
	})
	s.finish(w, r, err, nil)
}

// --- code mappings ----------------------------------------------------------------------------------

// CodeMapping maps stack-frame paths of a project to files in a repository.
type CodeMapping struct {
	ID           string `json:"id"`
	Project      string `json:"project"`
	RepositoryID string `json:"repositoryId"`
	Repository   string `json:"repository"`
	StackRoot    string `json:"stackRoot"`
	SourceRoot   string `json:"sourceRoot"`
	Branch       string `json:"branch"`
}

func (s *Server) listCodeMappings(w http.ResponseWriter, r *http.Request) {
	out := []CodeMapping{}
	err := s.db.InScope(r.Context(), scope(r), func(tx pgx.Tx) error {
		rows, err := tx.Query(r.Context(), `SELECT m.id, p.slug, m.repository, rp.name, m.stack_root, m.source_root, m.branch
			FROM code_mappings m JOIN projects p ON p.id = m.project_id JOIN repositories rp ON rp.id = m.repository
			WHERE ($1 = '' OR p.slug = $1) ORDER BY p.slug, length(m.stack_root) DESC`, r.URL.Query().Get("project"))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var x CodeMapping
			var id, repo uuid.UUID
			if err := rows.Scan(&id, &x.Project, &repo, &x.Repository, &x.StackRoot, &x.SourceRoot, &x.Branch); err != nil {
				return err
			}
			x.ID, x.RepositoryID = id.String(), repo.String()
			out = append(out, x)
		}
		return rows.Err()
	})
	s.finish(w, r, err, out)
}

func cleanRoot(s string) (string, bool) {
	s = strings.TrimSpace(s)
	return s, len(s) <= 500 && !strings.ContainsAny(s, "\x00\r\n")
}

func (s *Server) saveCodeMapping(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Project      string `json:"project"`
		RepositoryID string `json:"repositoryId"`
		StackRoot    string `json:"stackRoot"`
		SourceRoot   string `json:"sourceRoot"`
		Branch       string `json:"branch"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	stack, ok1 := cleanRoot(req.StackRoot)
	source, ok2 := cleanRoot(req.SourceRoot)
	source = strings.TrimLeft(source, "/")
	if strings.Contains(source, "..") {
		ok2 = false
	}
	if req.Branch == "" {
		req.Branch = "main"
	}
	repo, err := uuid.Parse(req.RepositoryID)
	if !ok1 || !ok2 || err != nil || !branchPattern.MatchString(req.Branch) || strings.Contains(req.Branch, "..") {
		writeError(w, http.StatusBadRequest, "invalid code mapping")
		return
	}
	ctx := r.Context()
	out := CodeMapping{Project: req.Project, RepositoryID: repo.String(), StackRoot: stack, SourceRoot: source, Branch: req.Branch}
	err = s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		pid, err := projectIDBySlug(ctx, tx, req.Project)
		if err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT name FROM repositories WHERE id = $1`, repo).Scan(&out.Repository); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return &httpError{http.StatusBadRequest, "repository not found"}
			}
			return err
		}
		if idParam := chi.URLParam(r, "mappingID"); idParam != "" {
			id, err := uuid.Parse(idParam)
			if err != nil {
				return pgx.ErrNoRows
			}
			out.ID = id.String()
			tag, err := tx.Exec(ctx, `UPDATE code_mappings SET project_id = $2, repository = $3, stack_root = $4, source_root = $5, branch = $6
				WHERE id = $1`, id, pid, repo, stack, source, req.Branch)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				return pgx.ErrNoRows
			}
		} else {
			id := uuid.New()
			out.ID = id.String()
			if _, err := tx.Exec(ctx, `INSERT INTO code_mappings (id, org_id, project_id, repository, stack_root, source_root, branch)
				VALUES ($1, $2, $3, $4, $5, $6, $7)`, id, orgFrom(ctx).ID, pid, repo, stack, source, req.Branch); err != nil {
				return err
			}
		}
		return audit.Record(ctx, tx, audit.Entry{OrgID: orgFrom(ctx).ID, ActorID: userFrom(ctx).ID, Action: "code_mapping.save", Target: req.Project + ": " + out.Repository, IP: clientIP(r)})
	})
	s.finish(w, r, err, out)
}

func (s *Server) deleteCodeMapping(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "mappingID"))
	if err != nil {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	err = s.db.InScope(r.Context(), scope(r), func(tx pgx.Tx) error {
		tag, err := tx.Exec(r.Context(), `DELETE FROM code_mappings WHERE id = $1`, id)
		if err == nil && tag.RowsAffected() == 0 {
			err = pgx.ErrNoRows
		}
		return err
	})
	s.finish(w, r, err, nil)
}

// --- release commits --------------------------------------------------------------------------------

type commitInput struct {
	ID          string `json:"id"`
	Repository  string `json:"repository"`
	Message     string `json:"message"`
	AuthorName  string `json:"author_name"`
	AuthorEmail string `json:"author_email"`
	Timestamp   string `json:"timestamp"`
	PatchSet    []struct {
		Path string `json:"path"`
		Type string `json:"type"`
	} `json:"patch_set"`
}

// setReleaseCommits: POST /projects/{project}/releases/{release}/commits {"commits": [...]}, newest first.
// Replaces the release's commits. Messages like "Fixes EL-123" resolve that issue.
func (s *Server) setReleaseCommits(w http.ResponseWriter, r *http.Request) {
	release, err := releaseParam(r)
	if err != nil {
		s.finish(w, r, err, nil)
		return
	}
	var req struct {
		Commits []commitInput `json:"commits"`
	}
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if len(req.Commits) == 0 || len(req.Commits) > maxCommits {
		writeError(w, http.StatusBadRequest, "send between 1 and 1000 commits")
		return
	}
	seen := map[string]bool{}
	for i := range req.Commits {
		c := &req.Commits[i]
		if !shaPattern.MatchString(c.ID) {
			writeError(w, http.StatusBadRequest, "commit ids must be hexadecimal SHAs")
			return
		}
		c.ID = strings.ToLower(c.ID)
		if seen[c.ID] {
			writeError(w, http.StatusBadRequest, "duplicate commit "+c.ID)
			return
		}
		seen[c.ID] = true
		if len(c.PatchSet) > maxCommitFiles {
			c.PatchSet = c.PatchSet[:maxCommitFiles]
		}
		c.Repository = cleanText(strings.TrimSpace(c.Repository), 200)
	}
	ctx := r.Context()
	type result struct {
		Commits  int     `json:"commits"`
		Resolved []int64 `json:"resolved"`
	}
	out := result{Resolved: []int64{}}
	err = s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		org := orgFrom(ctx).ID
		pid, err := projectIDBySlug(ctx, tx, chi.URLParam(r, "project"))
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO releases (org_id, project_id, version) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`, org, pid, release); err != nil {
			return err
		}
		repos := map[string]*uuid.UUID{}
		repoFor := func(name string) (*uuid.UUID, error) {
			if name == "" || name == "\x00" {
				return nil, nil
			}
			if id, ok := repos[name]; ok {
				return id, nil
			}
			id := uuid.New()
			// unknown repositories are added without a URL; an admin can add one under Settings → Repositories
			err := tx.QueryRow(ctx, `INSERT INTO repositories (id, org_id, name) VALUES ($1, $2, $3)
				ON CONFLICT (org_id, name) DO UPDATE SET name = EXCLUDED.name RETURNING id`, id, org, name).Scan(&id)
			if err != nil {
				return nil, err
			}
			repos[name] = &id
			return &id, nil
		}
		if _, err := tx.Exec(ctx, `DELETE FROM release_commits WHERE project_id = $1 AND release = $2`, pid, release); err != nil {
			return err
		}
		batch := &pgx.Batch{}
		fixes := map[int64]string{}
		for i, c := range req.Commits {
			repo, err := repoFor(c.Repository)
			if err != nil {
				return err
			}
			var ts *time.Time
			if t, err := time.Parse(time.RFC3339, c.Timestamp); err == nil {
				ts = &t
			}
			files := make([]string, 0, len(c.PatchSet))
			for _, f := range c.PatchSet {
				if p := cleanText(strings.TrimSpace(f.Path), 500); p != "" {
					files = append(files, p)
				}
			}
			msg := cleanText(c.Message, maxCommitMsg)
			for _, m := range fixesPattern.FindAllStringSubmatch(msg, 20) {
				if id, err := strconv.ParseInt(m[1], 10, 64); err == nil {
					if _, ok := fixes[id]; !ok {
						fixes[id] = c.ID
					}
				}
			}
			batch.Queue(`INSERT INTO release_commits (org_id, project_id, release, sha, position, repository, message, author_name, author_email, committed_at, files)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
				org, pid, release, c.ID, i, repo, msg, cleanText(c.AuthorName, 200), cleanText(c.AuthorEmail, 200), ts, files)
		}
		if err := tx.SendBatch(ctx, batch).Close(); err != nil {
			return err
		}
		out.Commits = len(req.Commits)
		ids := make([]int64, 0, len(fixes))
		for id := range fixes {
			ids = append(ids, id)
		}
		sort.Slice(ids, func(a, b int) bool { return ids[a] < ids[b] })
		for _, id := range ids {
			// resolved by the commit: events of releases up to the issue's last one don't reopen it, newer ones do
			var lastRelease string
			err := tx.QueryRow(ctx, `UPDATE issues SET status = 'resolved', resolved_at = now(),
				resolved_in_release = CASE WHEN last_release <> '' AND last_release <> $3 THEN last_release END,
				ignore_until = NULL, ignore_until_times_seen = NULL, ignore_until_escalating = false, ignore_baseline_hourly = NULL
				WHERE id = $1 AND project_id = $2 AND status = 'unresolved' RETURNING last_release`, id, pid, release).Scan(&lastRelease)
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			if err := recordActivity(ctx, tx, org, id, "status", nil, map[string]any{"status": "resolved", "inCommit": fixes[id], "release": release}); err != nil {
				return err
			}
			out.Resolved = append(out.Resolved, id)
		}
		return nil
	})
	s.finish(w, r, err, out)
}

const commitColumns = `c.sha, COALESCE(rp.name, ''), c.message, c.author_name, c.author_email, c.committed_at, c.files,
	COALESCE(rp.url, ''), COALESCE(rp.provider, 'other')`

func scanCommit(row pgx.Row, extra ...any) (Commit, error) {
	var c Commit
	var repoURL, provider string
	err := row.Scan(append([]any{&c.SHA, &c.Repository, &c.Message, &c.AuthorName, &c.AuthorEmail, &c.Timestamp, &c.Files, &repoURL, &provider}, extra...)...)
	c.URL = commitURL(provider, repoURL, c.SHA)
	if c.Files == nil {
		c.Files = []string{}
	}
	return c, err
}

func (s *Server) listReleaseCommits(w http.ResponseWriter, r *http.Request) {
	release, err := releaseParam(r)
	if err != nil {
		s.finish(w, r, err, nil)
		return
	}
	out := []Commit{}
	err = s.db.InScope(r.Context(), scope(r), func(tx pgx.Tx) error {
		pid, err := projectIDBySlug(r.Context(), tx, chi.URLParam(r, "project"))
		if err != nil {
			return err
		}
		rows, err := tx.Query(r.Context(), `SELECT `+commitColumns+` FROM release_commits c LEFT JOIN repositories rp ON rp.id = c.repository
			WHERE c.project_id = $1 AND c.release = $2 ORDER BY c.position LIMIT 1000`, pid, release)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			c, err := scanCommit(rows)
			if err != nil {
				return err
			}
			out = append(out, c)
		}
		return rows.Err()
	})
	s.finish(w, r, err, out)
}

// --- deploys ----------------------------------------------------------------------------------------

// createDeploy: POST /projects/{project}/releases/{release}/deploys {"environment", "name", "url", "dateStarted", "dateFinished"}
func (s *Server) createDeploy(w http.ResponseWriter, r *http.Request) {
	release, err := releaseParam(r)
	if err != nil {
		s.finish(w, r, err, nil)
		return
	}
	var req struct {
		Environment  string `json:"environment"`
		Name         string `json:"name"`
		URL          string `json:"url"`
		DateStarted  string `json:"dateStarted"`
		DateFinished string `json:"dateFinished"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	req.Environment = strings.TrimSpace(req.Environment)
	if req.Environment == "" || len(req.Environment) > 64 || strings.ContainsAny(req.Environment, "\x00\r\n/") {
		writeError(w, http.StatusBadRequest, "environment is required")
		return
	}
	if req.URL != "" {
		u, err := url.Parse(req.URL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || len(req.URL) > 500 {
			writeError(w, http.StatusBadRequest, "url must be an http(s) address")
			return
		}
	}
	d := Deploy{Release: release, Environment: req.Environment, Name: cleanText(req.Name, 200), URL: req.URL, FinishedAt: time.Now().UTC()}
	if t, err := time.Parse(time.RFC3339, req.DateStarted); err == nil {
		d.StartedAt = &t
	}
	if t, err := time.Parse(time.RFC3339, req.DateFinished); err == nil {
		d.FinishedAt = t
	}
	ctx := r.Context()
	err = s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		org := orgFrom(ctx).ID
		pid, err := projectIDBySlug(ctx, tx, chi.URLParam(r, "project"))
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO releases (org_id, project_id, version) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`, org, pid, release); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `INSERT INTO deploys (org_id, project_id, release, environment, name, url, started_at, finished_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING id`, org, pid, release, d.Environment, d.Name, d.URL, d.StartedAt, d.FinishedAt).Scan(&d.ID)
	})
	s.finish(w, r, err, d)
}

func (s *Server) listDeploys(w http.ResponseWriter, r *http.Request) {
	release, err := releaseParam(r)
	if err != nil {
		s.finish(w, r, err, nil)
		return
	}
	out := []Deploy{}
	err = s.db.InScope(r.Context(), scope(r), func(tx pgx.Tx) error {
		pid, err := projectIDBySlug(r.Context(), tx, chi.URLParam(r, "project"))
		if err != nil {
			return err
		}
		rows, err := tx.Query(r.Context(), `SELECT id, release, environment, name, url, started_at, finished_at FROM deploys
			WHERE project_id = $1 AND release = $2 ORDER BY finished_at DESC LIMIT 200`, pid, release)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, pgx.RowToStructByPos[Deploy])
		return err
	})
	if out == nil {
		out = []Deploy{}
	}
	s.finish(w, r, err, out)
}

// --- suspect commits and source links ----------------------------------------------------------------

type eventFrame struct {
	Filename string `json:"filename"`
	AbsPath  string `json:"abs_path"`
	Module   string `json:"module"`
	InApp    *bool  `json:"in_app"`
}

// framePaths returns the in-app frame paths of an event, the crashing frame first.
func framePaths(payload []byte) []string {
	var ev struct {
		Exception struct {
			Values []struct {
				Stacktrace *struct {
					Frames []eventFrame `json:"frames"`
				} `json:"stacktrace"`
			} `json:"values"`
		} `json:"exception"`
	}
	if json.Unmarshal(payload, &ev) != nil {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	vals := ev.Exception.Values
	for i := len(vals) - 1; i >= 0; i-- { // the last exception is the one raised
		st := vals[i].Stacktrace
		if st == nil {
			continue
		}
		for j := len(st.Frames) - 1; j >= 0; j-- { // the last frame is where it happened
			f := st.Frames[j]
			if f.InApp != nil && !*f.InApp {
				continue
			}
			p := normalizePath(f.AbsPath)
			if p == "" {
				p = normalizePath(f.Filename)
			}
			if p != "" && !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	if len(out) > 30 {
		out = out[:30]
	}
	return out
}

// normalizePath strips URL schemes and bundler prefixes so frame paths compare with repository paths.
func normalizePath(p string) string {
	p = strings.ReplaceAll(p, "\\", "/")
	if i := strings.Index(p, "://"); i >= 0 {
		p = p[i+3:]
		if strings.HasPrefix(p, "/") {
			p = p[1:]
		} else if j := strings.Index(p, "/"); j >= 0 && strings.Contains(p[:j], ".") {
			p = p[j+1:] // drop a host
		}
	}
	p = strings.TrimPrefix(p, "~/")
	for strings.HasPrefix(p, "./") {
		p = p[2:]
	}
	if i := strings.IndexAny(p, "?#"); i >= 0 {
		p = p[:i]
	}
	return strings.TrimLeft(p, "/")
}

// pathMatch: a changed file and a frame path refer to the same file when one ends with the other at a
// path boundary and the shorter one has at least a file name.
func pathMatch(file, frame string) bool {
	if file == "" || frame == "" {
		return false
	}
	a, b := file, frame
	if len(a) > len(b) {
		a, b = b, a
	}
	if !strings.HasSuffix(b, a) {
		return false
	}
	return len(a) == len(b) || b[len(b)-len(a)-1] == '/'
}

// SuspectCommit is a commit that changed a file in the issue's stack trace.
type SuspectCommit struct {
	Commit
	Release string `json:"release"`
	Reason  string `json:"reason"` // the matching file
	score   int
}

// SourceLink tells the dashboard how to link frames to files in a repository.
type SourceLink struct {
	Repository string `json:"repository"`
	StackRoot  string `json:"stackRoot"`
	SourceRoot string `json:"sourceRoot"`
	BaseURL    string `json:"baseUrl"`    // files are at BaseURL + SourceRoot + (path without StackRoot)
	LineAnchor string `json:"lineAnchor"` // + line number
}

// issueCommits: GET /issues/{issueID}/commits — suspect commits for the latest event, and code mappings
// for source links.
func (s *Server) issueCommits(w http.ResponseWriter, r *http.Request) {
	id, ok := issueID(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	out := struct {
		Suspects []SuspectCommit `json:"suspects"`
		Links    []SourceLink    `json:"links"`
	}{Suspects: []SuspectCommit{}, Links: []SourceLink{}}
	err := s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		var pid uuid.UUID
		var firstRelease, eventRelease string
		var eid uuid.UUID
		var payload, sealed []byte
		if err := tx.QueryRow(ctx, `SELECT project_id, first_release FROM issues WHERE id = $1`, id).Scan(&pid, &firstRelease); err != nil {
			return err
		}
		err := tx.QueryRow(ctx, `SELECT id, release, payload, payload_ct FROM events WHERE issue_id = $1 ORDER BY received_at DESC LIMIT 1`, id).
			Scan(&eid, &eventRelease, &payload, &sealed)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if sealed != nil && s.keyring != nil {
			if payload, err = s.keyring.Open(ctx, orgFrom(ctx).ID, sealed, eid[:]); err != nil {
				return err
			}
		}

		// source links: newest commit of the event's release per repository, else the mapping's branch
		rows, err := tx.Query(ctx, `SELECT rp.name, rp.url, rp.provider, m.stack_root, m.source_root, m.branch,
				(SELECT c.sha FROM release_commits c WHERE c.project_id = m.project_id AND c.release = $2 AND c.repository = rp.id
				 ORDER BY c.position LIMIT 1)
			FROM code_mappings m JOIN repositories rp ON rp.id = m.repository
			WHERE m.project_id = $1 ORDER BY length(m.stack_root) DESC LIMIT 50`, pid, eventRelease)
		if err != nil {
			return err
		}
		for rows.Next() {
			var l SourceLink
			var repoURL, provider, branch string
			var sha *string
			if err := rows.Scan(&l.Repository, &repoURL, &provider, &l.StackRoot, &l.SourceRoot, &branch, &sha); err != nil {
				rows.Close()
				return err
			}
			ref := branch
			if sha != nil {
				ref = *sha
			}
			if l.BaseURL = blobBase(provider, repoURL, ref); l.BaseURL != "" {
				l.LineAnchor = lineAnchor(provider)
				out.Links = append(out.Links, l)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}

		paths := framePaths(payload)
		if len(paths) == 0 {
			return nil
		}
		// candidate commits: those of the issue's first release and the releases just before it
		release := firstRelease
		if release == "" {
			release = eventRelease
		}
		if release == "" {
			return nil
		}
		rows, err = tx.Query(ctx, `
			WITH rel AS (
				SELECT version FROM releases WHERE project_id = $1
				  AND created_at <= COALESCE((SELECT created_at FROM releases WHERE project_id = $1 AND version = $2), now())
				ORDER BY created_at DESC LIMIT $3
			)
			SELECT `+commitColumns+`, c.release FROM release_commits c LEFT JOIN repositories rp ON rp.id = c.repository
			WHERE c.project_id = $1 AND c.release IN (SELECT version FROM rel)
			ORDER BY c.committed_at DESC NULLS LAST, c.position LIMIT 2000`, pid, release, suspectReleases)
		if err != nil {
			return err
		}
		defer rows.Close()
		bySHA := map[string]bool{}
		for rows.Next() {
			var sc SuspectCommit
			c, err := scanCommit(rows, &sc.Release)
			if err != nil {
				return err
			}
			if bySHA[c.SHA] {
				continue
			}
			sc.Commit = c
			for rank, p := range paths {
				for _, f := range c.Files {
					if pathMatch(normalizePath(f), p) {
						if sc.score == 0 {
							sc.Reason = f
						}
						sc.score += 100 - rank*3
						break
					}
				}
			}
			if sc.score > 0 {
				bySHA[c.SHA] = true
				if len(sc.Files) > 20 {
					sc.Files = sc.Files[:20]
				}
				out.Suspects = append(out.Suspects, sc)
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		sort.SliceStable(out.Suspects, func(a, b int) bool { return out.Suspects[a].score > out.Suspects[b].score })
		if len(out.Suspects) > maxSuspects {
			out.Suspects = out.Suspects[:maxSuspects]
		}
		return nil
	})
	s.finish(w, r, err, out)
}
