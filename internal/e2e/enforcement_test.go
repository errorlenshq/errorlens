package e2e

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// The operator panel (part of the website) changes these columns directly; the server must honor them.
func TestDisabledAccountsAndSuspendedOrganizations(t *testing.T) {
	a := newApp(t, false)
	a.bootstrap("python")
	dev := a.join("dev@example.com", "admin")
	ctx := context.Background()

	_, b := dev.req("POST", "/api/0/organizations/acme/tokens", map[string]string{"name": "CI", "role": "member"})
	var tok struct{ Token string }
	json.Unmarshal(b, &tok)
	if tok.Token == "" {
		t.Fatalf("token = %s", b)
	}
	withToken := func() int {
		code, _ := a.req("GET", "/api/0/organizations/acme/projects", nil, map[string]string{"Authorization": "Bearer " + tok.Token, "Cookie": ""})
		return code
	}
	if code := withToken(); code != 200 {
		t.Fatalf("token before = %d", code)
	}

	// Disabled: the session, the API token and new sign-ins all stop working.
	a.db.Pool.Exec(ctx, `UPDATE users SET disabled_at = now() WHERE email = 'dev@example.com'`)
	if code, _ := dev.req("GET", "/api/0/organizations/acme/projects", nil); code != 401 {
		t.Fatalf("disabled session = %d", code)
	}
	if code := withToken(); code != 401 {
		t.Fatalf("disabled user's token = %d", code)
	}
	if code, b := dev.req("POST", "/api/0/auth/login", map[string]string{"email": "dev@example.com", "password": "a long password!"}); code != 403 {
		t.Fatalf("disabled login = %d %s", code, b)
	}
	a.db.Pool.Exec(ctx, `UPDATE users SET disabled_at = NULL WHERE email = 'dev@example.com'`)
	if code, _ := dev.req("POST", "/api/0/auth/login", map[string]string{"email": "dev@example.com", "password": "a long password!"}); code >= 300 {
		t.Fatalf("enabled login = %d", code)
	}

	// Suspended: members and tokens are refused; lifting it restores access.
	a.db.Pool.Exec(ctx, `UPDATE organizations SET suspended_at = now() WHERE slug = 'acme'`)
	if code, b := dev.req("GET", "/api/0/organizations/acme/projects", nil); code != 403 || !strings.Contains(string(b), "suspended") {
		t.Fatalf("suspended org = %d %s", code, b)
	}
	if code := withToken(); code != 403 {
		t.Fatalf("suspended org with token = %d", code)
	}
	a.db.Pool.Exec(ctx, `UPDATE organizations SET suspended_at = NULL WHERE slug = 'acme'`)
	if code, _ := dev.req("GET", "/api/0/organizations/acme/projects", nil); code != 200 {
		t.Fatalf("unsuspended org = %d", code)
	}
}
