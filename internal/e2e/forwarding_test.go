package e2e

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/errorlenshq/errorlens/internal/forward"
	"github.com/errorlenshq/errorlens/internal/notify"
	"github.com/errorlenshq/errorlens/internal/process"
	"github.com/errorlenshq/errorlens/internal/sourcemap"
)

func TestDataForwarding(t *testing.T) {
	var mu sync.Mutex
	var hooks, hec []*http.Request
	var hookBodies, hecBodies []string
	dest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		if strings.HasSuffix(r.URL.Path, "/services/collector/event") {
			hec, hecBodies = append(hec, r), append(hecBodies, string(b))
		} else {
			hooks, hookBodies = append(hooks, r), append(hookBodies, string(b))
		}
	}))
	defer dest.Close()

	a := newCloudApp(t, map[string]string{"ERRORLENS_ALLOW_PRIVATE_WEBHOOKS": "true"}, nil)
	fw := &forward.Service{DB: a.db, HTTP: notify.NewHTTPClient(true), Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	a.worker.Handle(process.JobKind, (&process.Processor{DB: a.db, SourceMaps: &sourcemap.Resolver{DB: a.db}, OnOutcome: fw.OnOutcome}).Handle)
	a.worker.Handle(forward.JobKind, fw.Deliver)
	key, seq := a.bootstrap("python")

	base := "/api/0/organizations/acme/projects/web/forwarders"
	for _, bad := range []map[string]any{
		{"kind": "webhook", "config": map[string]string{"url": "file:///etc/passwd"}},
		{"kind": "splunk", "config": map[string]string{"url": dest.URL}}, // no token
		{"kind": "s3", "config": map[string]string{"bucket": "B!", "accessKeyId": "AKIA1234"}, "secret": "x"},
		{"kind": "ftp"},
	} {
		if code, _ := a.req("POST", base, bad, nil); code != 400 {
			t.Errorf("%v = %d", bad, code)
		}
	}
	if code, b := a.req("POST", base, map[string]any{"kind": "webhook", "config": map[string]string{"url": dest.URL + "/hook"}, "secret": "s3cret"}, nil); code != 200 {
		t.Fatalf("webhook = %d %s", code, b)
	}
	code, b := a.req("POST", base, map[string]any{"kind": "splunk", "config": map[string]string{"url": dest.URL, "index": "errors"}, "secret": "hec-token-1"}, nil)
	if code != 200 {
		t.Fatalf("splunk = %d %s", code, b)
	}
	_, b = a.req("GET", base, nil, nil)
	if strings.Contains(string(b), "s3cret") || strings.Contains(string(b), "hec-token") {
		t.Fatalf("secret listed: %s", b)
	}

	a.sendEvent(key, seq, `{"message":"boom","level":"error","user":{"email":"jane@example.com"},"extra":{"password":"hunter2"}}`)
	a.drain()
	mu.Lock()
	defer mu.Unlock()
	if len(hooks) != 1 || len(hec) != 1 {
		t.Fatalf("webhook %d, hec %d deliveries", len(hooks), len(hec))
	}
	mac := hmac.New(sha256.New, []byte("s3cret"))
	mac.Write([]byte(hookBodies[0]))
	if hooks[0].Header.Get("X-ErrorLens-Signature") != "sha256="+hex.EncodeToString(mac.Sum(nil)) {
		t.Errorf("webhook signature = %q", hooks[0].Header.Get("X-ErrorLens-Signature"))
	}
	if strings.Contains(hookBodies[0], "hunter2") {
		t.Errorf("forwarded an unscrubbed value: %s", hookBodies[0])
	}
	var ev struct {
		Index string `json:"index"`
		Event struct {
			Project string `json:"project"`
		} `json:"event"`
	}
	json.Unmarshal([]byte(hecBodies[0]), &ev)
	if hec[0].Header.Get("Authorization") != "Splunk hec-token-1" || ev.Index != "errors" || ev.Event.Project != "web" {
		t.Errorf("hec = %v %s", hec[0].Header, hecBodies[0])
	}
}
