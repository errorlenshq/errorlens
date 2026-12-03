package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"sort"
	"strings"
	"testing"

	"github.com/errorlenshq/errorlens/internal/process"
)

// person is another signed-in account in the test app.
type person struct {
	a *app
	c *http.Client
}

func (p *person) req(method, path string, body any) (int, []byte) {
	p.a.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	r, _ := http.NewRequest(method, p.a.srv.URL+path, rd)
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	resp, err := p.c.Do(r)
	if err != nil {
		p.a.t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out
}

// join invites email with role (as the owner) and accepts as a new account.
func (a *app) join(email, role string) *person {
	a.t.Helper()
	_, b := a.req("POST", "/api/0/organizations/acme/members", map[string]string{"email": email, "role": role}, nil)
	var inv struct{ Link string }
	json.Unmarshal(b, &inv)
	jar, _ := cookiejar.New(nil)
	p := &person{a: a, c: &http.Client{Jar: jar}}
	tok := inv.Link[strings.LastIndex(inv.Link, "/")+1:]
	if code, b := p.req("POST", "/api/0/invitations/"+tok+"/accept", map[string]string{"name": email, "password": "a long password!"}); code != 200 {
		a.t.Fatalf("join %s = %d %s", email, code, b)
	}
	return p
}

func (a *app) sendEvent(key, seq, ev string) {
	a.t.Helper()
	if code, b := a.req("POST", "/api/"+seq+"/envelope/", errEnvelope(ev), map[string]string{"X-ErrorLens-Key": key}); code != 200 {
		a.t.Fatalf("envelope = %d %s", code, b)
	}
}

type issueView struct {
	ID        int64
	Status    string
	Priority  string
	Count     int64
	UserCount int64
	Assignee  *struct{ ID, Email string }
	Archive   *struct {
		UntilTimesSeen  *int64
		UntilEscalating bool
	}
	ResolvedInRelease *string
}

func (a *app) issueByTitle(title string) issueView {
	a.t.Helper()
	a.drain()
	process.FlushPending(context.Background(), a.db)
	_, b := a.req("GET", "/api/0/organizations/acme/issues?status=all&limit=100", nil, nil)
	var resp struct {
		Issues []struct {
			ID    int64
			Title string
		}
	}
	json.Unmarshal(b, &resp)
	for _, is := range resp.Issues {
		if strings.Contains(is.Title, title) {
			_, b := a.req("GET", fmt.Sprintf("/api/0/organizations/acme/issues/%d", is.ID), nil, nil)
			var out struct{ Issue issueView }
			json.Unmarshal(b, &out)
			return out.Issue
		}
	}
	a.t.Fatalf("no issue %q in %s", title, b)
	return issueView{}
}

func (a *app) activity(id int64) []string {
	a.t.Helper()
	_, b := a.req("GET", fmt.Sprintf("/api/0/organizations/acme/issues/%d/activity", id), nil, nil)
	var entries []struct {
		Kind string
		Data map[string]any
	}
	json.Unmarshal(b, &entries)
	var out []string
	for _, e := range entries {
		s := e.Kind
		for _, k := range []string{"status", "to", "reason", "release", "text"} {
			if v, ok := e.Data[k]; ok {
				s += ":" + fmt.Sprint(v)
			}
		}
		out = append(out, s)
	}
	return out
}

func (a *app) setIssue(id int64, body map[string]any) (int, []byte) {
	return a.req("PUT", fmt.Sprintf("/api/0/organizations/acme/issues/%d", id), body, nil)
}

func TestPriorityAssigneeCommentsAndBulk(t *testing.T) {
	a := newApp(t, false)
	key, seq := a.bootstrap("python")
	dev := a.join("dev@example.com", "member")
	admin := a.join("admin@example.com", "admin")
	viewer := a.join("viewer@example.com", "viewer")

	a.sendEvent(key, seq, `{"level":"error","exception":{"values":[{"type":"KeyError","value":"cart","mechanism":{"type":"generic","handled":false}}]}}`)
	a.sendEvent(key, seq, `{"level":"error","exception":{"values":[{"type":"ValueError","value":"handled one","mechanism":{"handled":true}}]}}`)
	a.sendEvent(key, seq, `{"level":"warning","message":"disk at 80%"}`)
	crash, handled, warn := a.issueByTitle("KeyError"), a.issueByTitle("ValueError"), a.issueByTitle("disk at 80%")
	if crash.Priority != "high" || handled.Priority != "medium" || warn.Priority != "low" {
		t.Fatalf("initial priorities: %s %s %s", crash.Priority, handled.Priority, warn.Priority)
	}

	// Assign: to me, to another member, never to a stranger.
	if code, b := a.setIssue(crash.ID, map[string]any{"assignee": "me"}); code != 200 || !strings.Contains(string(b), "o@example.com") {
		t.Fatalf("assign to me = %d %s", code, b)
	}
	var devID string
	_, b := a.req("GET", "/api/0/organizations/acme/members", nil, nil)
	var members struct {
		Members []struct{ UserID, Email string }
	}
	json.Unmarshal(b, &members)
	for _, m := range members.Members {
		if m.Email == "dev@example.com" {
			devID = m.UserID
		}
	}
	if code, _ := a.setIssue(crash.ID, map[string]any{"assignee": devID}); code != 200 {
		t.Fatalf("assign to dev = %d", code)
	}
	if code, _ := a.setIssue(crash.ID, map[string]any{"assignee": "00000000-0000-0000-0000-000000000001"}); code != 400 {
		t.Fatalf("assign to a stranger = %d", code)
	}
	if code, _ := a.setIssue(crash.ID, map[string]any{"assignee": devID}); code != 200 { // same again: no new activity
		t.Fatal("re-assign")
	}
	if got := a.issueByTitle("KeyError"); got.Assignee == nil || got.Assignee.Email != "dev@example.com" {
		t.Fatalf("assignee = %+v", got.Assignee)
	}

	// Priority: validated, and only real changes are recorded.
	if code, _ := a.setIssue(crash.ID, map[string]any{"priority": "urgent"}); code != 400 {
		t.Fatalf("bad priority = %d", code)
	}
	a.setIssue(crash.ID, map[string]any{"priority": "low"})
	a.setIssue(crash.ID, map[string]any{"priority": "low"})
	if code, _ := a.setIssue(crash.ID, map[string]any{}); code != 400 {
		t.Fatalf("empty change = %d", code)
	}

	// Comments: members comment; only the author edits; author or admin deletes; viewers can't.
	code, b := dev.req("POST", fmt.Sprintf("/api/0/organizations/acme/issues/%d/comments", crash.ID), map[string]string{"text": "Looking into it"})
	if code != 201 {
		t.Fatalf("comment = %d %s", code, b)
	}
	var c struct{ ID int64 }
	json.Unmarshal(b, &c)
	commentURL := fmt.Sprintf("/api/0/organizations/acme/issues/%d/comments/%d", crash.ID, c.ID)
	if code, _ := admin.req("PUT", commentURL, map[string]string{"text": "hijack"}); code != 403 {
		t.Fatalf("admin edited someone else's comment: %d", code)
	}
	if code, _ := dev.req("PUT", commentURL, map[string]string{"text": "Fixed in #42"}); code != 204 {
		t.Fatalf("author edit = %d", code)
	}
	if code, _ := viewer.req("POST", fmt.Sprintf("/api/0/organizations/acme/issues/%d/comments", crash.ID), map[string]string{"text": "x"}); code != 403 {
		t.Fatalf("viewer commented: %d", code)
	}
	if code, _ := dev.req("POST", fmt.Sprintf("/api/0/organizations/acme/issues/%d/comments", crash.ID), map[string]string{"text": "  "}); code != 400 {
		t.Fatalf("empty comment = %d", code)
	}
	_, b2 := dev.req("POST", fmt.Sprintf("/api/0/organizations/acme/issues/%d/comments", crash.ID), map[string]string{"text": "spam"})
	var c2 struct{ ID int64 }
	json.Unmarshal(b2, &c2)
	if code, _ := admin.req("DELETE", fmt.Sprintf("/api/0/organizations/acme/issues/%d/comments/%d", crash.ID, c2.ID), nil); code != 204 {
		t.Fatalf("admin delete = %d", code)
	}

	got := strings.Join(a.activity(crash.ID), " | ")
	want := "assigned | assigned | priority:low | comment:Fixed in #42"
	if got != want {
		t.Fatalf("activity:\n got %s\nwant %s", got, want)
	}

	// Bulk: one change to several issues; unknown ids are skipped.
	code, b = a.req("PUT", "/api/0/organizations/acme/issues", map[string]any{"ids": []int64{handled.ID, warn.ID, 999999}, "status": "resolved"}, nil)
	if code != 200 || !strings.Contains(string(b), `"updated":2`) {
		t.Fatalf("bulk = %d %s", code, b)
	}
	if code, _ := viewer.req("PUT", "/api/0/organizations/acme/issues", map[string]any{"ids": []int64{crash.ID}, "status": "resolved"}); code != 403 {
		t.Fatalf("viewer bulk = %d", code)
	}
	if a.issueByTitle("ValueError").Status != "resolved" || a.issueByTitle("disk at 80%").Status != "resolved" {
		t.Fatal("bulk resolve didn't apply")
	}

	// Saving a comment unchanged doesn't mark it edited.
	_, b3 := dev.req("POST", fmt.Sprintf("/api/0/organizations/acme/issues/%d/comments", crash.ID), map[string]string{"text": "same"})
	var c3 struct{ ID int64 }
	json.Unmarshal(b3, &c3)
	dev.req("PUT", fmt.Sprintf("/api/0/organizations/acme/issues/%d/comments/%d", crash.ID, c3.ID), map[string]string{"text": "same"})
	_, b = a.req("GET", fmt.Sprintf("/api/0/organizations/acme/issues/%d/activity", crash.ID), nil, nil)
	var entries []struct {
		ID       int64
		EditedAt *string
	}
	json.Unmarshal(b, &entries)
	for _, e := range entries {
		if e.ID == c3.ID && e.EditedAt != nil {
			t.Fatal("an unchanged save marked the comment edited")
		}
		if e.ID == c.ID && e.EditedAt == nil {
			t.Fatal("a real edit wasn't marked")
		}
	}

	// A member who leaves stops being an assignee.
	if code, _ := a.req("DELETE", "/api/0/organizations/acme/members/"+devID, nil, nil); code != 204 {
		t.Fatalf("remove dev = %d", code)
	}
	if got := a.issueByTitle("KeyError"); got.Assignee != nil {
		t.Fatalf("still assigned to a former member: %+v", got.Assignee)
	}
}

func TestArchiveConditions(t *testing.T) {
	a := newApp(t, false)
	key, seq := a.bootstrap("python")
	send := func(msg string, n int) {
		for i := 0; i < n; i++ {
			a.sendEvent(key, seq, fmt.Sprintf(`{"message":%q}`, msg))
		}
	}

	// Until N more events.
	send("count case", 1)
	is := a.issueByTitle("count case")
	if code, b := a.setIssue(is.ID, map[string]any{"status": "ignored", "archive": map[string]any{"untilCount": 3}}); code != 200 {
		t.Fatalf("archive = %d %s", code, b)
	}
	send("count case", 2)
	if st := a.issueByTitle("count case").Status; st != "ignored" {
		t.Fatalf("after 2 of 3 events: %s", st)
	}
	send("count case", 1)
	if st := a.issueByTitle("count case").Status; st != "unresolved" {
		t.Fatalf("after 3 of 3 events: %s", st)
	}
	if acts := a.activity(is.ID); acts[len(acts)-1] != "unarchived:count" {
		t.Fatalf("activity = %v", acts)
	}

	// For a while.
	send("time case", 1)
	is = a.issueByTitle("time case")
	a.setIssue(is.ID, map[string]any{"status": "ignored", "archive": map[string]any{"forMinutes": 60}})
	if st := a.issueByTitle("time case").Status; st != "ignored" {
		t.Fatalf("before the time is up: %s", st)
	}
	a.db.Pool.Exec(context.Background(), `UPDATE issues SET ignore_until = now() - interval '1 second' WHERE id = $1`, is.ID)
	if st := a.issueByTitle("time case").Status; st != "unresolved" {
		t.Fatalf("after the time is up: %s", st)
	}

	// Until escalating: archived during a burst, it stays archived at the usual pace and comes back when the
	// rate since archiving jumps (here: more than 10 events with no history).
	send("escalation case", 30) // a burst before archiving doesn't count against it
	is = a.issueByTitle("escalation case")
	a.setIssue(is.ID, map[string]any{"status": "ignored", "archive": map[string]any{"untilEscalating": true}})
	send("escalation case", 5)
	if st := a.issueByTitle("escalation case").Status; st != "ignored" {
		t.Fatalf("5 events after archiving: %s", st)
	}
	send("escalation case", 6)
	if st := a.issueByTitle("escalation case").Status; st != "unresolved" {
		t.Fatalf("11 events after archiving: %s", st)
	}

	// Archived for good stays archived; bad conditions are refused.
	send("forever case", 1)
	is = a.issueByTitle("forever case")
	a.setIssue(is.ID, map[string]any{"status": "ignored"})
	send("forever case", 50)
	if st := a.issueByTitle("forever case").Status; st != "ignored" {
		t.Fatalf("archived for good came back: %s", st)
	}
	if code, _ := a.setIssue(is.ID, map[string]any{"status": "ignored", "archive": map[string]any{"forMinutes": -5}}); code != 400 {
		t.Fatalf("negative duration = %d", code)
	}
}

func TestResolveInNextRelease(t *testing.T) {
	a := newApp(t, false)
	key, seq := a.bootstrap("python")
	a.sendEvent(key, seq, `{"message":"checkout fails","release":"shop@1.0"}`)
	is := a.issueByTitle("checkout fails")
	if code, b := a.setIssue(is.ID, map[string]any{"status": "resolved", "inNextRelease": true}); code != 200 || !strings.Contains(string(b), `"resolvedInRelease":"shop@1.0"`) {
		t.Fatalf("resolve in next release = %d %s", code, b)
	}
	// The same (old) release keeps sending it: still resolved, no regression.
	a.sendEvent(key, seq, `{"message":"checkout fails","release":"shop@1.0"}`)
	if st := a.issueByTitle("checkout fails").Status; st != "resolved" {
		t.Fatalf("event from the resolved release reopened it: %s", st)
	}
	// A newer release: regression.
	a.sendEvent(key, seq, `{"message":"checkout fails","release":"shop@1.1"}`)
	if st := a.issueByTitle("checkout fails").Status; st != "unresolved" {
		t.Fatalf("event from a newer release didn't reopen it: %s", st)
	}
	acts := a.activity(is.ID)
	if acts[len(acts)-1] != "regression:release:shop@1.1" && acts[len(acts)-1] != "regression:shop@1.1" {
		t.Fatalf("activity = %v", acts)
	}
	// Plain resolve: any later event reopens it.
	a.setIssue(is.ID, map[string]any{"status": "resolved"})
	a.sendEvent(key, seq, `{"message":"checkout fails","release":"shop@1.1"}`)
	if st := a.issueByTitle("checkout fails").Status; st != "unresolved" {
		t.Fatalf("plain resolve: %s", st)
	}
	// No release yet: "in the next release" isn't possible.
	a.sendEvent(key, seq, `{"message":"no release here"}`)
	if code, _ := a.setIssue(a.issueByTitle("no release here").ID, map[string]any{"status": "resolved", "inNextRelease": true}); code != 400 {
		t.Fatalf("in next release without a release = %d", code)
	}
}

// search runs an issue search and returns the matching titles, sorted, or the error message.
func (a *app) search(query string, extra ...string) string {
	a.t.Helper()
	a.drain()
	process.FlushPending(context.Background(), a.db)
	path := "/api/0/organizations/acme/issues?limit=100&query=" + url.QueryEscape(query)
	for _, e := range extra {
		path += "&" + e
	}
	code, b := a.req("GET", path, nil, nil)
	if code != 200 {
		var e struct{ Error string }
		json.Unmarshal(b, &e)
		return fmt.Sprintf("%d %s", code, e.Error)
	}
	var resp struct {
		Issues []struct {
			Title     string
			UserCount int64
		}
	}
	json.Unmarshal(b, &resp)
	var titles []string
	for _, is := range resp.Issues {
		titles = append(titles, strings.SplitN(is.Title, ":", 2)[0])
	}
	sort.Strings(titles)
	return strings.Join(titles, ",")
}

func TestIssueSearch(t *testing.T) {
	a := newApp(t, false)
	key, seq := a.bootstrap("python")
	ev := func(typ, extra string) string {
		return `{"level":"error","exception":{"values":[{"type":"` + typ + `","value":"boom"}]}` + extra + `}`
	}
	a.sendEvent(key, seq, ev("Alpha", `,"environment":"production","release":"web@1.2.0","tags":{"browser":"Chrome"},"user":{"email":"ann@example.com"}`))
	a.sendEvent(key, seq, ev("Alpha", `,"environment":"production","release":"web@1.3.0","tags":{"browser":"Chrome"},"user":{"email":"bob@example.com"}`))
	a.sendEvent(key, seq, ev("Alpha", `,"environment":"production","release":"web@1.3.0","user":{"email":"bob@example.com"}`))
	a.sendEvent(key, seq, ev("Beta", `,"environment":"staging","release":"web@2.0.0","tags":{"browser":"Firefox"},"user":{"id":"7"}`))
	a.sendEvent(key, seq, `{"level":"warning","message":"Gamma low disk","environment":"production"}`)

	alpha := a.issueByTitle("Alpha")
	if alpha.Count != 3 {
		t.Fatalf("alpha count = %d", alpha.Count)
	}
	a.setIssue(alpha.ID, map[string]any{"assignee": "me"})
	a.setIssue(a.issueByTitle("Beta").ID, map[string]any{"status": "resolved"})

	for q, want := range map[string]string{
		"":                                "Alpha,Gamma low disk",
		"is:resolved":                     "Beta",
		"is:[resolved,unresolved]":        "Alpha,Beta,Gamma low disk",
		"!is:resolved":                    "Alpha,Gamma low disk",
		"is:unresolved level:warning":     "Gamma low disk",
		"!level:warning":                  "Alpha",
		"level:[error,warning]":           "Alpha,Gamma low disk",
		"environment:staging is:resolved": "Beta",
		"environment:production":          "Alpha,Gamma low disk",
		"env:prod*":                       "Alpha,Gamma low disk",
		"release:web@1.3.0":               "Alpha",
		"release:web@2.*":                 "",
		"release:web@2.* is:resolved":     "Beta",
		"first_release:web@1.2.0":         "Alpha",
		"browser:Chrome":                  "Alpha",
		"browser:Firefox is:resolved":     "Beta",
		"!browser:Chrome":                 "Gamma low disk",
		"has:browser":                     "Alpha",
		"user.email:bob@example.com":      "Alpha",
		"user.id:7 is:resolved":           "Beta",
		"assigned:me":                     "Alpha",
		"is:unassigned":                   "Gamma low disk",
		"assigned:o@example.com":          "Alpha",
		"assigned:none":                   "Gamma low disk",
		"times_seen:>2":                   "Alpha",
		"times_seen:<=1":                  "Gamma low disk",
		"users:2":                         "Alpha",
		"users:0":                         "Gamma low disk",
		"age:-1h":                         "Alpha,Gamma low disk",
		"age:+1h":                         "",
		"priority:low":                    "Gamma low disk",
		"disk":                            "Gamma low disk",
		"level:warning disk":              "Gamma low disk",
		"level:error disk":                "",
		`"low disk" project:web`:          "Gamma low disk",
		"project:nope":                    "",
		"is:sleeping":                     "400 is:sleeping isn't a filter; use unresolved, resolved, archived, regressed, assigned or unassigned",
		"times_seen:many":                 "400 times_seen:many isn't a number; try times_seen:>100",
	} {
		if got := a.search(q); got != want {
			t.Errorf("search %q:\n got %s\nwant %s", q, got, want)
		}
	}

	// the environment filter and the users-affected sort
	if got := a.search("", "environment=staging", "status=all"); got != "Beta" {
		t.Errorf("environment=staging: %s", got)
	}
	if got := a.search("", "sort=users"); got != "Alpha,Gamma low disk" {
		t.Errorf("sort=users: %s", got)
	}
	_, b := a.req("GET", "/api/0/organizations/acme/environments", nil, nil)
	if string(b) != `["production","staging"]`+"\n" && string(b) != `["production","staging"]` {
		t.Errorf("environments = %s", b)
	}
	if got := a.issueByTitle("Alpha"); got.UserCount != 2 {
		t.Errorf("alpha users = %d", got.UserCount)
	}
}

func TestSavedSearches(t *testing.T) {
	a := newApp(t, false)
	a.bootstrap("python")
	dev := a.join("dev@example.com", "member")
	admin := a.join("admin@example.com", "admin")
	path := "/api/0/organizations/acme/saved-searches"

	code, b := dev.req("POST", path, map[string]any{"name": "Mine", "query": "assigned:me is:unresolved", "sort": "priority"})
	if code != 201 {
		t.Fatalf("personal = %d %s", code, b)
	}
	var mine struct{ ID string }
	json.Unmarshal(b, &mine)
	if code, _ := dev.req("POST", path, map[string]any{"name": "Team", "query": "level:error", "shared": true}); code != 403 {
		t.Fatalf("member shared = %d", code)
	}
	if code, b := dev.req("POST", path, map[string]any{"name": "Broken", "query": "is:sleeping"}); code != 400 {
		t.Fatalf("broken query = %d %s", code, b)
	}
	if code, _ := dev.req("POST", path, map[string]any{"name": "  ", "query": ""}); code != 400 {
		t.Fatalf("blank name = %d", code)
	}
	if code, _ := dev.req("POST", path, map[string]any{"name": "x", "query": "", "sort": "random"}); code != 400 {
		t.Fatalf("bad sort = %d", code)
	}
	code, b = admin.req("POST", path, map[string]any{"name": "Errors in prod", "query": "level:error environment:production", "shared": true})
	if code != 201 {
		t.Fatalf("shared = %d %s", code, b)
	}
	var shared struct{ ID string }
	json.Unmarshal(b, &shared)

	names := func(p *person) string {
		_, b := p.req("GET", path, nil)
		var list []struct {
			Name         string
			Shared, Mine bool
		}
		json.Unmarshal(b, &list)
		var out []string
		for _, s := range list {
			out = append(out, fmt.Sprintf("%s/%v/%v", s.Name, s.Shared, s.Mine))
		}
		return strings.Join(out, ",")
	}
	if got := names(dev); got != "Mine/false/true,Errors in prod/true/false" {
		t.Errorf("dev sees %s", got)
	}
	// a personal search is invisible, and undeletable, to others
	if got := names(admin); got != "Errors in prod/true/false" {
		t.Errorf("admin sees %s", got)
	}
	if code, _ := admin.req("DELETE", path+"/"+mine.ID, nil); code != 404 {
		t.Errorf("admin deleted someone's personal search: %d", code)
	}
	if code, _ := dev.req("DELETE", path+"/"+shared.ID, nil); code != 403 {
		t.Errorf("member deleted a shared search: %d", code)
	}
	if code, _ := dev.req("DELETE", path+"/"+mine.ID, nil); code != 204 {
		t.Errorf("delete own = %d", code)
	}
	if code, _ := admin.req("DELETE", path+"/"+shared.ID, nil); code != 204 {
		t.Errorf("admin delete shared = %d", code)
	}
}

func TestMergeAndUnmerge(t *testing.T) {
	a := newApp(t, false)
	key, seq := a.bootstrap("python")
	viewer := a.join("viewer@example.com", "viewer")
	ev := func(typ, extra string) string {
		return `{"level":"error","exception":{"values":[{"type":"` + typ + `","value":"boom"}]}` + extra + `}`
	}
	for i := 0; i < 3; i++ {
		a.sendEvent(key, seq, ev("Alpha", `,"environment":"production","user":{"id":"u1"}`))
	}
	a.sendEvent(key, seq, ev("Beta", `,"environment":"staging","release":"web@0.9.0","user":{"id":"u2"}`))
	a.sendEvent(key, seq, ev("Gamma", ``))
	alpha, beta, gamma := a.issueByTitle("Alpha"), a.issueByTitle("Beta"), a.issueByTitle("Gamma")
	a.req("POST", fmt.Sprintf("/api/0/organizations/acme/issues/%d/comments", beta.ID), map[string]string{"text": "beta note"}, nil)

	// another project's issue can't join
	_, b := a.req("POST", "/api/0/organizations/acme/projects", map[string]string{"name": "Other", "platform": "python"}, nil)
	var p struct{ DSN string }
	json.Unmarshal(b, &p)
	at, slash := strings.Index(p.DSN, "@"), strings.LastIndex(p.DSN, "/")
	a.sendEvent(p.DSN[strings.Index(p.DSN, "//")+2:at], p.DSN[slash+1:], ev("Delta", ``))
	delta := a.issueByTitle("Delta")
	merge := func(ids ...int64) (int, []byte) {
		return a.req("POST", "/api/0/organizations/acme/issues/merge", map[string]any{"ids": ids}, nil)
	}
	if code, b := merge(alpha.ID, delta.ID); code != 400 || !strings.Contains(string(b), "same project") {
		t.Fatalf("cross-project merge = %d %s", code, b)
	}
	if code, _ := merge(alpha.ID); code != 400 {
		t.Fatalf("merge one = %d", code)
	}
	if code, _ := merge(alpha.ID, 999999); code != 404 {
		t.Fatalf("merge unknown = %d", code)
	}
	if code, _ := viewer.req("POST", "/api/0/organizations/acme/issues/merge", map[string]any{"ids": []int64{alpha.ID, beta.ID}}); code != 403 {
		t.Fatalf("viewer merge = %d", code)
	}

	// merge beta and gamma into alpha (the busiest)
	code, b := merge(beta.ID, gamma.ID, alpha.ID)
	if code != 200 || !strings.Contains(string(b), fmt.Sprintf(`"id":%d`, alpha.ID)) {
		t.Fatalf("merge = %d %s", code, b)
	}
	got := a.issueByTitle("Alpha")
	if got.Count != 5 || got.UserCount != 2 {
		t.Fatalf("merged alpha: count %d users %d", got.Count, got.UserCount)
	}
	if s := a.search("", "status=all"); s != "Alpha,Delta" {
		t.Fatalf("list after merge: %s", s)
	}
	if s := a.search("environment:staging"); s != "Alpha" {
		t.Fatalf("merged facets: %s", s)
	}
	_, b = a.req("GET", fmt.Sprintf("/api/0/organizations/acme/issues/%d/events?limit=100", alpha.ID), nil, nil)
	if n := strings.Count(string(b), `"eventID"`) + strings.Count(string(b), `"id"`); n < 5 {
		t.Fatalf("events after merge: %s", b)
	}
	// a merged issue's page shows the issue it went into
	_, b = a.req("GET", fmt.Sprintf("/api/0/organizations/acme/issues/%d", gamma.ID), nil, nil)
	if !strings.Contains(string(b), fmt.Sprintf(`"id":%d`, alpha.ID)) {
		t.Fatalf("tombstone page: %s", b)
	}
	// and can't be changed on its own
	if code, _ := a.setIssue(gamma.ID, map[string]any{"status": "resolved"}); code != 404 {
		t.Fatalf("update merged = %d", code)
	}
	act := strings.Join(a.activity(alpha.ID), " | ")
	if !strings.Contains(act, "comment:beta note") || !strings.HasSuffix(act, "merged") {
		t.Fatalf("activity after merge: %s", act)
	}

	// new events of a merged fingerprint land in the merged issue
	a.sendEvent(key, seq, ev("Beta", `,"environment":"staging","user":{"id":"u3"}`))
	if got := a.issueByTitle("Alpha"); got.Count != 6 || got.UserCount != 3 {
		t.Fatalf("routed: count %d users %d", got.Count, got.UserCount)
	}

	// the merged list, then unmerge beta with its two events
	_, b = a.req("GET", fmt.Sprintf("/api/0/organizations/acme/issues/%d/merged", alpha.ID), nil, nil)
	if !strings.Contains(string(b), "Beta") || !strings.Contains(string(b), "Gamma") {
		t.Fatalf("merged list: %s", b)
	}
	code, b = a.req("POST", fmt.Sprintf("/api/0/organizations/acme/issues/%d/unmerge", alpha.ID), map[string]any{"issue": beta.ID}, nil)
	if code != 200 || !strings.Contains(string(b), `"events":2`) {
		t.Fatalf("unmerge = %d %s", code, b)
	}
	if code, _ := a.req("POST", fmt.Sprintf("/api/0/organizations/acme/issues/%d/unmerge", alpha.ID), map[string]any{"issue": beta.ID}, nil); code != 404 {
		t.Fatalf("unmerge twice = %d", code)
	}
	if code, _ := a.req("POST", fmt.Sprintf("/api/0/organizations/acme/issues/%d/unmerge", alpha.ID), map[string]any{"issue": delta.ID}, nil); code != 404 {
		t.Fatalf("unmerge a stranger = %d", code)
	}
	b2 := a.issueByTitle("Beta")
	if b2.Status != "unresolved" || b2.Count != 2 || b2.UserCount != 2 {
		t.Fatalf("unmerged beta: %+v", b2)
	}
	if got := a.issueByTitle("Alpha"); got.Count != 4 {
		t.Fatalf("alpha after unmerge: %d", got.Count)
	}
	// beta's fingerprint routes to beta again
	a.sendEvent(key, seq, ev("Beta", ``))
	if got := a.issueByTitle("Beta"); got.Count != 3 {
		t.Fatalf("beta after unmerge: %d", got.Count)
	}
	if s := a.search("environment:staging"); s != "Alpha,Beta" {
		t.Fatalf("facets after unmerge: %s", s)
	}
}

func TestOwnershipAndGroupingRules(t *testing.T) {
	a := newApp(t, false)
	key, seq := a.bootstrap("python")
	ann := a.join("ann@example.com", "member")
	_ = ann
	path := "/api/0/organizations/acme/projects/web/rules"
	put := func(own, group string) (int, string) {
		code, b := a.req("PUT", path, map[string]string{"ownership": own, "grouping": group}, nil)
		var e struct{ Error string }
		json.Unmarshal(b, &e)
		return code, e.Error
	}
	// validation: bad syntax with its line, owners who aren't members, members can't change rules
	if code, msg := put("path:src/* ann@example.com\n colour:red ann@example.com", ""); code != 400 || !strings.Contains(msg, "line 2") {
		t.Fatalf("bad rule = %d %s", code, msg)
	}
	if code, msg := put("path:src/* stranger@example.com", ""); code != 400 || !strings.Contains(msg, "stranger@example.com") {
		t.Fatalf("non-member owner = %d %s", code, msg)
	}
	if code, msg := put("", "type:KeyError"); code != 400 || !strings.Contains(msg, "grouping rules, line 1") {
		t.Fatalf("bad grouping = %d %s", code, msg)
	}
	if code, _ := ann.req("PUT", path, map[string]string{"ownership": "", "grouping": ""}); code != 403 {
		t.Fatalf("member changed rules: %d", code)
	}
	if code, msg := put(
		"path:app/* o@example.com\npath:app/billing/* Ann@example.com o@example.com\ntags.service:search o@example.com",
		"type:TimeoutError -> timeouts\nmessage:\"*connection reset*\" -> network"); code != 200 {
		t.Fatalf("save = %d %s", code, msg)
	}
	_, b := a.req("GET", path, nil, nil)
	if !strings.Contains(string(b), "timeouts") {
		t.Fatalf("get = %s", b)
	}

	frame := func(file string) string {
		return `"stacktrace":{"frames":[{"filename":"` + file + `","function":"run","in_app":true}]}`
	}
	a.sendEvent(key, seq, `{"exception":{"values":[{"type":"CardError","value":"declined",`+frame("app/billing/charge.py")+`}]}}`)
	a.sendEvent(key, seq, `{"exception":{"values":[{"type":"KeyError","value":"x",`+frame("app/views.py")+`}]}}`)
	a.sendEvent(key, seq, `{"exception":{"values":[{"type":"ValueError","value":"y",`+frame("lib/other.py")+`}]}}`)
	card, keyErr, valErr := a.issueByTitle("CardError"), a.issueByTitle("KeyError"), a.issueByTitle("ValueError")
	if card.Assignee == nil || card.Assignee.Email != "ann@example.com" {
		t.Errorf("billing issue assignee = %+v", card.Assignee)
	}
	if keyErr.Assignee == nil || keyErr.Assignee.Email != "o@example.com" {
		t.Errorf("app issue assignee = %+v", keyErr.Assignee)
	}
	if valErr.Assignee != nil {
		t.Errorf("unowned issue assigned to %+v", valErr.Assignee)
	}
	if act := a.activity(card.ID); len(act) != 1 || act[0] != "assigned" {
		t.Errorf("activity = %v", act)
	}

	// grouping: different timeouts become one issue; so do messages matching a pattern
	a.sendEvent(key, seq, `{"exception":{"values":[{"type":"TimeoutError","value":"db",`+frame("app/db.py")+`}]}}`)
	a.sendEvent(key, seq, `{"exception":{"values":[{"type":"TimeoutError","value":"cache",`+frame("app/cache.py")+`}]}}`)
	a.sendEvent(key, seq, `{"message":"Connection reset by peer 10.0.0.1"}`)
	a.sendEvent(key, seq, `{"message":"upstream: connection reset"}`)
	if got := a.issueByTitle("TimeoutError"); got.Count != 2 {
		t.Errorf("timeouts grouped: %d", got.Count)
	}
	if got := a.issueByTitle("onnection reset"); got.Count != 2 {
		t.Errorf("network grouped: %d", got.Count)
	}
	// the SDK's own fingerprint wins over the rules
	a.sendEvent(key, seq, `{"fingerprint":["mine"],"exception":{"values":[{"type":"TimeoutError","value":"sdk",`+frame("app/x.py")+`}]}}`)
	if got := a.issueByTitle("TimeoutError: cache"); got.Count != 2 {
		t.Errorf("sdk fingerprint was overridden: %d", got.Count)
	}
	if got := a.issueByTitle("TimeoutError: sdk"); got.Count != 1 {
		t.Errorf("sdk issue: %d", got.Count)
	}
}

func TestSimilarIssues(t *testing.T) {
	a := newApp(t, false)
	key, seq := a.bootstrap("python")
	exc := func(typ, file, fn string) string {
		return `{"exception":{"values":[{"type":"` + typ + `","value":"v","stacktrace":{"frames":[{"filename":"` + file +
			`","function":"` + fn + `","in_app":true}]}}]}}`
	}
	a.sendEvent(key, seq, exc("KeyError", "app/cart.py", "total"))
	a.sendEvent(key, seq, exc("ValueError", "app/cart.py", "total")) // same code, other type
	a.sendEvent(key, seq, exc("KeyError", "app/user.py", "load"))    // same type, other code
	a.sendEvent(key, seq, exc("OSError", "app/disk.py", "write"))    // unrelated
	a.sendEvent(key, seq, `{"message":"no stack here"}`)
	a.drain()
	cart := a.issueByID(t, "app/cart.py")
	_, b := a.req("GET", fmt.Sprintf("/api/0/organizations/acme/issues/%d/similar", cart), nil, nil)
	var list []struct {
		Title   string
		Culprit string
		Reasons []string
	}
	json.Unmarshal(b, &list)
	var got []string
	for _, s := range list {
		got = append(got, strings.SplitN(s.Title, ":", 2)[0]+"="+strings.Join(s.Reasons, "+"))
	}
	if want := "ValueError=stack+location,KeyError=type"; strings.Join(got, ",") != want {
		t.Fatalf("similar = %s (want %s) %s", strings.Join(got, ","), want, b)
	}
	if code, _ := a.req("GET", "/api/0/organizations/acme/issues/999999/similar", nil, nil); code != 200 {
		t.Fatalf("unknown issue = %d", code)
	}
}

// issueByID returns the id of the KeyError issue raised in file.
func (a *app) issueByID(t *testing.T, file string) int64 {
	_, b := a.req("GET", "/api/0/organizations/acme/issues?limit=100&query="+url.QueryEscape("KeyError"), nil, nil)
	var resp struct {
		Issues []struct {
			ID      int64
			Culprit string
		}
	}
	json.Unmarshal(b, &resp)
	for _, is := range resp.Issues {
		if strings.Contains(is.Culprit, strings.TrimSuffix(strings.TrimPrefix(file, "app/"), ".py")) {
			return is.ID
		}
	}
	t.Fatalf("no KeyError in %s: %s", file, b)
	return 0
}

func TestCSPReports(t *testing.T) {
	a := newApp(t, false)
	key, seq := a.bootstrap("javascript")
	post := func(ctype, body string) int {
		code, _ := a.req("POST", "/api/"+seq+"/security/?sentry_key="+key, []byte(body), map[string]string{"Content-Type": ctype})
		return code
	}
	legacy := `{"csp-report":{"document-uri":"https://shop.example.com/cart","blocked-uri":"https://evil.example.net/x.js",` +
		`"effective-directive":"script-src-elem","violated-directive":"script-src-elem","original-policy":"script-src 'self'",` +
		`"disposition":"enforce","line-number":12,"source-file":"https://shop.example.com/app.js"}}`
	for i := 0; i < 2; i++ {
		if code := post("application/csp-report", legacy); code != 204 {
			t.Fatalf("csp-report = %d", code)
		}
	}
	modern := `[{"type":"csp-violation","url":"https://shop.example.com/","user_agent":"Mozilla/5.0","body":{` +
		`"documentURL":"https://shop.example.com/","blockedURL":"inline","effectiveDirective":"style-src-attr","disposition":"report"}},` +
		`{"type":"deprecation","body":{}},` +
		`{"type":"csp-violation","body":{"blockedURL":"chrome-extension://abc/inject.js","effectiveDirective":"script-src"}}]`
	if code := post("application/reports+json", modern); code != 204 {
		t.Fatalf("reports+json = %d", code)
	}
	if code := post("application/csp-report", `{"nope":1}`); code != 400 {
		t.Fatalf("bad report = %d", code)
	}
	if code, _ := a.req("POST", "/api/"+seq+"/security/?sentry_key=wrong", []byte(legacy), nil); code != 401 {
		t.Fatalf("bad key = %d", code)
	}

	got := a.issueByTitle("Blocked 'script' from 'evil.example.net'")
	if got.Count != 2 {
		t.Fatalf("grouped csp = %d", got.Count)
	}
	inline := a.issueByTitle("Blocked unsafe inline 'style'")
	if inline.Priority != "low" {
		t.Errorf("csp priority = %s", inline.Priority)
	}
	if s := a.search("csp.directive:script-src-elem"); s != "Blocked 'script' from 'evil.example.net'" {
		t.Errorf("csp tag search = %q", s)
	}
	if s := a.search("csp.blocked:abc"); s != "" {
		t.Errorf("extension noise stored: %q", s)
	}
}
