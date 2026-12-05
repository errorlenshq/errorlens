package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestCommitsDeploysAndSuspects(t *testing.T) {
	a := newApp(t, false)
	key, seq := a.bootstrap("python")
	_, body := a.req("POST", "/api/0/organizations/acme/tokens", map[string]any{"name": "CI", "role": "member", "scopes": []string{"releases:write"}}, nil)
	var tok struct{ Token string }
	json.Unmarshal(body, &tok)
	ci := map[string]string{"Authorization": "Bearer " + tok.Token}

	a.sendEvent(key, seq, oneLine(`{"event_id":"aa000000000000000000000000000001","release":"api@2","platform":"python",
		"exception":{"values":[{"type":"KeyError","value":"x","stacktrace":{"frames":[
		{"filename":"app/main.py","abs_path":"/srv/app/main.py","function":"run","lineno":3,"in_app":true},
		{"filename":"app/orders.py","abs_path":"/srv/app/orders.py","function":"total","lineno":42,"in_app":true},
		{"filename":"requests/api.py","abs_path":"/usr/lib/python3/requests/api.py","function":"get","lineno":9,"in_app":false}]}}]}}`))
	a.drain()
	var issue int64
	a.db.Pool.QueryRow(context.Background(), `SELECT id FROM issues LIMIT 1`).Scan(&issue)

	commits := map[string]any{"commits": []map[string]any{
		{"id": "1111111111111111111111111111111111111111", "repository": "acme/api", "message": "Refactor orders total", "author_name": "Ann",
			"author_email": "ann@example.com", "timestamp": "2026-12-01T10:00:00Z", "patch_set": []map[string]string{{"path": "app/orders.py", "type": "M"}}},
		{"id": "2222222222222222222222222222222222222222", "repository": "acme/api", "message": "Docs", "patch_set": []map[string]string{{"path": "README.md", "type": "M"}}},
		{"id": "3333333333333333333333333333333333333333", "repository": "acme/api", "message": "Touch the entry point", "patch_set": []map[string]string{{"path": "app/main.py", "type": "M"}}},
	}}
	path := "/api/0/organizations/acme/projects/web/releases/api@2/"
	if code, b := a.req("POST", path+"commits", commits, ci); code != 200 {
		t.Fatalf("set commits = %d %s", code, b)
	}
	if code, b := a.req("POST", path+"commits", map[string]any{"commits": []map[string]any{{"id": "not-a-sha"}}}, ci); code != 400 {
		t.Fatalf("bad sha = %d %s", code, b)
	}
	if code, b := a.req("POST", path+"deploys", map[string]string{"environment": "production", "url": "javascript:alert(1)"}, ci); code != 400 {
		t.Fatalf("bad deploy url = %d %s", code, b)
	}
	if code, b := a.req("POST", path+"deploys", map[string]string{"environment": "production", "name": "#42"}, ci); code != 200 {
		t.Fatalf("deploy = %d %s", code, b)
	}
	// the releases:write token can't manage repositories
	if code, _ := a.req("POST", "/api/0/organizations/acme/repositories", map[string]string{"url": "https://github.com/acme/api"}, ci); code != 403 {
		t.Fatalf("token repo write = %d", code)
	}

	// repository URL (only https), then a code mapping
	if code, _ := a.req("POST", "/api/0/organizations/acme/repositories", map[string]string{"name": "x", "url": "http://evil.example/x"}, nil); code != 400 {
		t.Fatalf("http repo url = %d", code)
	}
	_, b := a.req("GET", "/api/0/organizations/acme/repositories", nil, nil)
	var repos []struct{ ID, Name, URL string }
	json.Unmarshal(b, &repos)
	if len(repos) != 1 || repos[0].Name != "acme/api" {
		t.Fatalf("repos = %s", b)
	}
	if code, b := a.req("PUT", "/api/0/organizations/acme/repositories/"+repos[0].ID, map[string]string{"name": "acme/api", "url": "https://github.com/acme/api.git"}, nil); code != 200 {
		t.Fatalf("repo url = %d %s", code, b)
	}
	if code, b := a.req("POST", "/api/0/organizations/acme/code-mappings", map[string]string{"project": "web", "repositoryId": repos[0].ID,
		"stackRoot": "/srv/", "sourceRoot": "src/", "branch": "main"}, nil); code != 200 {
		t.Fatalf("mapping = %d %s", code, b)
	}
	if code, _ := a.req("POST", "/api/0/organizations/acme/code-mappings", map[string]string{"project": "web", "repositoryId": repos[0].ID,
		"sourceRoot": "../etc"}, nil); code != 400 {
		t.Fatalf("mapping with .. = %d", code)
	}

	_, b = a.req("GET", fmt.Sprintf("/api/0/organizations/acme/issues/%d/commits", issue), nil, nil)
	var res struct {
		Suspects []struct{ SHA, Reason, URL, Release string }
		Links    []struct{ BaseURL, StackRoot, SourceRoot string }
	}
	json.Unmarshal(b, &res)
	if len(res.Suspects) != 2 || res.Suspects[0].SHA != "1111111111111111111111111111111111111111" || res.Suspects[0].Reason != "app/orders.py" ||
		res.Suspects[0].URL != "https://github.com/acme/api/commit/1111111111111111111111111111111111111111" || res.Suspects[1].Reason != "app/main.py" {
		t.Errorf("suspects = %s", b)
	}
	if len(res.Links) != 1 || res.Links[0].BaseURL != "https://github.com/acme/api/blob/1111111111111111111111111111111111111111/" {
		t.Errorf("links = %s", b)
	}

	_, b = a.req("GET", "/api/0/organizations/acme/releases", nil, nil)
	if !strings.Contains(string(b), `"commits":3`) || !strings.Contains(string(b), `"deployEnv":"production"`) {
		t.Errorf("releases = %s", b)
	}

	// "Fixes EL-<id>" in a later release resolves the issue
	fix := map[string]any{"commits": []map[string]any{{"id": "4444444444444444444444444444444444444444", "message": fmt.Sprintf("Guard the key\n\nFixes EL-%d", issue)}}}
	_, b = a.req("POST", "/api/0/organizations/acme/projects/web/releases/api@3/commits", fix, ci)
	if !strings.Contains(string(b), fmt.Sprintf(`"resolved":[%d]`, issue)) {
		t.Fatalf("fix = %s", b)
	}
	var status string
	var inRelease *string
	a.db.Pool.QueryRow(context.Background(), `SELECT status, resolved_in_release FROM issues WHERE id = $1`, issue).Scan(&status, &inRelease)
	if status != "resolved" || inRelease == nil || *inRelease != "api@2" {
		t.Errorf("issue after fix = %s %v", status, inRelease)
	}
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(s, "\n", " ")), " ")
}
