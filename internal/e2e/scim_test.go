package e2e

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSCIMProvisioning(t *testing.T) {
	a := newApp(t, false)
	a.bootstrap("python")
	dev := a.join("dev@example.com", "member")

	scim := func(method, path, token string, body any) (int, map[string]any) {
		t.Helper()
		code, b := a.req(method, "/scim/v2"+path, body, map[string]string{"Authorization": "Bearer " + token, "Content-Type": "application/scim+json"})
		var out map[string]any
		json.Unmarshal(b, &out)
		return code, out
	}
	if code, _ := scim("GET", "/Users", "elscim_not-a-real-token-at-all", nil); code != 401 {
		t.Fatalf("bad token = %d", code)
	}
	if code, _ := dev.req("POST", "/api/0/organizations/acme/scim/token", map[string]any{}); code != 403 {
		t.Fatalf("member made a SCIM token: %d", code)
	}
	_, b := a.req("POST", "/api/0/organizations/acme/scim/token", map[string]any{}, nil)
	var tok struct{ Token string }
	json.Unmarshal(b, &tok)
	if !strings.HasPrefix(tok.Token, "elscim_") {
		t.Fatalf("token = %s", b)
	}

	// A new person is invited, not attached to an account.
	code, u := scim("POST", "/Users", tok.Token, map[string]any{"schemas": []string{"urn:ietf:params:scim:schemas:core:2.0:User"},
		"userName": "New.Person@Example.com", "externalId": "okta-1", "name": map[string]string{"givenName": "New", "familyName": "Person"}, "active": true})
	if code != 201 || u["userName"] != "new.person@example.com" {
		t.Fatalf("create = %d %v", code, u)
	}
	_, mb := a.req("GET", "/api/0/organizations/acme/members", nil, nil)
	if !strings.Contains(string(mb), `"email":"new.person@example.com"`) {
		t.Errorf("no invitation: %s", mb)
	}
	if code, _ := scim("POST", "/Users", tok.Token, map[string]any{"userName": "new.person@example.com"}); code != 409 {
		t.Errorf("duplicate = %d", code)
	}

	// An existing member is linked, then deactivated: membership gone.
	code, d := scim("POST", "/Users", tok.Token, map[string]any{"userName": "dev@example.com", "active": true})
	if code != 201 {
		t.Fatalf("link = %d %v", code, d)
	}
	_, list := scim("GET", `/Users?filter=userName%20eq%20%22DEV@example.com%22`, tok.Token, nil)
	if list["totalResults"] != float64(1) {
		t.Fatalf("filter = %v", list)
	}
	code, _ = scim("PATCH", "/Users/"+d["id"].(string), tok.Token, map[string]any{"schemas": []string{"urn:ietf:params:scim:api:messages:2.0:PatchOp"},
		"Operations": []map[string]any{{"op": "Replace", "value": map[string]any{"active": false}}}})
	if code != 200 {
		t.Fatalf("deactivate = %d", code)
	}
	if code, _ := dev.req("GET", "/api/0/organizations/acme/projects", nil); code != 404 {
		t.Errorf("deactivated member still in: %d", code)
	}
	// The owner can never be removed through SCIM.
	code, o := scim("POST", "/Users", tok.Token, map[string]any{"userName": "o@example.com"})
	if code != 201 {
		t.Fatalf("owner link = %d", code)
	}
	scim("DELETE", "/Users/"+o["id"].(string), tok.Token, nil)
	if code, _ := a.req("GET", "/api/0/organizations/acme/projects", nil, nil); code != 200 {
		t.Errorf("owner removed via SCIM: %d", code)
	}
	// Turning SCIM off kills the token.
	a.req("DELETE", "/api/0/organizations/acme/scim/token", nil, nil)
	if code, _ := scim("GET", "/Users", tok.Token, nil); code != 401 {
		t.Errorf("old token = %d", code)
	}
}
