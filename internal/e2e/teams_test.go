package e2e

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestTeamProjectAccess(t *testing.T) {
	a := newApp(t, false)
	key, seq := a.bootstrap("python")
	_, b := a.req("POST", "/api/0/organizations/acme/projects", map[string]string{"name": "Billing", "platform": "go"}, nil)
	var p struct{ DSN string }
	json.Unmarshal(b, &p)
	at, slash := strings.Index(p.DSN, "@"), strings.LastIndex(p.DSN, "/")
	key2, seq2 := p.DSN[strings.Index(p.DSN, "//")+2:at], p.DSN[slash+1:]
	a.sendEvent(key, seq, `{"message":"web broke","level":"error"}`)
	a.sendEvent(key2, seq2, `{"message":"billing secret broke","level":"error"}`)
	a.drain()

	dev := a.join("dev@example.com", "member")
	var me struct{ User struct{ ID string } }
	_, b = dev.req("GET", "/api/0/auth/me", nil)
	json.Unmarshal(b, &me)

	sees := func(who string) (projects, issues string) {
		_, pb := dev.req("GET", "/api/0/organizations/acme/projects", nil)
		_, ib := dev.req("GET", "/api/0/organizations/acme/issues?query=", nil)
		return string(pb), string(ib)
	}
	// Off by default: everyone sees every project.
	if pr, is := sees("off"); !strings.Contains(pr, "billing") || !strings.Contains(is, "billing secret") {
		t.Fatalf("access off: %s %s", pr, is)
	}
	if code, b := dev.req("POST", "/api/0/organizations/acme/teams", map[string]any{"name": "Frontend"}); code != 403 {
		t.Fatalf("member made a team: %d %s", code, b)
	}
	if code, b := a.req("POST", "/api/0/organizations/acme/teams", map[string]any{"name": "Frontend", "members": []string{me.User.ID}, "projects": []string{"web"}}, nil); code != 200 {
		t.Fatalf("team = %d %s", code, b)
	}
	if code, b := a.req("PUT", "/api/0/organizations/acme/security", map[string]any{"teamProjectAccess": true}, nil); code != 200 {
		t.Fatalf("security = %d %s", code, b)
	}
	pr, is := sees("on")
	if strings.Contains(pr, "billing") || !strings.Contains(pr, `"web"`) {
		t.Errorf("projects with team access: %s", pr)
	}
	if strings.Contains(is, "billing secret") || !strings.Contains(is, "web broke") {
		t.Errorf("issues with team access: %s", is)
	}
	if code, _ := dev.req("GET", "/api/0/organizations/acme/projects/billing/keys", nil); code == 200 {
		t.Errorf("member reached another team's project")
	}
	// The owner still sees everything.
	if _, b := a.req("GET", "/api/0/organizations/acme/issues?query=", nil, nil); !strings.Contains(string(b), "billing secret") {
		t.Errorf("owner lost access: %s", b)
	}
	// Out of every team: nothing.
	_, tb := a.req("GET", "/api/0/organizations/acme/teams", nil, nil)
	var teams []struct{ ID string }
	json.Unmarshal(tb, &teams)
	a.req("DELETE", "/api/0/organizations/acme/teams/"+teams[0].ID, nil, nil)
	if pr, is := sees("none"); strings.Contains(pr, "web") || strings.Contains(is, "broke") {
		t.Errorf("no team still sees: %s %s", pr, is)
	}
}
