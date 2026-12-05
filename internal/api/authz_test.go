package api_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/errorlenshq/errorlens/internal/db"
)

// world is two organizations with a person in every role, and IDs of things in each.
type world struct {
	t                                 *testing.T
	newClient                         func() *client
	d                                 *db.DB
	owner, admin, member, viewer, out *client // out: admin of "beta", not a member of "acme"
	anon                              *client
	ids                               map[string]string // userID per email, and fixture IDs
}

// join invites email to org with role (as inviter) and accepts as a new account; returns the signed-in client.
func (w *world) join(inviter *client, org, email, role string) *client {
	w.t.Helper()
	code, inv, _ := inviter.do("POST", "/api/0/organizations/"+org+"/members", map[string]string{"email": email, "role": role})
	if code != 201 {
		w.t.Fatalf("invite %s = %d %v", email, code, inv)
	}
	link := inv["link"].(string)
	c := w.newClient()
	if code, body, _ := c.do("POST", "/api/0/invitations/"+link[strings.LastIndex(link, "/")+1:]+"/accept", map[string]string{"name": email, "password": pw}); code != 200 {
		w.t.Fatalf("accept %s = %d %v", email, code, body)
	}
	return c
}

func (w *world) memberID(org, email string) string {
	w.t.Helper()
	_, body, _ := w.owner.do("GET", "/api/0/organizations/"+org+"/members", nil)
	for _, m := range body["members"].([]any) {
		mm := m.(map[string]any)
		if mm["email"] == email {
			return mm["userId"].(string)
		}
	}
	w.t.Fatalf("no member %s in %s", email, org)
	return ""
}

func newWorld(t *testing.T) *world {
	t.Helper()
	_, newClient, d := newEnvDB(t, nil, nil)
	w := &world{t: t, newClient: newClient, d: d, anon: newClient(), ids: map[string]string{}}
	w.owner = setupOwner(t, newClient)
	w.admin = w.join(w.owner, "acme", "admin@example.com", "admin")
	w.member = w.join(w.owner, "acme", "member@example.com", "member")
	w.viewer = w.join(w.owner, "acme", "viewer@example.com", "viewer")
	if code, body, _ := w.owner.do("POST", "/api/0/organizations", map[string]string{"name": "Beta"}); code != 201 {
		t.Fatalf("create beta = %d %v", code, body)
	}
	w.out = w.join(w.owner, "beta", "out@example.com", "admin")
	// the owner leaves beta's administration to "out": out is beta's only other admin; owner stays owner of both

	// Fixtures in acme.
	mustDo(t, w.owner, 201, "POST", "/api/0/organizations/acme/projects", map[string]string{"name": "Web", "platform": "python"})
	_, ch, _ := w.owner.do("POST", "/api/0/organizations/acme/alerts/channels", map[string]any{"kind": "webhook", "name": "Ops", "url": "https://hooks.example.com/x"})
	w.ids["channel"] = ch["id"].(string)
	_, mon, _ := w.owner.do("POST", "/api/0/organizations/acme/monitors", map[string]any{"project": "web", "name": "Nightly", "kind": "cron", "schedule": "0 3 * * *"})
	w.ids["monitor"] = mon["id"].(string)
	_, tok, _ := w.owner.do("POST", "/api/0/organizations/acme/tokens", map[string]string{"name": "CI", "role": "admin"})
	w.ids["tokenID"], w.ids["token"] = tok["id"].(string), tok["token"].(string)
	_, proj, _ := w.owner.do("GET", "/api/0/organizations/acme/projects/web/", nil)
	w.ids["key"] = proj["keys"].([]any)[0].(map[string]any)["id"].(string)

	var orgID, projectID uuid.UUID
	var issueID int64
	err := d.System(context.Background(), func(tx pgx.Tx) error {
		if err := tx.QueryRow(context.Background(), `SELECT o.id, p.id FROM organizations o JOIN projects p ON p.org_id = o.id WHERE o.slug = 'acme' AND p.slug = 'web'`).Scan(&orgID, &projectID); err != nil {
			return err
		}
		return tx.QueryRow(context.Background(), `INSERT INTO issues (org_id, project_id, hash, title, first_seen, last_seen)
			VALUES ($1, $2, 'h1', 'KeyError: order_id', now(), now()) RETURNING id`, orgID, projectID).Scan(&issueID)
	})
	if err != nil {
		t.Fatal(err)
	}
	w.ids["issue"] = fmt.Sprint(issueID)
	w.ids["memberUser"] = w.memberID("acme", "member@example.com")
	w.ids["ownerUser"] = w.memberID("acme", "owner@example.com")
	return w
}

func mustDo(t *testing.T, c *client, want int, method, path string, body any) map[string]any {
	t.Helper()
	code, resp, _ := c.do(method, path, body)
	if code != want {
		t.Fatalf("%s %s = %d %v, want %d", method, path, code, resp, want)
	}
	return resp
}

// Every role, a member of another organization and a signed-out visitor, against each route.
func TestAuthorizationMatrix(t *testing.T) {
	w := newWorld(t)
	acme := "/api/0/organizations/acme"
	who := []struct {
		name string
		c    *client
		rank int // 4 owner, 3 admin, 2 member, 1 viewer, 0 not in acme, -1 signed out
	}{{"owner", w.owner, 4}, {"admin", w.admin, 3}, {"member", w.member, 2}, {"viewer", w.viewer, 1}, {"outsider", w.out, 0}, {"anonymous", w.anon, -1}}

	type route struct {
		method, path string
		body         any
		need         int // lowest rank allowed
	}
	n := 0
	newProject := func() any { n++; return map[string]string{"name": fmt.Sprintf("p%d", n), "platform": "python"} }
	routes := []route{
		{"GET", "/projects", nil, 1},
		{"GET", "/issues", nil, 1},
		{"GET", "/issues/" + w.ids["issue"], nil, 1},
		{"GET", "/issues/" + w.ids["issue"] + "/events", nil, 1},
		{"GET", "/logs", nil, 1},
		{"GET", "/performance", nil, 1},
		{"GET", "/transactions", nil, 1},
		{"GET", "/monitors", nil, 1},
		{"GET", "/monitors/" + w.ids["monitor"], nil, 1},
		{"GET", "/releases", nil, 1},
		{"GET", "/members", nil, 1},
		{"PUT", "/issues/" + w.ids["issue"], map[string]string{"status": "unresolved"}, 2},
		{"GET", "/audit-log", nil, 3},
		{"GET", "/projects/web/", nil, 3},
		{"GET", "/alerts/channels", nil, 3},
		{"GET", "/alerts/rules", nil, 3},
		{"GET", "/alerts/history", nil, 3},
		{"GET", "/tokens", nil, 3},
		{"POST", "/projects", newProject, 3},
	}
	for _, rt := range routes {
		for _, p := range who {
			b := rt.body
			if f, ok := b.(func() any); ok {
				b = f()
			}
			code, body, _ := p.c.do(rt.method, acme+rt.path, b)
			var want []int
			switch {
			case p.rank == -1:
				want = []int{401}
			case p.rank == 0:
				want = []int{404} // the organization doesn't exist for them
			case p.rank < rt.need:
				want = []int{403}
			default:
				want = []int{200, 201, 204}
			}
			ok := false
			for _, c := range want {
				ok = ok || code == c
			}
			if !ok {
				t.Errorf("%s %s %s = %d %v, want %v", p.name, rt.method, rt.path, code, body, want)
			}
		}
	}
	// Billing belongs to owners only.
	for _, p := range who[1:4] {
		if code, _, _ := p.c.do("GET", acme+"/billing", nil); code != 403 {
			t.Errorf("%s billing = %d, want 403", p.name, code)
		}
	}
	// The server has no instance administration API at all (the operator panel lives on the website), not even
	// for the first account.
	for _, p := range who {
		if code, _, _ := p.c.do("GET", "/api/0/admin/organizations", nil); code != 404 && code != 401 {
			t.Errorf("%s instance admin = %d", p.name, code)
		}
	}
}

// Another organization's admin can't reach acme's things by ID through their own organization's URLs.
func TestNoCrossOrganizationAccessByID(t *testing.T) {
	w := newWorld(t)
	beta := "/api/0/organizations/beta"
	mustDo(t, w.out, 201, "POST", beta+"/projects", map[string]string{"name": "Api", "platform": "python"})
	attempts := []struct {
		method, path string
		body         any
	}{
		{"GET", "/issues/" + w.ids["issue"], nil},
		{"PUT", "/issues/" + w.ids["issue"], map[string]string{"status": "resolved"}},
		{"GET", "/issues/" + w.ids["issue"] + "/events", nil},
		{"GET", "/projects/web/", nil},
		{"PUT", "/projects/web/", map[string]any{"name": "pwned"}},
		{"DELETE", "/projects/web/", nil},
		{"PUT", "/projects/api/keys/" + w.ids["key"], map[string]any{"active": false}},
		{"PUT", "/alerts/channels/" + w.ids["channel"], map[string]any{"kind": "webhook", "name": "x", "url": "https://evil.example/x"}},
		{"DELETE", "/alerts/channels/" + w.ids["channel"], nil},
		{"POST", "/alerts/channels/" + w.ids["channel"] + "/test", nil},
		{"GET", "/monitors/" + w.ids["monitor"], nil},
		{"DELETE", "/monitors/" + w.ids["monitor"], nil},
		{"DELETE", "/tokens/" + w.ids["tokenID"], nil},
		{"PUT", "/members/" + w.ids["memberUser"], map[string]string{"role": "viewer"}},
		{"DELETE", "/members/" + w.ids["memberUser"], nil},
		{"DELETE", "/members/" + w.ids["ownerUser"], nil},
	}
	for _, a := range attempts {
		code, body, _ := w.out.do(a.method, beta+a.path, a.body)
		if code < 400 || code == 500 {
			t.Errorf("beta admin %s %s = %d %v", a.method, a.path, code, body)
		}
	}
	// Everything in acme is untouched.
	is := mustDo(t, w.owner, 200, "GET", "/api/0/organizations/acme/issues/"+w.ids["issue"], nil)
	if st := is["issue"].(map[string]any)["status"]; st != "unresolved" {
		t.Errorf("acme issue changed: status %v", st)
	}
	proj := mustDo(t, w.owner, 200, "GET", "/api/0/organizations/acme/projects/web/", nil)
	if proj["name"] != "Web" || proj["keys"].([]any)[0].(map[string]any)["active"] != true {
		t.Errorf("acme project changed: %v", proj)
	}
	mustDo(t, w.owner, 200, "GET", "/api/0/organizations/acme/monitors/"+w.ids["monitor"], nil)
	chans := mustDo(t, w.owner, 200, "GET", "/api/0/organizations/acme/alerts/channels", nil)
	_ = chans
	if w.memberID("acme", "member@example.com") == "" {
		t.Error("acme member removed")
	}
	// acme's token works only in acme.
	tok := w.newClient()
	if code, _, _ := tok.do("GET", beta+"/issues", nil, "Authorization", "Bearer "+w.ids["token"]); code != 404 {
		t.Errorf("acme token in beta = %d", code)
	}
}

// Role changes: who may promote, demote and remove whom.
func TestRoleChangesCantEscalate(t *testing.T) {
	w := newWorld(t)
	acme := "/api/0/organizations/acme/members/"
	adminID := w.memberID("acme", "admin@example.com")
	viewerID := w.memberID("acme", "viewer@example.com")
	checks := []struct {
		name   string
		c      *client
		method string
		target string
		body   any
		want   int
	}{
		{"admin can't make an owner", w.admin, "PUT", w.ids["memberUser"], map[string]string{"role": "owner"}, 403},
		{"admin can't make themselves owner", w.admin, "PUT", adminID, map[string]string{"role": "owner"}, 403},
		{"admin can't demote the owner", w.admin, "PUT", w.ids["ownerUser"], map[string]string{"role": "member"}, 403},
		{"admin can't remove the owner", w.admin, "DELETE", w.ids["ownerUser"], nil, 403},
		{"member can't change roles", w.member, "PUT", viewerID, map[string]string{"role": "admin"}, 403},
		{"member can't promote themselves", w.member, "PUT", w.ids["memberUser"], map[string]string{"role": "admin"}, 403},
		{"viewer can't remove anyone", w.viewer, "DELETE", w.ids["memberUser"], nil, 403},
		{"unknown role refused", w.owner, "PUT", viewerID, map[string]string{"role": "superadmin"}, 400},
		{"the last owner can't leave", w.owner, "DELETE", w.ids["ownerUser"], nil, 400},
		{"admin may promote a member to admin", w.admin, "PUT", w.ids["memberUser"], map[string]string{"role": "admin"}, 204},
		{"admin may demote an admin", w.admin, "PUT", w.ids["memberUser"], map[string]string{"role": "member"}, 204},
	}
	for _, c := range checks {
		if code, body, _ := c.c.do(c.method, acme+c.target, c.body); code != c.want {
			t.Errorf("%s: %d %v, want %d", c.name, code, body, c.want)
		}
	}
	for _, c := range []struct {
		name string
		cl   *client
		role string
		want int
	}{{"admin can't invite an owner", w.admin, "owner", 403}, {"member can't invite", w.member, "viewer", 403}, {"viewer can't invite", w.viewer, "viewer", 403}} {
		if code, _, _ := c.cl.do("POST", "/api/0/organizations/acme/members", map[string]string{"email": "new@example.com", "role": c.role}); code != c.want {
			t.Errorf("%s: %d", c.name, code)
		}
	}
	// The invited role is the one granted; the invitee can't pick another.
	_, inv, _ := w.owner.do("POST", "/api/0/organizations/acme/members", map[string]string{"email": "picky@example.com", "role": "viewer"})
	link := inv["link"].(string)
	picky := w.newClient()
	pickyTok := link[strings.LastIndex(link, "/")+1:]
	// asking for another role isn't even accepted as input
	mustDo(t, picky, 400, "POST", "/api/0/invitations/"+pickyTok+"/accept", map[string]string{"name": "P", "password": pw, "role": "owner"})
	mustDo(t, picky, 200, "POST", "/api/0/invitations/"+pickyTok+"/accept", map[string]string{"name": "P", "password": pw})
	if code, _, _ := picky.do("GET", "/api/0/organizations/acme/alerts/rules", nil); code != 403 {
		t.Errorf("invitee got more than the invited role: %d", code)
	}
}

// API tokens: limited to organization data, and never more than their creator has now.
func TestAPITokensFollowTheirCreator(t *testing.T) {
	w := newWorld(t)
	acme := "/api/0/organizations/acme"
	_, tok, _ := w.admin.do("POST", acme+"/tokens", map[string]string{"name": "deploys", "role": "admin"})
	token := tok["token"].(string)
	api := w.newClient()
	call := func(method, path string, body any) int {
		code, _, _ := api.do(method, path, body, "Authorization", "Bearer "+token)
		return code
	}
	if c := call("GET", acme+"/alerts/rules", nil); c != 200 {
		t.Fatalf("admin token = %d", c)
	}
	// Account and instance routes are off limits for tokens.
	for _, p := range []struct{ method, path string }{
		{"GET", "/api/0/auth/me"}, {"POST", "/api/0/organizations"}, {"POST", "/api/0/auth/password"},
		{"POST", "/api/0/auth/mfa/disable"}, {"GET", "/api/0/admin/organizations"}, {"POST", "/api/0/auth/logout"},
	} {
		if c := call(p.method, p.path, map[string]string{"name": "x"}); c != 403 {
			t.Errorf("token %s %s = %d, want 403", p.method, p.path, c)
		}
	}
	// Demote the creator to viewer: the admin token now acts as a viewer.
	adminID := w.memberID("acme", "admin@example.com")
	mustDo(t, w.owner, 204, "PUT", acme+"/members/"+adminID, map[string]string{"role": "viewer"})
	if c := call("GET", acme+"/alerts/rules", nil); c != 403 {
		t.Errorf("token kept admin rights after its creator was demoted: %d", c)
	}
	if c := call("GET", acme+"/issues", nil); c != 200 {
		t.Errorf("viewer-level read = %d", c)
	}
	// Remove the creator: the token stops working.
	mustDo(t, w.owner, 204, "DELETE", acme+"/members/"+adminID, nil)
	if c := call("GET", acme+"/issues", nil); c != 401 {
		t.Errorf("token works after its creator was removed: %d", c)
	}
	// A revoked token stops at once.
	_, tok2, _ := w.owner.do("POST", acme+"/tokens", map[string]string{"name": "ci", "role": "member"})
	mustDo(t, w.owner, 204, "DELETE", acme+"/tokens/"+tok2["id"].(string), nil)
	if code, _, _ := api.do("GET", acme+"/issues", nil, "Authorization", "Bearer "+tok2["token"].(string)); code != 401 {
		t.Errorf("revoked token = %d", code)
	}
	// Garbage and tokens from nowhere.
	if code, _, _ := api.do("GET", acme+"/issues", nil, "Authorization", "Bearer el_notarealtoken"); code != 401 {
		t.Errorf("made-up token = %d", code)
	}
}

// Invitations: single use, expire, can be revoked, and grant only their own organization.
func TestInvitationLifecycle(t *testing.T) {
	w := newWorld(t)
	acme := "/api/0/organizations/acme"
	invite := func(email, role string) string {
		_, inv, _ := w.owner.do("POST", acme+"/members", map[string]string{"email": email, "role": role})
		link := inv["link"].(string)
		return link[strings.LastIndex(link, "/")+1:]
	}
	// Revoked
	tok := invite("revoked@example.com", "member")
	mustDo(t, w.owner, 204, "DELETE", acme+"/invitations/revoked@example.com", nil)
	if code, _, _ := w.newClient().do("GET", "/api/0/invitations/"+tok, nil); code != 404 {
		t.Errorf("revoked invitation still valid: %d", code)
	}
	// Re-inviting replaces the earlier link
	old := invite("again@example.com", "member")
	fresh := invite("again@example.com", "viewer")
	if code, _, _ := w.newClient().do("GET", "/api/0/invitations/"+old, nil); code != 404 {
		t.Errorf("replaced invitation still valid: %d", code)
	}
	// Expired
	err := w.d.System(context.Background(), func(tx pgx.Tx) error {
		_, err := tx.Exec(context.Background(), `UPDATE invitations SET expires_at = now() - interval '1 minute' WHERE email = 'again@example.com'`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if code, _, _ := w.newClient().do("POST", "/api/0/invitations/"+fresh+"/accept", map[string]string{"name": "A", "password": pw}); code != 404 {
		t.Errorf("expired invitation accepted: %d", code)
	}
	// Admins of another organization can't revoke acme's invitations
	invite("pending@example.com", "member")
	if code, _, _ := w.out.do("DELETE", "/api/0/organizations/beta/invitations/pending@example.com", nil); code != 404 {
		t.Errorf("beta admin revoked an acme invitation: %d", code)
	}
	_, members, _ := w.owner.do("GET", acme+"/members", nil)
	found := false
	for _, i := range members["invitations"].([]any) {
		found = found || i.(map[string]any)["email"] == "pending@example.com"
	}
	if !found {
		t.Error("acme invitation disappeared")
	}
	// Made-up and malformed tokens
	for _, bad := range []string{"nope", strings.Repeat("a", 64), "../../admin"} {
		if code, _, _ := w.newClient().do("GET", "/api/0/invitations/"+bad, nil); code != 404 {
			t.Errorf("token %q = %d", bad, code)
		}
	}
	_ = time.Now
}
