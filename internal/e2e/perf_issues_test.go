package e2e

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/errorlenshq/errorlens/internal/perf"
)

func TestPerformanceIssues(t *testing.T) {
	a := newApp(t, false)
	a.worker.Handle(perf.JobKind, perf.Store(a.db))
	key, seq := a.bootstrap("python")
	auth := map[string]string{"X-ErrorLens-Key": key}
	now := float64(time.Now().Unix())

	// a request that loads each order's items one query at a time
	nPlusOne := func(eventID int, name string) string {
		var spans []string
		for i := 0; i < 10; i++ {
			spans = append(spans, fmt.Sprintf(`{"span_id":"s%d","parent_span_id":"a1a1a1a1a1a1a1a1","op":"db","description":"SELECT * FROM items WHERE order_id = %d","start_timestamp":%f,"timestamp":%f}`,
				i, 100+i, now+float64(i)*0.02, now+float64(i)*0.02+0.015))
		}
		return fmt.Sprintf(`{"type":"transaction","event_id":"%032x","transaction":"%s","start_timestamp":%f,"timestamp":%f,"release":"api@1",
			"contexts":{"trace":{"trace_id":"%032x","span_id":"a1a1a1a1a1a1a1a1","op":"http.server"}},"spans":[%s]}`,
			eventID, name, now, now+0.4, eventID, strings.Join(spans, ","))
	}
	send := func(payload string) {
		t.Helper()
		env := fmt.Sprintf("{}\n{\"type\":\"transaction\",\"length\":%d}\n%s\n", len(payload), payload)
		if code, b := a.req("POST", "/api/"+seq+"/envelope/", []byte(env), auth); code != 200 {
			t.Fatalf("envelope = %d %s", code, b)
		}
	}
	send(nPlusOne(1, "GET /orders"))
	send(nPlusOne(1, "GET /orders")) // the SDK sends it again
	// a slow query in the same endpoint: another issue, and not "similar" to the N+1
	send(fmt.Sprintf(`{"type":"transaction","event_id":"%032x","transaction":"GET /orders","start_timestamp":%f,"timestamp":%f,
		"contexts":{"trace":{"trace_id":"%032x","span_id":"d1d1d1d1d1d1d1d1","op":"http.server"}},
		"spans":[{"span_id":"e1","parent_span_id":"d1d1d1d1d1d1d1d1","op":"db","description":"SELECT sum(total) FROM orders WHERE created_at > '2026-01-01'","start_timestamp":%f,"timestamp":%f}]}`,
		4, now, now+2, 4, now, now+1.5))
	// a healthy request makes no issue
	send(fmt.Sprintf(`{"type":"transaction","event_id":"%032x","transaction":"GET /health","start_timestamp":%f,"timestamp":%f,
		"contexts":{"trace":{"trace_id":"%032x","span_id":"b1b1b1b1b1b1b1b1","op":"http.server"}},
		"spans":[{"span_id":"c1","parent_span_id":"b1b1b1b1b1b1b1b1","op":"db","description":"SELECT 1","start_timestamp":%f,"timestamp":%f}]}`,
		2, now, now+0.01, 2, now, now+0.001))
	a.drain()

	type issueRow struct {
		ID       int64
		Title    string
		Culprit  string
		Level    string
		Category string
		Count    int
	}
	var list []issueRow
	issues := func(query string) (int, []issueRow) {
		code, b := a.req("GET", "/api/0/organizations/acme/issues?query="+url.QueryEscape(query), nil, nil)
		var out struct{ Issues []issueRow }
		json.Unmarshal(b, &out)
		return code, out.Issues
	}
	_, list = issues("category:performance")
	if len(list) != 2 {
		t.Fatalf("performance issues = %+v", list)
	}
	is := list[0]
	if !strings.HasPrefix(is.Title, "N+1") {
		is = list[1]
	}
	if is.Title != "N+1 Query: SELECT * FROM items WHERE order_id = %s" || is.Culprit != "GET /orders" || is.Level != "warning" ||
		is.Category != "performance" || is.Count != 1 {
		t.Errorf("issue = %+v", is)
	}
	_, b := a.req("GET", fmt.Sprintf("/api/0/organizations/acme/issues/%d/similar", is.ID), nil, nil)
	if strings.TrimSpace(string(b)) != "[]" {
		t.Errorf("similar to the N+1 = %s", b)
	}
	// errors only: none
	if _, list = issues("category:error"); len(list) != 0 {
		t.Errorf("error issues = %+v", list)
	}
	if code, _ := issues("category:slow"); code != 400 {
		t.Errorf("bad category = %d", code)
	}

	// the event explains the problem and links the trace
	_, b = a.req("GET", fmt.Sprintf("/api/0/organizations/acme/issues/%d/events/latest", is.ID), nil, nil)
	var ev struct {
		Payload struct {
			Contexts struct {
				Trace struct {
					TraceID string `json:"trace_id"`
				}
				Performance struct {
					Type      string
					SpanCount int `json:"span_count"`
					Detail    string
				}
			}
			Tags map[string]any
		}
	}
	json.Unmarshal(b, &ev)
	pc := ev.Payload.Contexts.Performance
	if pc.Type != perf.NPlusOneDB || pc.SpanCount != 10 || !strings.Contains(pc.Detail, "10 times") ||
		ev.Payload.Contexts.Trace.TraceID != fmt.Sprintf("%032x", 1) {
		t.Errorf("event = %s", b)
	}
	// and the trace lists it with its errors
	_, b = a.req("GET", "/api/0/organizations/acme/traces/"+fmt.Sprintf("%032x", 1), nil, nil)
	if !strings.Contains(string(b), "N+1 Query") {
		t.Errorf("trace = %s", b)
	}

	// with detection off, new problems make no issues
	_, b = a.req("GET", "/api/0/organizations/acme/projects/web/", nil, nil)
	var ps map[string]any
	json.Unmarshal(b, &ps)
	if ps["detectPerformanceIssues"] != true {
		t.Errorf("default setting = %v", ps["detectPerformanceIssues"])
	}
	ps["detectPerformanceIssues"] = false
	delete(ps, "id")
	delete(ps, "slug")
	delete(ps, "keys")
	if code, b := a.req("PUT", "/api/0/organizations/acme/projects/web/", ps, nil); code != 200 {
		t.Fatalf("settings = %d %s", code, b)
	}
	_, b = a.req("GET", "/api/0/organizations/acme/projects/web/", nil, nil)
	if !strings.Contains(string(b), `"detectPerformanceIssues":false`) {
		t.Errorf("settings = %s", b)
	}
	send(nPlusOne(3, "GET /invoices"))
	a.drain()
	if _, list = issues("category:performance"); len(list) != 2 {
		t.Errorf("after turning detection off = %+v", list)
	}
}
