package e2e

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"testing"
)

func TestUserFeedback(t *testing.T) {
	a := newApp(t, false)
	key, seq := a.bootstrap("javascript")
	viewer := a.join("viewer@example.com", "viewer")
	member := a.join("dev@example.com", "member")

	// an error, and feedback about it from the widget (same envelope) and an older SDK's user_report
	evID := "0123456789abcdef0123456789abcdef"
	env := "{}\n{\"type\":\"event\"}\n" + `{"event_id":"` + evID + `","exception":{"values":[{"type":"PayError","value":"x"}]}}` + "\n" +
		"{\"type\":\"feedback\"}\n" + `{"release":"web@1.0","environment":"production","contexts":{"feedback":{"message":"The pay button did nothing. Card 4111 1111 1111 1111",` +
		`"contact_email":"ann@example.com","name":"Ann","url":"https://shop.example.com/pay","associated_event_id":"` + evID + `"}}}` + "\n" +
		"{\"type\":\"user_report\"}\n" + `{"event_id":"` + evID + `","name":"Bob","email":"not an email","comments":"Same here"}` + "\n"
	if code, b := a.req("POST", "/api/"+seq+"/envelope/", []byte(env), map[string]string{"X-ErrorLens-Key": key}); code != 200 {
		t.Fatalf("envelope = %d %s", code, b)
	}
	// your own form, with a URL that must not be stored
	api := "/api/" + seq + "/feedback/?sentry_key=" + key
	if code, _ := a.req("POST", api, map[string]string{"message": "Love the new search", "url": "javascript:alert(1)", "email": "c@example.com"}, nil); code != 204 {
		t.Fatalf("feedback api = %d", code)
	}
	if code, _ := a.req("POST", api, map[string]string{"message": "   "}, nil); code != 400 {
		t.Fatalf("empty feedback = %d", code)
	}
	if code, _ := a.req("POST", "/api/"+seq+"/feedback/?sentry_key=nope", map[string]string{"message": "x"}, nil); code != 401 {
		t.Fatalf("bad key = %d", code)
	}

	// the crash-report form: the script, then the form post
	dsn := url.QueryEscape("http://" + key + "@localhost/" + seq)
	resp := a.raw("GET", "/api/embed/error-page/?dsn="+dsn+"&eventId="+evID, nil, nil)
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/javascript") {
		t.Fatalf("error page script = %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	form := []byte("name=Dee&email=dee%40example.com&comments=It+crashed+on+checkout")
	if code, b := a.req("POST", "/api/embed/error-page/?dsn="+dsn+"&eventId="+evID, form,
		map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Referer": "https://shop.example.com/checkout"}); code != 200 {
		t.Fatalf("error page post = %d %s", code, b)
	}
	if code, _ := a.req("GET", "/api/embed/error-page/?dsn="+url.QueryEscape("http://nope@localhost/"+seq), nil, nil); code != 401 {
		t.Fatalf("error page bad dsn = %d", code)
	}

	a.drain()
	issue := a.issueByTitle("PayError")
	type item struct {
		ID, Name, Email, Message, URL, Source, Status string
		IssueID                                       *int64
	}
	list := func(query string) []item {
		_, b := a.req("GET", "/api/0/organizations/acme/feedback?"+query, nil, nil)
		var out struct{ Feedback []item }
		json.Unmarshal(b, &out)
		return out.Feedback
	}
	all := list("")
	if len(all) != 4 {
		t.Fatalf("feedback = %+v", all)
	}
	byName := map[string]item{}
	for _, f := range all {
		byName[f.Name+"|"+f.Source] = f
	}
	ann := byName["Ann|widget"]
	if ann.Email != "ann@example.com" || ann.URL != "https://shop.example.com/pay" || ann.IssueID == nil || *ann.IssueID != issue.ID {
		t.Errorf("widget feedback = %+v", ann)
	}
	if strings.Contains(ann.Message, "4111") {
		t.Errorf("card number not scrubbed: %s", ann.Message)
	}
	if bob := byName["Bob|crash-report"]; bob.Email != "" || bob.IssueID == nil {
		t.Errorf("user_report = %+v", bob)
	}
	if c := byName["|api"]; c.URL != "" || c.Email != "c@example.com" || c.IssueID != nil {
		t.Errorf("api feedback = %+v", c)
	}
	if d := byName["Dee|crash-report"]; d.URL != "https://shop.example.com/checkout" || d.Message != "It crashed on checkout" {
		t.Errorf("form feedback = %+v", d)
	}
	if got := list("query=" + url.QueryEscape("search")); len(got) != 1 {
		t.Errorf("search = %d", len(got))
	}

	// on the issue
	_, b := a.req("GET", fmt.Sprintf("/api/0/organizations/acme/issues/%d/feedback", issue.ID), nil, nil)
	if n := strings.Count(string(b), `"message"`); n != 3 {
		t.Errorf("issue feedback = %d: %s", n, b)
	}

	// triage: members resolve or mark spam; viewers can't; admins delete
	path := "/api/0/organizations/acme/feedback/" + ann.ID
	if code, _ := viewer.req("PUT", path, map[string]string{"status": "resolved"}); code != 403 {
		t.Errorf("viewer resolve = %d", code)
	}
	if code, _ := member.req("PUT", path, map[string]string{"status": "resolved"}); code != 204 {
		t.Errorf("member resolve = %d", code)
	}
	if code, _ := member.req("PUT", path, map[string]string{"status": "gone"}); code != 400 {
		t.Errorf("bad status = %d", code)
	}
	if len(list("")) != 3 || len(list("status=resolved")) != 1 || len(list("status=all")) != 4 {
		t.Errorf("status filter")
	}
	if code, _ := member.req("DELETE", path, nil); code != 403 {
		t.Errorf("member delete = %d", code)
	}
	if code, _ := a.req("DELETE", path, nil, nil); code != 204 {
		t.Errorf("admin delete = %d", code)
	}
	if code, _ := a.req("DELETE", path, nil, nil); code != 404 {
		t.Errorf("delete twice = %d", code)
	}
}
