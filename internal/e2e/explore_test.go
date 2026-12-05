package e2e

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestExploreAndDashboards(t *testing.T) {
	a := newApp(t, false)
	key, seq := a.bootstrap("python")
	for _, lvl := range []string{"error", "error", "warning"} {
		a.sendEvent(key, seq, `{"message":"boom","level":"`+lvl+`","release":"api@1","tags":{"region":"eu"}}`)
	}
	a.drain()

	run := func(q map[string]any) (int, map[string]any) {
		code, b := a.req("POST", "/api/0/organizations/acme/explore", q, nil)
		var out map[string]any
		json.Unmarshal(b, &out)
		return code, out
	}
	code, res := run(map[string]any{"dataset": "errors", "aggregate": "count", "groupBy": "level", "period": "24h"})
	if code != 200 || res["total"].(float64) != 3 {
		t.Fatalf("explore = %d %v", code, res)
	}
	table := res["table"].([]any)
	if first := table[0].(map[string]any); first["group"] != "error" || first["value"].(float64) != 2 {
		t.Errorf("table = %v", table)
	}
	if code, res = run(map[string]any{"dataset": "errors", "groupBy": "tag:region", "filters": []map[string]string{{"field": "level", "op": "!=", "value": "warning"}}}); code != 200 ||
		res["total"].(float64) != 2 || res["table"].([]any)[0].(map[string]any)["group"] != "eu" {
		t.Errorf("tag group = %d %v", code, res)
	}
	// nothing outside the lists gets into SQL
	for _, bad := range []map[string]any{
		{"dataset": "users"},
		{"dataset": "errors", "aggregate": "sum(1); DROP TABLE events"},
		{"dataset": "errors", "groupBy": "e.payload"},
		{"dataset": "errors", "groupBy": "tag:x'); --"},
		{"dataset": "errors", "filters": []map[string]string{{"field": "level", "op": "OR 1=1 --", "value": "x"}}},
		{"dataset": "transactions", "aggregate": "users"},
	} {
		if code, _ := run(bad); code != 400 {
			t.Errorf("%v = %d, want 400", bad, code)
		}
	}
	if code, res = run(map[string]any{"dataset": "transactions", "aggregate": "p95", "period": "7d"}); code != 200 {
		t.Errorf("transactions p95 = %d %v", code, res)
	}
	if code, res = run(map[string]any{"dataset": "logs", "filters": []map[string]string{{"field": "body", "op": "~", "value": "50%_"}}}); code != 200 {
		t.Errorf("logs contains = %d %v", code, res)
	}

	dash := map[string]any{"title": "Errors", "widgets": []map[string]any{
		{"title": "By level", "display": "bar", "source": "explore", "query": map[string]any{"dataset": "errors", "groupBy": "level"}},
		{"title": "Orders", "display": "number", "source": "metric", "metric": map[string]string{"name": "orders.placed", "agg": "sum"}},
	}}
	code, b := a.req("POST", "/api/0/organizations/acme/dashboards", dash, nil)
	var d struct{ ID string }
	json.Unmarshal(b, &d)
	if code != 200 || d.ID == "" {
		t.Fatalf("create dashboard = %d %s", code, b)
	}
	bad := map[string]any{"title": "x", "widgets": []map[string]any{{"source": "explore", "query": map[string]any{"dataset": "nope"}}}}
	if code, _ := a.req("PUT", "/api/0/organizations/acme/dashboards/"+d.ID, bad, nil); code != 400 {
		t.Errorf("invalid widget = %d", code)
	}
	_, b = a.req("GET", "/api/0/organizations/acme/dashboards/"+d.ID, nil, nil)
	if !strings.Contains(string(b), `"By level"`) || !strings.Contains(string(b), `"orders.placed"`) {
		t.Errorf("dashboard = %s", b)
	}
	if code, _ := a.req("DELETE", "/api/0/organizations/acme/dashboards/"+d.ID, nil, nil); code != 204 {
		t.Errorf("delete = %d", code)
	}
}
