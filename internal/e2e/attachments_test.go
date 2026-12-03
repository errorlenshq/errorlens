package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

func attachmentEnvelope(eventID, typ string, files map[string]string) []byte {
	var b strings.Builder
	b.WriteString(`{"event_id":"` + eventID + `"}` + "\n")
	b.WriteString(`{"type":"event"}` + "\n")
	b.WriteString(`{"event_id":"` + eventID + `","exception":{"values":[{"type":"` + typ + `","value":"x"}]}}` + "\n")
	for name, body := range files {
		ct := "text/plain"
		if strings.HasSuffix(name, ".html") {
			ct = "text/html"
		}
		fmt.Fprintf(&b, `{"type":"attachment","length":%d,"filename":"%s","content_type":"%s"}`+"\n%s\n", len(body), name, ct, body)
	}
	return []byte(b.String())
}

func TestAttachments(t *testing.T) {
	for _, encrypted := range []bool{false, true} {
		t.Run(fmt.Sprint("encrypted=", encrypted), func(t *testing.T) {
			a := newApp(t, encrypted)
			key, seq := a.bootstrap("python")
			send := func(env []byte) {
				t.Helper()
				if code, b := a.req("POST", "/api/"+seq+"/envelope/", env, map[string]string{"X-ErrorLens-Key": key}); code != 200 {
					t.Fatalf("envelope = %d %s", code, b)
				}
			}
			send(attachmentEnvelope("11111111111111111111111111111111", "AttachError", map[string]string{
				"app.log":             "line 1\nsecret-ish log line\n",
				"../../etc/evil.html": "<script>alert(1)</script>",
			}))
			issue := a.issueByTitle("AttachError")
			_, b := a.req("GET", fmt.Sprintf("/api/0/organizations/acme/issues/%d/events/latest", issue.ID), nil, nil)
			var ev struct {
				Attachments []struct {
					ID, Name, ContentType string
					Size                  int
				}
			}
			json.Unmarshal(b, &ev)
			if len(ev.Attachments) != 2 || ev.Attachments[0].Name != "app.log" || ev.Attachments[1].Name != "evil.html" {
				t.Fatalf("attachments = %+v", ev.Attachments)
			}

			// stored encrypted when a key is configured
			var raw []byte
			var sealed bool
			a.db.Pool.QueryRow(context.Background(), `SELECT data, sealed FROM attachments WHERE name = 'app.log'`).Scan(&raw, &sealed)
			if sealed != encrypted || strings.Contains(string(raw), "secret-ish") == encrypted {
				t.Fatalf("sealed=%v plaintext visible=%v", sealed, strings.Contains(string(raw), "secret-ish"))
			}

			// downloads: exact bytes, always as an opaque file
			for _, at := range ev.Attachments {
				resp := a.rawBody("GET", "/api/0/organizations/acme/attachments/"+at.ID)
				body, _ := io.ReadAll(resp.Body)
				resp.Body.Close()
				if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "application/octet-stream" ||
					!strings.HasPrefix(resp.Header.Get("Content-Disposition"), "attachment") ||
					!strings.Contains(resp.Header.Get("Content-Security-Policy"), "sandbox") ||
					resp.Header.Get("X-Content-Type-Options") != "nosniff" {
					t.Fatalf("download %s: %d %v", at.Name, resp.StatusCode, resp.Header)
				}
				if at.Name == "app.log" && string(body) != "line 1\nsecret-ish log line\n" {
					t.Fatalf("content = %q", body)
				}
			}
			if code, _ := a.req("GET", "/api/0/organizations/acme/attachments/00000000-0000-0000-0000-000000000000", nil, nil); code != 404 {
				t.Fatalf("unknown attachment = %d", code)
			}

			// turned off for the project: nothing more is stored
			_, b = a.req("GET", "/api/0/organizations/acme/projects/web/", nil, nil)
			var ps map[string]any
			json.Unmarshal(b, &ps)
			req := map[string]any{"name": ps["name"], "platform": ps["platform"], "retentionDays": ps["retentionDays"],
				"scrubDefaults": ps["scrubDefaults"], "scrubIp": ps["scrubIp"], "sensitiveFields": []string{}, "safeFields": []string{},
				"storeAttachments": false}
			if code, b := a.req("PUT", "/api/0/organizations/acme/projects/web/", req, nil); code != 200 {
				t.Fatalf("settings = %d %s", code, b)
			}
			send(attachmentEnvelope("22222222222222222222222222222222", "NoAttach", map[string]string{"b.log": "b"}))
			a.issueByTitle("NoAttach")
			var n int
			a.db.Pool.QueryRow(context.Background(), `SELECT count(*) FROM attachments`).Scan(&n)
			if n != 2 {
				t.Fatalf("attachments after turning storage off = %d", n)
			}
		})
	}
}

// rawBody sends a request and returns the response with its body still open.
func (a *app) rawBody(method, path string) *http.Response {
	a.t.Helper()
	r, _ := http.NewRequest(method, a.srv.URL+path, nil)
	resp, err := a.http.Do(r)
	if err != nil {
		a.t.Fatal(err)
	}
	return resp
}
