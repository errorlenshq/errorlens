package e2e

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/errorlenshq/errorlens/internal/api"
)

func TestMetricAlerts(t *testing.T) {
	a := newApp(t, false)
	key, seq := a.bootstrap("python")
	for i := 0; i < 3; i++ {
		a.sendEvent(key, seq, `{"message":"boom","level":"error"}`)
	}
	a.drain()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	tick := func() {
		if err := api.MetricAlertTick(context.Background(), a.db, log); err != nil {
			t.Fatal(err)
		}
	}
	list := func() []api.MetricAlert {
		_, b := a.req("GET", "/api/0/organizations/acme/alerts/metric", nil, nil)
		var out []api.MetricAlert
		json.Unmarshal(b, &out)
		return out
	}

	body := map[string]any{"name": "Error burst", "source": "explore", "query": map[string]any{"dataset": "errors", "aggregate": "count"},
		"comparison": "above", "warning": 1, "critical": 2, "windowMinutes": 60, "enabled": true}
	code, b := a.req("POST", "/api/0/organizations/acme/alerts/metric", body, nil)
	if code != 200 {
		t.Fatalf("create = %d %s", code, b)
	}
	var created api.MetricAlert
	json.Unmarshal(b, &created)
	tick()
	if l := list(); len(l) != 1 || l[0].State != "critical" || l[0].LastValue == nil || *l[0].LastValue != 3 {
		t.Fatalf("after tick = %+v", l)
	}
	var queued int
	a.db.Pool.QueryRow(context.Background(), `SELECT count(*) FROM jobs WHERE kind = $1`, api.MetricAlertNotifyJob).Scan(&queued)
	if queued != 1 {
		t.Errorf("notifications queued = %d, want 1", queued)
	}

	body["critical"], body["warning"] = 10, 5
	if code, b := a.req("PUT", "/api/0/organizations/acme/alerts/metric/"+created.ID, body, nil); code != 200 {
		t.Fatalf("update = %d %s", code, b)
	}
	tick()
	if l := list(); l[0].State != "ok" {
		t.Errorf("after raising thresholds = %+v", l[0])
	}

	for _, bad := range []map[string]any{
		{"name": "x", "source": "explore", "query": map[string]any{"dataset": "errors"}, "warning": 5, "critical": 2, "windowMinutes": 60},
		{"name": "x", "source": "explore", "query": map[string]any{"dataset": "nope"}, "critical": 2, "windowMinutes": 60},
		{"name": "x", "source": "crash_free", "query": map[string]any{}, "comparison": "below", "critical": 99, "windowMinutes": 5},
		{"name": "x", "source": "metric", "query": map[string]any{"name": "orders"}, "critical": 1, "windowMinutes": 0},
		{"name": "x", "source": "explore", "query": map[string]any{"dataset": "errors"}, "critical": 1, "windowMinutes": 60, "channelIds": []string{"00000000-0000-0000-0000-000000000001"}},
	} {
		if code, b := a.req("POST", "/api/0/organizations/acme/alerts/metric", bad, nil); code != 400 {
			t.Errorf("%v = %d %s", bad, code, b)
		}
	}
	// a crash-free rate with no sessions has nothing to measure and stays ok
	cf := map[string]any{"name": "Crash-free", "source": "crash_free", "query": map[string]any{}, "comparison": "below", "critical": 99, "windowMinutes": 60, "enabled": true}
	if code, b := a.req("POST", "/api/0/organizations/acme/alerts/metric", cf, nil); code != 200 {
		t.Fatalf("crash-free = %d %s", code, b)
	}
	tick()
	for _, x := range list() {
		if x.Name == "Crash-free" && (x.State != "ok" || x.LastValue != nil) {
			t.Errorf("crash-free without sessions = %+v", x)
		}
	}
	if code, _ := a.req("DELETE", "/api/0/organizations/acme/alerts/metric/"+created.ID, nil, nil); code != 204 {
		t.Errorf("delete = %d", code)
	}
	if l := list(); len(l) != 1 || !strings.Contains(l[0].Name, "Crash") {
		t.Errorf("after delete = %+v", l)
	}
}
