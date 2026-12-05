package e2e

import (
	"archive/zip"
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/errorlenshq/errorlens/internal/api"
	"github.com/errorlenshq/errorlens/internal/queue"
)

func TestExportDeleteOrgAndCloseAccount(t *testing.T) {
	a := newApp(t, false)
	key, seq := a.bootstrap("python")
	a.sendEvent(key, seq, `{"message":"exported boom","level":"error"}`)
	a.drain()
	dev := a.join("dev@example.com", "member")

	if code, _ := dev.req("GET", "/api/0/organizations/acme/export", nil); code != 403 {
		t.Fatalf("member export = %d", code)
	}
	code, b := a.req("GET", "/api/0/organizations/acme/export", nil, nil)
	if code != 200 {
		t.Fatalf("export = %d %s", code, b)
	}
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for _, f := range zr.File {
		rc, _ := f.Open()
		c, _ := io.ReadAll(rc)
		files[f.Name] = string(c)
	}
	if !strings.Contains(files["events.jsonl"], "exported boom") || !strings.Contains(files["members.jsonl"], "dev@example.com") {
		t.Errorf("export files: %v", keys(files))
	}
	if strings.Contains(files["project_keys.jsonl"], `"secret_key"`) || strings.Contains(files["api_tokens.jsonl"], "token_hash") {
		t.Errorf("secrets exported")
	}

	// The owner can't close their account while they alone own an organization.
	if code, b := a.req("POST", "/api/0/auth/account/close", map[string]string{"password": "a long password!"}, nil); code != 409 {
		t.Fatalf("sole owner close = %d %s", code, b)
	}
	// Members can.
	if code, b := dev.req("POST", "/api/0/auth/account/close", map[string]string{"password": "wrong"}); code != 400 {
		t.Fatalf("wrong password = %d %s", code, b)
	}
	if code, b := dev.req("POST", "/api/0/auth/account/close", map[string]string{"password": "a long password!"}); code != 204 {
		t.Fatalf("close = %d %s", code, b)
	}
	if code, _ := a.req("POST", "/api/0/auth/login", map[string]string{"email": "dev@example.com", "password": "a long password!"}, nil); code == 200 {
		t.Errorf("closed account can still sign in")
	}

	if code, _ := a.req("POST", "/api/0/organizations/acme/delete", map[string]string{"confirm": "nope", "password": "a long password!"}, nil); code != 400 {
		t.Fatalf("delete without confirmation = %d", code)
	}
	if code, b := a.req("POST", "/api/0/organizations/acme/delete", map[string]string{"confirm": "acme", "password": "a long password!"}, nil); code != 204 {
		t.Fatalf("delete = %d %s", code, b)
	}
	if code, _ := a.req("GET", "/api/0/organizations/acme/projects", nil, nil); code != 404 {
		t.Errorf("deleted org still open: %d", code)
	}
	var orgID string
	a.db.Pool.QueryRow(t.Context(), `SELECT id::text FROM organizations`).Scan(&orgID)
	if err := api.PurgeOrg(a.db)(t.Context(), queue.Job{Payload: []byte(`{"org":"` + orgID + `"}`)}); err != nil {
		t.Fatal(err)
	}
	var n int
	a.db.Pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM organizations) + (SELECT count(*) FROM events) + (SELECT count(*) FROM issues)`).Scan(&n)
	if n != 0 {
		t.Errorf("%d rows left after purge", n)
	}
}

func keys(m map[string]string) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}
