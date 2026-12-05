package e2e

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestInstanceAdminPanel(t *testing.T) {
	a := newApp(t, false)
	key, seq := a.bootstrap("python")
	a.sendEvent(key, seq, `{"message":"boom","level":"error"}`)
	a.drain()
	dev := a.join("dev@example.com", "admin")

	// Organization admins are not instance administrators.
	for _, p := range []string{"/api/0/admin/overview", "/api/0/admin/users", "/api/0/admin/jobs", "/api/0/admin/audit-log"} {
		if code, _ := dev.req("GET", p, nil); code != 403 {
			t.Fatalf("org admin GET %s = %d", p, code)
		}
	}
	if code, _ := dev.req("POST", "/api/0/admin/plans", map[string]any{"label": "Sneaky", "quota": nil}); code != 403 {
		t.Fatalf("org admin create plan = %d", code)
	}

	code, b := a.req("GET", "/api/0/admin/overview", nil, nil)
	if code != 200 || !strings.Contains(string(b), `"users":2`) {
		t.Fatalf("overview = %d %s", code, b)
	}

	// Users: find dev, look them up.
	_, b = a.req("GET", "/api/0/admin/users?q=dev@", nil, nil)
	var users []struct {
		ID    string
		Email string
	}
	json.Unmarshal(b, &users)
	if len(users) != 1 || users[0].Email != "dev@example.com" {
		t.Fatalf("users = %s", b)
	}
	devID := users[0].ID
	if code, b := a.req("GET", "/api/0/admin/users/"+devID, nil, nil); code != 200 || !strings.Contains(string(b), `"slug":"acme"`) {
		t.Fatalf("user detail = %d %s", code, b)
	}

	// Disabling signs them out, blocks sign-in, and is undone by enabling.
	if code, b := a.req("PUT", "/api/0/admin/users/"+devID, map[string]any{"disabled": true}, nil); code != 204 {
		t.Fatalf("disable = %d %s", code, b)
	}
	if code, _ := dev.req("GET", "/api/0/organizations/acme/projects", nil); code != 401 {
		t.Fatalf("disabled user's session still works: %d", code)
	}
	if code, b := dev.req("POST", "/api/0/auth/login", map[string]string{"email": "dev@example.com", "password": "a long password!"}); code != 403 {
		t.Fatalf("disabled login = %d %s", code, b)
	}
	a.req("PUT", "/api/0/admin/users/"+devID, map[string]any{"disabled": false}, nil)
	if code, b := dev.req("POST", "/api/0/auth/login", map[string]string{"email": "dev@example.com", "password": "a long password!"}); code != 200 && code != 204 {
		t.Fatalf("enabled login = %d %s", code, b)
	}

	// An administrator can't lock themself out.
	_, b = a.req("GET", "/api/0/auth/me", nil, nil)
	var me struct{ User struct{ ID string } }
	json.Unmarshal(b, &me)
	if code, _ := a.req("PUT", "/api/0/admin/users/"+me.User.ID, map[string]any{"disabled": true}, nil); code != 400 {
		t.Fatalf("self disable = %d", code)
	}
	// Granting administration needs the caller's password.
	if code, _ := a.req("PUT", "/api/0/admin/users/"+devID, map[string]any{"isSuperuser": true, "password": "wrong"}, nil); code != 400 {
		t.Fatalf("grant admin with a wrong password = %d", code)
	}
	if code, b := a.req("PUT", "/api/0/admin/users/"+devID, map[string]any{"isSuperuser": true, "password": "a long password!"}, nil); code != 204 {
		t.Fatalf("grant admin = %d %s", code, b)
	}
	if code, _ := dev.req("GET", "/api/0/admin/overview", nil); code != 200 {
		t.Fatalf("granted admin can't see the panel: %d", code)
	}
	a.req("PUT", "/api/0/admin/users/"+devID, map[string]any{"isSuperuser": false}, nil)
	// Losing administration signs them out.
	if code, _ := dev.req("GET", "/api/0/admin/overview", nil); code != 401 {
		t.Fatalf("revoked admin session = %d", code)
	}
	dev.req("POST", "/api/0/auth/login", map[string]string{"email": "dev@example.com", "password": "a long password!"})

	// Plans: create, assign, edit (orgs follow the limit), refuse deleting while in use.
	code, b = a.req("POST", "/api/0/admin/plans", map[string]any{"label": "Agency 50k", "quota": 50000, "note": "for agencies"}, nil)
	if code != 200 || !strings.Contains(string(b), `"agency-50k"`) {
		t.Fatalf("create plan = %d %s", code, b)
	}
	if code, _ := a.req("POST", "/api/0/admin/plans", map[string]any{"id": "self-hosted", "label": "x"}, nil); code != 409 {
		t.Fatalf("plan with a built-in id = %d", code)
	}
	if code, _ := a.req("POST", "/api/0/admin/plans", map[string]any{"label": "Agency 50k"}, nil); code != 409 {
		t.Fatalf("duplicate plan = %d", code)
	}
	_, b = a.req("GET", "/api/0/admin/organizations", nil, nil)
	var orgs []struct {
		ID    string
		Slug  string
		Plan  string
		Quota *int64
	}
	json.Unmarshal(b, &orgs)
	orgID := orgs[0].ID
	if code, b := a.req("PUT", "/api/0/admin/organizations/"+orgID, map[string]any{"plan": "agency-50k"}, nil); code != 200 {
		t.Fatalf("assign custom plan = %d %s", code, b)
	}
	a.req("PUT", "/api/0/admin/plans/agency-50k", map[string]any{"label": "Agency", "quota": 75000}, nil)
	_, b = a.req("GET", "/api/0/admin/organizations/"+orgID, nil, nil)
	if !strings.Contains(string(b), `"plan":"agency-50k"`) || !strings.Contains(string(b), `"quota":75000`) {
		t.Fatalf("org after plan edit = %s", b)
	}
	if code, _ := a.req("DELETE", "/api/0/admin/plans/agency-50k", nil, nil); code != 409 {
		t.Fatalf("delete plan in use = %d", code)
	}
	if code, _ := a.req("DELETE", "/api/0/admin/plans/self-hosted", nil, nil); code != 404 {
		t.Fatalf("delete built-in plan = %d", code)
	}
	a.req("PUT", "/api/0/admin/organizations/"+orgID, map[string]any{"plan": "self-hosted"}, nil)
	if code, _ := a.req("DELETE", "/api/0/admin/plans/agency-50k", nil, nil); code != 204 {
		t.Fatalf("delete unused plan = %d", code)
	}

	// Suspension closes the organization for its members until lifted.
	if code, b := a.req("POST", "/api/0/admin/organizations/"+orgID+"/suspend", map[string]any{"suspended": true, "reason": "unpaid"}, nil); code != 204 {
		t.Fatalf("suspend = %d %s", code, b)
	}
	if code, b := dev.req("GET", "/api/0/organizations/acme/projects", nil); code != 403 || !strings.Contains(string(b), "suspended") {
		t.Fatalf("suspended org = %d %s", code, b)
	}
	a.req("POST", "/api/0/admin/organizations/"+orgID+"/suspend", map[string]any{"suspended": false}, nil)
	if code, _ := dev.req("GET", "/api/0/organizations/acme/projects", nil); code != 200 {
		t.Fatalf("unsuspended org = %d", code)
	}

	// Jobs and the audit log.
	if code, b := a.req("GET", "/api/0/admin/jobs", nil, nil); code != 200 || !strings.Contains(string(b), `"failed":[]`) {
		t.Fatalf("jobs = %d %s", code, b)
	}
	if code, b := a.req("POST", "/api/0/admin/jobs/retry", map[string]any{}, nil); code != 200 || !strings.Contains(string(b), `"count":0`) {
		t.Fatalf("retry = %d %s", code, b)
	}
	_, b = a.req("GET", "/api/0/admin/audit-log?action=admin.", nil, nil)
	for _, want := range []string{"admin.user_disable", "admin.superuser_grant", "admin.plan_create", "admin.org_suspend"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("audit log lacks %s", want)
		}
	}

	// Deleting a user and an organization needs the slug typed out.
	if code, b := a.req("POST", "/api/0/admin/users/"+devID+"/delete", map[string]any{"password": "a long password!"}, nil); code != 204 {
		t.Fatalf("delete user = %d %s", code, b)
	}
	if code, _ := a.req("POST", "/api/0/admin/organizations/"+orgID+"/delete", map[string]any{"confirm": "nope", "password": "a long password!"}, nil); code != 400 {
		t.Fatalf("delete org without slug = %d", code)
	}
	if code, b := a.req("POST", "/api/0/admin/organizations/"+orgID+"/delete", map[string]any{"confirm": "acme", "password": "a long password!"}, nil); code != 204 {
		t.Fatalf("delete org = %d %s", code, b)
	}
	if code, _ := a.req("GET", "/api/0/organizations/acme/projects", nil, nil); code != 404 {
		t.Fatalf("deleted org still opens: %d", code)
	}
}
