package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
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
	ID       int64
	Status   string
	Priority string
	Count    int64
	Assignee *struct{ ID, Email string }
	Archive  *struct {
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
