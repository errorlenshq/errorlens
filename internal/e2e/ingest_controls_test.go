package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/errorlenshq/errorlens/internal/api"
	"github.com/errorlenshq/errorlens/internal/usage"
)

func errEnvelope(ev string) []byte {
	return []byte("{}\n{\"type\":\"event\"}\n" + ev + "\n")
}

func (a *app) storedEvents() int {
	a.t.Helper()
	a.drain()
	var n int
	a.db.Pool.QueryRow(context.Background(), `SELECT count(*) FROM events`).Scan(&n)
	return n
}

// Inbound filters drop noise before storage, without counting it against the quota.
func TestInboundFiltersAtIngest(t *testing.T) {
	var server *api.Server
	a := newCloudApp(t, map[string]string{}, func(s *api.Server) { server = s })
	key, seq := a.bootstrap("javascript")
	send := func(ev string) int {
		code, _ := a.req("POST", "/api/"+seq+"/envelope/", errEnvelope(ev), map[string]string{"X-ErrorLens-Key": key})
		return code
	}
	extension := `{"exception":{"values":[{"type":"TypeError","value":"x","stacktrace":{"frames":[{"abs_path":"chrome-extension://abc/c.js"}]}}]}}`
	real := `{"exception":{"values":[{"type":"TypeError","value":"cart is undefined"}]},"request":{"url":"https://shop.example/cart"}}`

	// Off by default: everything is stored.
	send(extension)
	if n := a.storedEvents(); n != 1 {
		t.Fatalf("filters off: %d events stored", n)
	}

	_, body := a.req("GET", "/api/0/organizations/acme/projects/web/", nil, nil)
	var ps map[string]any
	json.Unmarshal(body, &ps)
	ps["filters"] = map[string]any{"browserExtensions": true, "localhost": true, "webCrawlers": true,
		"errorMessages": []string{"*ResizeObserver*"}, "releases": []string{"*-dev"}}
	for _, k := range []string{"id", "slug", "keys"} {
		delete(ps, k)
	}
	if code, b := a.req("PUT", "/api/0/organizations/acme/projects/web/", ps, nil); code != 200 {
		t.Fatalf("save filters = %d %s", code, b)
	}
	_, body = a.req("GET", "/api/0/organizations/acme/projects/web/", nil, nil)
	if !strings.Contains(string(body), `"browserExtensions":true`) || !strings.Contains(string(body), `"*ResizeObserver*"`) {
		t.Fatalf("filters not saved: %s", body)
	}
	// A bad pattern is refused.
	ps["filters"] = map[string]any{"errorMessages": []string{strings.Repeat("x", 300)}}
	if code, _ := a.req("PUT", "/api/0/organizations/acme/projects/web/", ps, nil); code != 400 {
		t.Fatalf("over-long pattern = %d", code)
	}

	for name, ev := range map[string]string{
		"extension": extension,
		"localhost": `{"message":"x","request":{"url":"http://localhost:3000/"}}`,
		"crawler":   `{"message":"x","request":{"headers":{"User-Agent":"Googlebot/2.1"}}}`,
		"message":   `{"message":"ResizeObserver loop completed with undelivered notifications."}`,
		"release":   `{"message":"x","release":"web@2-dev"}`,
	} {
		if code := send(ev); code != 200 {
			t.Errorf("%s: filtered events still answer 200, got %d", name, code)
		}
	}
	if code := send(real); code != 200 {
		t.Fatalf("real error = %d", code)
	}
	if n := a.storedEvents(); n != 2 {
		t.Fatalf("after filtering: %d events stored, want 2 (the first unfiltered one and the real error)", n)
	}
	// Filtered events are counted, and not as accepted (the meter writes its counts in batches).
	server.Ingest().Meter.Flush(context.Background())
	var accepted, filtered int
	a.db.Pool.QueryRow(context.Background(), `SELECT COALESCE(sum(events_accepted),0), COALESCE(sum(events_filtered),0) FROM usage_daily`).Scan(&accepted, &filtered)
	if accepted != 2 || filtered != 5 {
		t.Fatalf("usage accepted=%d filtered=%d, want 2 and 5", accepted, filtered)
	}
	// the Stats page: per category and outcome, with what the SDK discarded itself
	report := "{}\n{\"type\":\"client_report\"}\n{\"discarded_events\":[{\"reason\":\"sample_rate\",\"category\":\"transaction\",\"quantity\":7}]}\n"
	if code, b := a.req("POST", "/api/"+seq+"/envelope/", []byte(report), map[string]string{"X-ErrorLens-Key": key}); code != 200 {
		t.Fatalf("client report = %d %s", code, b)
	}
	server.Ingest().Meter.Flush(context.Background())
	_, b := a.req("GET", "/api/0/organizations/acme/stats?period=24h", nil, nil)
	for _, want := range []string{`{"key":"error","outcome":"accepted","count":2}`, `{"key":"error","outcome":"filtered","count":5}`,
		`{"key":"transaction","outcome":"client_discarded","count":7}`, `{"key":"web","outcome":"filtered","count":5}`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("stats lack %s: %s", want, b)
		}
	}
}

// A DSN key's own rate limit.
func TestPerKeyRateLimit(t *testing.T) {
	a := newCloudApp(t, map[string]string{}, nil)
	key, seq := a.bootstrap("python")
	_, body := a.req("GET", "/api/0/organizations/acme/projects/web/", nil, nil)
	var ps struct {
		Keys []struct{ ID string } `json:"keys"`
	}
	json.Unmarshal(body, &ps)
	keyURL := "/api/0/organizations/acme/projects/web/keys/" + ps.Keys[0].ID
	if code, b := a.req("PUT", keyURL, map[string]any{"rateLimit": map[string]int{"count": 3, "window": 60}}, nil); code != 200 {
		t.Fatalf("set limit = %d %s", code, b)
	}
	for _, bad := range []any{map[string]int{"count": 0, "window": 60}, map[string]int{"count": 5, "window": 0}, "lots"} {
		if code, _ := a.req("PUT", keyURL, map[string]any{"rateLimit": bad}, nil); code != 400 {
			t.Errorf("bad limit %v = %d", bad, code)
		}
	}
	codes := []int{}
	var retry string
	for i := 0; i < 5; i++ {
		resp := a.raw("POST", "/api/"+seq+"/envelope/", errEnvelope(fmt.Sprintf(`{"message":"n%d"}`, i)), map[string]string{"X-ErrorLens-Key": key})
		codes = append(codes, resp.StatusCode)
		if resp.StatusCode == 429 {
			retry = resp.Header.Get("Retry-After")
		}
	}
	if fmt.Sprint(codes) != "[200 200 200 429 429]" || retry == "" {
		t.Fatalf("codes = %v, Retry-After = %q", codes, retry)
	}
	// Removing the limit (null) lifts it; the key stays active.
	if code, _ := a.req("PUT", keyURL, map[string]any{"rateLimit": nil}, nil); code != 200 {
		t.Fatalf("remove limit = %d", code)
	}
	if resp := a.raw("POST", "/api/"+seq+"/envelope/", errEnvelope(`{"message":"after"}`), map[string]string{"X-ErrorLens-Key": key}); resp.StatusCode != 200 {
		t.Fatalf("after removing the limit = %d", resp.StatusCode)
	}
}

// Spike protection: an organization with a quota can't spend it all in one burst.
func TestSpikeProtection(t *testing.T) {
	var server *api.Server
	a := newCloudApp(t, map[string]string{}, func(s *api.Server) { server = s })
	key, seq := a.bootstrap("python")
	a.db.Pool.Exec(context.Background(), `UPDATE organizations SET monthly_event_quota = 25000`)
	// cap = max(10 × 0 history, 25000/50 = 500, 50) = 500 (below the server-wide burst of 1,000 per project):
	// send events in batches of 100 per envelope
	batch := func() int {
		var b strings.Builder
		b.WriteString("{}\n")
		for i := 0; i < 100; i++ {
			b.WriteString("{\"type\":\"event\"}\n{\"message\":\"burst\"}\n")
		}
		resp := a.raw("POST", "/api/"+seq+"/envelope/", []byte(b.String()), map[string]string{"X-ErrorLens-Key": key})
		if resp.StatusCode == 429 && !strings.Contains(resp.Header.Get("X-Sentry-Rate-Limits"), "spike_protection") {
			t.Fatalf("429 without the spike reason: %v", resp.Header)
		}
		return resp.StatusCode
	}
	ok := 0
	for i := 0; i < 8; i++ {
		if batch() == 200 {
			ok++
		}
	}
	if ok != 5 {
		t.Fatalf("accepted %d batches of 100, want 5 (the 500-event hourly cap)", ok)
	}
	// Owners can turn it off; the meter picks the setting up when it next refreshes (within 15 s), which a
	// fresh meter does at once.
	if code, b := a.req("PUT", "/api/0/organizations/acme/security", map[string]bool{"spikeProtection": false}, nil); code != 200 {
		t.Fatalf("turn off = %d %s", code, b)
	}
	_, body := a.req("GET", "/api/0/organizations/acme/security", nil, nil)
	if !strings.Contains(string(body), `"spikeProtection":false`) || !strings.Contains(string(body), `"hasQuota":true`) {
		t.Fatalf("security settings = %s", body)
	}
	server.Ingest().Meter.Flush(context.Background())
	server.Ingest().Meter = usage.NewMeter(a.db, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if code := batch(); code != 200 {
		t.Fatalf("spike protection off, still refused: %d", code)
	}
}
