package e2e

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"
)

func TestReleaseHealth(t *testing.T) {
	a := newApp(t, false)
	key, seq := a.bootstrap("javascript")
	viewer := a.join("viewer@example.com", "viewer")
	now := time.Now().UTC().Format(time.RFC3339)
	old := time.Now().UTC().AddDate(0, 0, -60).Format(time.RFC3339)

	send := func(items ...string) {
		t.Helper()
		env := "{}\n"
		for _, it := range items {
			typ := "session"
			if strings.Contains(it, `"aggregates"`) {
				typ = "sessions"
			}
			env += `{"type":"` + typ + `"}` + "\n" + it + "\n"
		}
		if code, b := a.req("POST", "/api/"+seq+"/envelope/", []byte(env), map[string]string{"X-ErrorLens-Key": key}); code != 200 {
			t.Fatalf("envelope = %d %s", code, b)
		}
	}
	session := func(sid, did, release, env, status string, init bool, errors int) string {
		b, _ := json.Marshal(map[string]any{"sid": sid, "did": did, "init": init, "started": now, "status": status, "errors": errors,
			"attrs": map[string]any{"release": release, "environment": env}})
		return string(b)
	}

	// session A: starts, is sent twice (a retry), has an error, crashes, and the crash is sent again
	send(session("a", "u1", "web@1.0", "production", "ok", true, 0))
	send(session("a", "u1", "web@1.0", "production", "ok", true, 0))
	send(session("a", "u1", "web@1.0", "production", "ok", false, 1))
	send(session("a", "u1", "web@1.0", "production", "crashed", false, 2))
	send(session("a", "u1", "web@1.0", "production", "crashed", false, 2))
	// session B ends cleanly; the same user runs C on a newer release
	send(session("b", "u2", "web@1.0", "production", "ok", true, 0), session("b", "u2", "web@1.0", "production", "exited", false, 0))
	send(session("c", "u2", "web@2.0", "production", "exited", true, 0))
	// a server's pre-counted sessions: 8 started, 3 with errors, 1 crashed
	send(`{"aggregates":[{"started":"` + now + `","did":"u3","exited":5,"errored":2,"crashed":1},{"started":"` + old + `","exited":100}],` +
		`"attrs":{"release":"web@1.0","environment":"staging"}}`)
	// ignored: no release, too old, an unknown status
	send(session("d", "u4", "", "production", "ok", true, 0))
	send(`{"sid":"e","init":true,"started":"`+old+`","status":"ok","attrs":{"release":"web@1.0"}}`,
		session("f", "u5", "web@1.0", "production", "weird", true, 0))

	type totals struct {
		Sessions, Errored, Crashed, Abnormal, Users, CrashedUsers int64
		CrashFreeSessions, CrashFreeUsers, Adoption               *float64
	}
	type health struct {
		Totals       totals
		Series       []struct{ Sessions, Errored, Crashed int64 }
		Environments []struct {
			Environment       string
			Sessions          int64
			CrashFreeSessions *float64
		}
	}
	get := func(release, extra string) (int, health) {
		code, b := a.req("GET", "/api/0/organizations/acme/release-health?project=web&release="+release+extra, nil, nil)
		var h health
		json.Unmarshal(b, &h)
		return code, h
	}
	near := func(p *float64, want float64) bool { return p != nil && math.Abs(*p-want) < 0.01 }

	code, h := get("web@1.0", "")
	if code != 200 {
		t.Fatalf("release health = %d", code)
	}
	tt := h.Totals
	if tt.Sessions != 10 || tt.Errored != 4 || tt.Crashed != 2 || tt.Users != 3 || tt.CrashedUsers != 2 {
		t.Fatalf("totals = %+v", tt)
	}
	if !near(tt.CrashFreeSessions, 80) || !near(tt.CrashFreeUsers, 100.0/3) || !near(tt.Adoption, 100*10.0/11) {
		t.Errorf("rates = %v %v %v", *tt.CrashFreeSessions, *tt.CrashFreeUsers, *tt.Adoption)
	}
	var sum int64
	for _, p := range h.Series {
		sum += p.Sessions
	}
	if sum != 10 || len(h.Series) < 14 {
		t.Errorf("series: %d points, %d sessions", len(h.Series), sum)
	}
	if len(h.Environments) != 2 || h.Environments[0].Environment != "staging" || !near(h.Environments[1].CrashFreeSessions, 50) {
		t.Errorf("environments = %+v", h.Environments)
	}
	// one environment
	if _, h := get("web@1.0", "&environment=production&period=24h"); h.Totals.Sessions != 2 || !near(h.Totals.CrashFreeSessions, 50) || len(h.Series) < 24 {
		t.Errorf("production = %+v (%d points)", h.Totals, len(h.Series))
	}
	if _, h := get("web@2.0", ""); h.Totals.Sessions != 1 || !near(h.Totals.CrashFreeSessions, 100) || !near(h.Totals.Adoption, 100.0/11) {
		t.Errorf("web@2.0 = %+v", h.Totals)
	}
	if code, _ := get("web@9.9", ""); code != 404 {
		t.Errorf("unknown release = %d", code)
	}
	if code, _ := a.req("GET", "/api/0/organizations/acme/release-health?project=web", nil, nil); code != 400 {
		t.Errorf("no release = %d", code)
	}

	// the list shows the same numbers; a release known only from sessions is listed too
	_, b := a.req("GET", "/api/0/organizations/acme/releases?project=web", nil, nil)
	var list []struct {
		Version                                     string
		Sessions                                    int64
		CrashFreeSessions, CrashFreeUsers, Adoption *float64
	}
	json.Unmarshal(b, &list)
	found := 0
	for _, r := range list {
		switch r.Version {
		case "web@1.0":
			found++
			if r.Sessions != 10 || !near(r.CrashFreeSessions, 80) || !near(r.CrashFreeUsers, 100.0/3) || !near(r.Adoption, 100*10.0/11) {
				t.Errorf("listed web@1.0 = %+v", r)
			}
		case "web@2.0":
			found++
		case "":
			t.Errorf("a session without a release created a release")
		}
	}
	if found != 2 {
		t.Errorf("releases = %s", b)
	}

	// viewers can read release health
	if code, _ := viewer.req("GET", "/api/0/organizations/acme/release-health?project=web&release=web@1.0", nil); code != 200 {
		t.Errorf("viewer = %d", code)
	}
}
