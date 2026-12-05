package e2e

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/errorlenshq/errorlens/internal/perf"
)

func TestSLOsAndStatusPage(t *testing.T) {
	a := newApp(t, false)
	a.worker.Handle(perf.JobKind, perf.Store(a.db))
	key, seq := a.bootstrap("python")
	viewer := a.join("viewer@example.com", "viewer")
	now := float64(time.Now().Add(-time.Minute).Unix())
	for i := 0; i < 10; i++ {
		status, dur := "ok", 0.1
		if i < 2 {
			status = "internal_error"
		}
		if i < 3 {
			dur = 2
		}
		tx := fmt.Sprintf(`{"type":"transaction","event_id":"%032x","transaction":"GET /api","start_timestamp":%f,"timestamp":%f,`+
			`"contexts":{"trace":{"trace_id":"%032x","span_id":"a1a1a1a1a1a1a1a1","op":"http.server","status":"%s"}}}`, i+1, now, now+dur, i+1, status)
		env := `{"event_id":"` + fmt.Sprintf("%032x", i+1) + `"}` + "\n" + `{"type":"transaction"}` + "\n" + tx + "\n"
		if code, b := a.req("POST", "/api/"+seq+"/envelope/", []byte(env), map[string]string{"X-ErrorLens-Key": key}); code != 200 {
			t.Fatalf("envelope = %d %s", code, b)
		}
	}
	a.drain()

	if code, _ := viewer.req("POST", "/api/0/organizations/acme/slos", map[string]any{"project": "web", "name": "x", "kind": "availability", "target": 99, "windowDays": 7}); code != 403 {
		t.Errorf("viewer made an SLO: %d", code)
	}
	for _, slo := range []map[string]any{
		{"project": "web", "name": "API availability", "kind": "availability", "target": 90, "windowDays": 30},
		{"project": "web", "name": "API latency", "kind": "latency", "target": 80, "windowDays": 7, "thresholdMs": 500, "transaction": "GET /api"},
	} {
		if code, b := a.req("POST", "/api/0/organizations/acme/slos", slo, nil); code != 200 {
			t.Fatalf("slo = %d %s", code, b)
		}
	}
	if code, _ := a.req("POST", "/api/0/organizations/acme/slos", map[string]any{"project": "web", "name": "bad", "kind": "availability", "target": 100, "windowDays": 7}, nil); code != 400 {
		t.Errorf("target 100 accepted")
	}
	_, b := viewer.req("GET", "/api/0/organizations/acme/slos", nil)
	var slos []struct {
		Name            string
		Total, Good     int64
		SLI             *float64
		BudgetRemaining *float64
	}
	json.Unmarshal(b, &slos)
	got := map[string][3]float64{}
	for _, s := range slos {
		if s.SLI == nil || s.BudgetRemaining == nil {
			t.Fatalf("no SLI: %s", b)
		}
		got[s.Name] = [3]float64{float64(s.Total), *s.SLI, *s.BudgetRemaining}
	}
	// availability: 8 of 10 good, target 90% allows 10% bad, 20% bad = budget at -100%
	if g := got["API availability"]; g[0] != 10 || g[1] != 80 || g[2] > -99.9 || g[2] < -100.1 {
		t.Errorf("availability = %v", g)
	}
	// latency: 7 of 10 under 500 ms, target 80% allows 20%, 30% slow = -50%
	if g := got["API latency"]; g[1] != 70 || g[2] > -49.9 || g[2] < -50.1 {
		t.Errorf("latency = %v", g)
	}

	// Status page from an uptime monitor.
	var org, proj, mon string
	a.db.Pool.QueryRow(t.Context(), `SELECT org_id::text, id::text FROM projects`).Scan(&org, &proj)
	a.db.Pool.QueryRow(t.Context(), `INSERT INTO monitors (id, org_id, project_id, slug, name, kind, url, status)
		VALUES (gen_random_uuid(), $1, $2, 'api', 'Public API', 'uptime', 'https://internal.example/health', 'ok') RETURNING id::text`, org, proj).Scan(&mon)
	a.db.Pool.Exec(t.Context(), `INSERT INTO monitor_checkins (id, org_id, monitor_id, status, started_at)
		SELECT gen_random_uuid(), $1, $2, CASE WHEN g % 4 = 0 THEN 'error' ELSE 'ok' END, now() - g * interval '1 minute' FROM generate_series(1, 8) g`, org, mon)
	if code, _ := a.req("POST", "/api/0/organizations/acme/status-pages", map[string]any{"slug": "Bad Slug!", "title": "Acme", "monitorIds": []string{mon}, "published": true}, nil); code != 400 {
		t.Errorf("bad slug accepted")
	}
	if code, b := a.req("POST", "/api/0/organizations/acme/status-pages", map[string]any{"slug": "acme", "title": "Acme status", "monitorIds": []string{mon}, "published": true}, nil); code != 200 {
		t.Fatalf("status page = %d %s", code, b)
	}
	resp, err := http.Get(a.srv.URL + "/status/acme")
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || !strings.Contains(string(page), "Public API") || !strings.Contains(string(page), "All systems operational") {
		t.Fatalf("page = %d %s", resp.StatusCode, page)
	}
	if strings.Contains(string(page), "internal.example") {
		t.Errorf("monitored URL is public")
	}
	resp, _ = http.Get(a.srv.URL + "/status/acme.json")
	j, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(j), `"uptime":75`) {
		t.Errorf("json = %s", j)
	}
	if resp, _ := http.Get(a.srv.URL + "/status/nope"); resp.StatusCode != 404 {
		t.Errorf("unknown page = %d", resp.StatusCode)
	}
}
