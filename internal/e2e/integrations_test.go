package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestIssueTrackerIntegrations(t *testing.T) {
	var got struct {
		Path, Auth string
		Body       map[string]any
	}
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got.Path, got.Auth = r.URL.Path, r.Header.Get("Authorization")
		json.Unmarshal(b, &got.Body)
		w.WriteHeader(201)
		fmt.Fprint(w, `{"number":7,"html_url":"https://github.example/acme/api/issues/7"}`)
	}))
	defer gh.Close()

	a := newCloudApp(t, map[string]string{"ERRORLENS_ALLOW_PRIVATE_WEBHOOKS": "true"}, nil)
	key, seq := a.bootstrap("python")
	a.sendEvent(key, seq, `{"message":"boom","level":"error"}`)
	a.drain()
	var issue int64
	a.db.Pool.QueryRow(context.Background(), `SELECT id FROM issues LIMIT 1`).Scan(&issue)

	if code, _ := a.req("POST", "/api/0/organizations/acme/integrations", map[string]any{"kind": "github", "name": "x", "token": "ghp_secret123456",
		"config": map[string]string{"repo": "../../etc"}}, nil); code != 400 {
		t.Errorf("bad repo = %d", code)
	}
	code, b := a.req("POST", "/api/0/organizations/acme/integrations", map[string]any{"kind": "github", "name": "API repo", "token": "ghp_secret123456",
		"config": map[string]string{"repo": "acme/api", "baseUrl": gh.URL}}, nil)
	var integ struct{ ID string }
	json.Unmarshal(b, &integ)
	if code != 200 || integ.ID == "" {
		t.Fatalf("create integration = %d %s", code, b)
	}
	_, b = a.req("GET", "/api/0/organizations/acme/integrations", nil, nil)
	if strings.Contains(string(b), "ghp_secret") {
		t.Fatalf("token listed: %s", b)
	}

	code, b = a.req("POST", fmt.Sprintf("/api/0/organizations/acme/issues/%d/links", issue), map[string]string{"integrationId": integ.ID}, nil)
	if code != 200 || !strings.Contains(string(b), `"externalId":"acme/api#7"`) {
		t.Fatalf("create issue = %d %s", code, b)
	}
	if got.Path != "/api/v3/repos/acme/api/issues" || got.Auth != "Bearer ghp_secret123456" || got.Body["title"] != "boom" ||
		!strings.Contains(fmt.Sprint(got.Body["body"]), fmt.Sprintf("/issues/%d", issue)) {
		t.Errorf("github request = %+v", got)
	}
	if code, _ := a.req("POST", fmt.Sprintf("/api/0/organizations/acme/issues/%d/links", issue), map[string]string{"url": "javascript:alert(1)"}, nil); code != 400 {
		t.Errorf("javascript link = %d", code)
	}
	_, b = a.req("GET", fmt.Sprintf("/api/0/organizations/acme/issues/%d/links", issue), nil, nil)
	if !strings.Contains(string(b), "https://github.example/acme/api/issues/7") {
		t.Errorf("links = %s", b)
	}
}
