package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/errorlenshq/errorlens/internal/audit"
)

// Issue trackers: create a GitHub, GitLab, Jira or Linear issue from an ErrorLens issue, with a link back.

// Integration as listed (never with its token).
type Integration struct {
	ID     string            `json:"id"`
	Kind   string            `json:"kind"`
	Name   string            `json:"name"`
	Config integrationConfig `json:"config"`
}

type integrationConfig struct {
	Repo       string `json:"repo,omitempty"`       // github owner/name, gitlab group/project
	BaseURL    string `json:"baseUrl,omitempty"`    // GitHub Enterprise, self-managed GitLab, Jira site
	ProjectKey string `json:"projectKey,omitempty"` // jira
	IssueType  string `json:"issueType,omitempty"`  // jira, default Bug
	Email      string `json:"email,omitempty"`      // jira account
	TeamID     string `json:"teamId,omitempty"`     // linear
}

var (
	repoPattern       = regexp.MustCompile(`^[A-Za-z0-9_.-]+(/[A-Za-z0-9_.-]+){1,5}$`)
	jiraKeyPattern    = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,19}$`)
	linearTeamPattern = regexp.MustCompile(`^[0-9a-fA-F-]{36}$`)
	tokenPattern      = regexp.MustCompile(`^[\x21-\x7e]{8,512}$`)
)

func (s *Server) cleanBaseURL(raw, def string) (string, error) {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	if raw == "" {
		return def, nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || len(raw) > 300 ||
		(u.Scheme != "https" && !(u.Scheme == "http" && s.cfg.AllowPrivateWebhooks)) {
		return "", errors.New("base URL must be an https:// address")
	}
	return u.String(), nil
}

func (s *Server) listIntegrations(w http.ResponseWriter, r *http.Request) {
	out := []Integration{}
	err := s.db.InScope(r.Context(), scope(r), func(tx pgx.Tx) error {
		rows, err := tx.Query(r.Context(), `SELECT id, kind, name, config FROM integrations ORDER BY kind, lower(name)`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var x Integration
			var id uuid.UUID
			if err := rows.Scan(&id, &x.Kind, &x.Name, &x.Config); err != nil {
				return err
			}
			x.ID = id.String()
			x.Config.Email = "" // not needed by the dashboard
			out = append(out, x)
		}
		return rows.Err()
	})
	s.finish(w, r, err, out)
}

func (s *Server) createIntegration(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Kind   string            `json:"kind"`
		Name   string            `json:"name"`
		Token  string            `json:"token"`
		Config integrationConfig `json:"config"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	bad := func(msg string) { writeError(w, http.StatusBadRequest, msg) }
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Name) > 100 {
		bad("name is required")
		return
	}
	if !tokenPattern.MatchString(req.Token) {
		bad("an API token is required")
		return
	}
	c := req.Config
	var err error
	switch req.Kind {
	case "github":
		if !repoPattern.MatchString(c.Repo) || strings.Count(c.Repo, "/") != 1 {
			bad("repository must be owner/name")
			return
		}
		c = integrationConfig{Repo: c.Repo, BaseURL: c.BaseURL}
		if c.BaseURL, err = s.cleanBaseURL(c.BaseURL, ""); err != nil {
			bad(err.Error())
			return
		}
	case "gitlab":
		if !repoPattern.MatchString(c.Repo) {
			bad("project must be group/name")
			return
		}
		c = integrationConfig{Repo: c.Repo, BaseURL: c.BaseURL}
		if c.BaseURL, err = s.cleanBaseURL(c.BaseURL, "https://gitlab.com"); err != nil {
			bad(err.Error())
			return
		}
	case "jira":
		if !jiraKeyPattern.MatchString(c.ProjectKey) {
			bad("project key must look like OPS")
			return
		}
		if c.Email == "" || len(c.Email) > 200 || !strings.Contains(c.Email, "@") {
			bad("the Jira account's email is required")
			return
		}
		if c.IssueType == "" {
			c.IssueType = "Bug"
		}
		if len(c.IssueType) > 50 {
			bad("invalid issue type")
			return
		}
		c = integrationConfig{ProjectKey: c.ProjectKey, Email: c.Email, IssueType: c.IssueType, BaseURL: c.BaseURL}
		if c.BaseURL == "" {
			bad("the Jira site URL is required, e.g. https://acme.atlassian.net")
			return
		}
		if c.BaseURL, err = s.cleanBaseURL(c.BaseURL, ""); err != nil {
			bad(err.Error())
			return
		}
	case "linear":
		if !linearTeamPattern.MatchString(c.TeamID) {
			bad("team id must be the team's UUID (Linear: Settings → Teams → copy team ID)")
			return
		}
		c = integrationConfig{TeamID: c.TeamID}
	default:
		bad("kind must be github, gitlab, jira or linear")
		return
	}
	ctx := r.Context()
	id := uuid.New()
	secret, sealed := []byte(req.Token), false
	err = s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		if s.keyring != nil {
			ct, err := s.keyring.Seal(ctx, orgFrom(ctx).ID, secret, id[:])
			if err != nil {
				return err
			}
			secret, sealed = ct, true
		}
		if _, err := tx.Exec(ctx, `INSERT INTO integrations (id, org_id, kind, name, config, secret, sealed) VALUES ($1, $2, $3, $4, $5, $6, $7)`,
			id, orgFrom(ctx).ID, req.Kind, req.Name, c, secret, sealed); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{OrgID: orgFrom(ctx).ID, ActorID: userFrom(ctx).ID, Action: "integration.create", Target: req.Kind + ": " + req.Name, IP: clientIP(r)})
	})
	c.Email = ""
	s.finish(w, r, err, Integration{ID: id.String(), Kind: req.Kind, Name: req.Name, Config: c})
}

func (s *Server) deleteIntegration(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "integrationID"))
	if err != nil {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	ctx := r.Context()
	err = s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		var name string
		if err := tx.QueryRow(ctx, `DELETE FROM integrations WHERE id = $1 RETURNING name`, id).Scan(&name); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{OrgID: orgFrom(ctx).ID, ActorID: userFrom(ctx).ID, Action: "integration.delete", Target: name, IP: clientIP(r)})
	})
	s.finish(w, r, err, nil)
}

// IssueLink is an external issue linked to an ErrorLens issue.
type IssueLink struct {
	Kind       string    `json:"kind"`
	ExternalID string    `json:"externalId"`
	URL        string    `json:"url"`
	Title      string    `json:"title"`
	CreatedAt  time.Time `json:"createdAt"`
}

func (s *Server) listIssueLinks(w http.ResponseWriter, r *http.Request) {
	id, ok := issueID(w, r)
	if !ok {
		return
	}
	out := []IssueLink{}
	err := s.db.InScope(r.Context(), scope(r), func(tx pgx.Tx) error {
		rows, err := tx.Query(r.Context(), `SELECT kind, external_id, url, title, created_at FROM issue_links WHERE issue_id = $1 ORDER BY created_at`, id)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, pgx.RowToStructByPos[IssueLink])
		return err
	})
	if out == nil {
		out = []IssueLink{}
	}
	s.finish(w, r, err, out)
}

// createIssueLink: POST /issues/{id}/links {"integrationId"} creates an issue in the tracker; {"url"} links an existing one.
func (s *Server) createIssueLink(w http.ResponseWriter, r *http.Request) {
	id, ok := issueID(w, r)
	if !ok {
		return
	}
	var req struct {
		IntegrationID string `json:"integrationId"`
		URL           string `json:"url"`
		Title         string `json:"title"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	ctx := r.Context()
	var link IssueLink
	if req.URL != "" {
		u, err := url.Parse(req.URL)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || len(req.URL) > 500 {
			writeError(w, http.StatusBadRequest, "url must be an https:// address")
			return
		}
		link = IssueLink{Kind: "link", URL: u.String(), Title: cleanText(req.Title, 200)}
	} else {
		integ, err := uuid.Parse(req.IntegrationID)
		if err != nil {
			writeError(w, http.StatusBadRequest, "choose an integration")
			return
		}
		var kind, title, culprit, level, project string
		var cfg integrationConfig
		var secret []byte
		var sealed bool
		var count int64
		var firstSeen time.Time
		err = s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
			if err := tx.QueryRow(ctx, `SELECT kind, config, secret, sealed FROM integrations WHERE id = $1`, integ).Scan(&kind, &cfg, &secret, &sealed); err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return &httpError{http.StatusBadRequest, "integration not found"}
				}
				return err
			}
			if sealed {
				if s.keyring == nil {
					return errors.New("integration token is encrypted but ERRORLENS_ENCRYPTION_KEY is not set")
				}
				var err error
				if secret, err = s.keyring.Open(ctx, orgFrom(ctx).ID, secret, integ[:]); err != nil {
					return err
				}
			}
			return tx.QueryRow(ctx, `SELECT i.title, i.culprit, i.level, p.slug, i.times_seen, i.first_seen FROM issues i
				JOIN projects p ON p.id = i.project_id WHERE i.id = $1`, id).Scan(&title, &culprit, &level, &project, &count, &firstSeen)
		})
		if err != nil {
			s.finish(w, r, err, nil)
			return
		}
		if req.Title != "" {
			title = req.Title
		}
		title = cleanText(title, 250)
		issueURL := s.cfg.OrgURL(orgFrom(ctx).Slug, fmt.Sprintf("issues/%d", id))
		body := fmt.Sprintf("%s\n\n%s · %s · %d events since %s\n\nErrorLens issue: %s", title, culprit, level, count, firstSeen.UTC().Format("2006-01-02"), issueURL)
		link, err = s.createExternalIssue(ctx, kind, cfg, string(secret), title, body, project)
		if err != nil {
			writeError(w, http.StatusBadGateway, "could not create the issue: "+err.Error())
			return
		}
	}
	err := s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM issues WHERE id = $1)`, id).Scan(&exists); err != nil || !exists {
			return pgx.ErrNoRows
		}
		if err := tx.QueryRow(ctx, `INSERT INTO issue_links (org_id, issue_id, kind, external_id, url, title, created_by) VALUES ($1, $2, $3, $4, $5, $6, $7)
			ON CONFLICT (issue_id, url) DO UPDATE SET title = EXCLUDED.title RETURNING created_at`,
			orgFrom(ctx).ID, id, link.Kind, link.ExternalID, link.URL, link.Title, userFrom(ctx).ID).Scan(&link.CreatedAt); err != nil {
			return err
		}
		u := userFrom(ctx).ID
		return recordActivity(ctx, tx, orgFrom(ctx).ID, id, "linked", &u, map[string]any{"kind": link.Kind, "url": link.URL, "externalId": link.ExternalID})
	})
	s.finish(w, r, err, link)
}

func (s *Server) deleteIssueLink(w http.ResponseWriter, r *http.Request) {
	id, ok := issueID(w, r)
	if !ok {
		return
	}
	u := r.URL.Query().Get("url")
	err := s.db.InScope(r.Context(), scope(r), func(tx pgx.Tx) error {
		tag, err := tx.Exec(r.Context(), `DELETE FROM issue_links WHERE issue_id = $1 AND url = $2`, id, u)
		if err == nil && tag.RowsAffected() == 0 {
			err = pgx.ErrNoRows
		}
		return err
	})
	s.finish(w, r, err, nil)
}

// createExternalIssue calls the tracker's API through the SSRF-safe client.
func (s *Server) createExternalIssue(ctx context.Context, kind string, c integrationConfig, token, title, body, project string) (IssueLink, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	call := func(method, endpoint string, payload any, headers map[string]string, out any) error {
		b, _ := json.Marshal(payload)
		req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(b))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", "ErrorLens")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := s.sender.HTTP.Do(req)
		if err != nil {
			return errors.New(strings.ReplaceAll(err.Error(), token, "<token>"))
		}
		defer resp.Body.Close()
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if resp.StatusCode < 200 || resp.StatusCode > 299 {
			return fmt.Errorf("%s answered %d", kind, resp.StatusCode)
		}
		return json.Unmarshal(data, out)
	}
	switch kind {
	case "github":
		api := "https://api.github.com"
		if c.BaseURL != "" {
			api = c.BaseURL + "/api/v3"
		}
		var out struct {
			Number  int    `json:"number"`
			HTMLURL string `json:"html_url"`
		}
		err := call("POST", api+"/repos/"+c.Repo+"/issues", map[string]any{"title": title, "body": body},
			map[string]string{"Authorization": "Bearer " + token, "X-GitHub-Api-Version": "2022-11-28"}, &out)
		return IssueLink{Kind: kind, ExternalID: fmt.Sprintf("%s#%d", c.Repo, out.Number), URL: out.HTMLURL, Title: title}, safeLink(err, out.HTMLURL)
	case "gitlab":
		var out struct {
			IID    int    `json:"iid"`
			WebURL string `json:"web_url"`
		}
		err := call("POST", c.BaseURL+"/api/v4/projects/"+url.PathEscape(c.Repo)+"/issues", map[string]any{"title": title, "description": body, "labels": "errorlens"},
			map[string]string{"PRIVATE-TOKEN": token}, &out)
		return IssueLink{Kind: kind, ExternalID: fmt.Sprintf("%s#%d", c.Repo, out.IID), URL: out.WebURL, Title: title}, safeLink(err, out.WebURL)
	case "jira":
		var out struct {
			Key string `json:"key"`
		}
		para := func(text string) map[string]any {
			return map[string]any{"type": "paragraph", "content": []any{map[string]any{"type": "text", "text": text}}}
		}
		doc := map[string]any{"type": "doc", "version": 1, "content": []any{}}
		for _, p := range strings.Split(body, "\n\n") {
			if p != "" {
				doc["content"] = append(doc["content"].([]any), para(p))
			}
		}
		req := map[string]any{"fields": map[string]any{"project": map[string]string{"key": c.ProjectKey}, "summary": title,
			"issuetype": map[string]string{"name": c.IssueType}, "description": doc, "labels": []string{"errorlens"}}}
		basic := "Basic " + base64Std(c.Email+":"+token)
		err := call("POST", c.BaseURL+"/rest/api/3/issue", req, map[string]string{"Authorization": basic}, &out)
		if err == nil && !jiraIssueKey.MatchString(out.Key) {
			err = errors.New("jira returned no issue key")
		}
		return IssueLink{Kind: kind, ExternalID: out.Key, URL: c.BaseURL + "/browse/" + out.Key, Title: title}, err
	case "linear":
		var out struct {
			Data struct {
				IssueCreate struct {
					Success bool `json:"success"`
					Issue   struct {
						Identifier string `json:"identifier"`
						URL        string `json:"url"`
					} `json:"issue"`
				} `json:"issueCreate"`
			} `json:"data"`
		}
		q := map[string]any{
			"query":     `mutation($input: IssueCreateInput!) { issueCreate(input: $input) { success issue { identifier url } } }`,
			"variables": map[string]any{"input": map[string]any{"teamId": c.TeamID, "title": title, "description": body}},
		}
		err := call("POST", "https://api.linear.app/graphql", q, map[string]string{"Authorization": token}, &out)
		if err == nil && !out.Data.IssueCreate.Success {
			err = errors.New("linear did not create the issue")
		}
		is := out.Data.IssueCreate.Issue
		return IssueLink{Kind: kind, ExternalID: is.Identifier, URL: is.URL, Title: title}, safeLink(err, is.URL)
	}
	return IssueLink{}, fmt.Errorf("unknown integration %q", kind)
}

var jiraIssueKey = regexp.MustCompile(`^[A-Z][A-Z0-9_]*-[0-9]+$`)

// safeLink refuses links the tracker returned that the dashboard couldn't safely render.
func safeLink(err error, link string) error {
	if err != nil {
		return err
	}
	u, perr := url.Parse(link)
	if perr != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return errors.New("the tracker returned no usable link")
	}
	return nil
}

func base64Std(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
