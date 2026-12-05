package e2e

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func TestFixSuggestions(t *testing.T) {
	var got string
	var auth string
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got, auth = string(b), r.Header.Get("Authorization")
		if r.URL.Path != "/v1/chat/completions" {
			w.WriteHeader(404)
			return
		}
		w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"The list is empty. Check its length first."}}]}`))
	}))
	defer model.Close()

	a := newCloudApp(t, map[string]string{"ERRORLENS_ALLOW_PRIVATE_WEBHOOKS": "true"}, nil)
	key, seq := a.bootstrap("python")
	a.sendEvent(key, seq, `{"level":"error","user":{"email":"jane@example.com"},"exception":{"values":[{"type":"IndexError","value":"list index out of range",`+
		`"stacktrace":{"frames":[{"filename":"app/cart.py","function":"total","lineno":12,"in_app":true,"context_line":"    return items[0].price"}]}}]}}`)
	a.drain()
	_, b := a.req("GET", "/api/0/organizations/acme/issues?query=", nil, nil)
	var issues []struct{ ID int64 }
	json.Unmarshal(b, &issues)
	if len(issues) == 0 {
		var wrapped struct{ Issues []struct{ ID int64 } }
		json.Unmarshal(b, &wrapped)
		issues = wrapped.Issues
	}
	if len(issues) != 1 {
		t.Fatalf("issues: %s", b)
	}
	path := "/api/0/organizations/acme/issues/" + strconv.FormatInt(issues[0].ID, 10) + "/suggest-fix"

	if code, _ := a.req("POST", path, map[string]any{}, nil); code != 400 {
		t.Fatalf("off by default: %d", code)
	}
	if code, b := a.req("PUT", "/api/0/organizations/acme/ai", map[string]any{"enabled": true, "baseUrl": model.URL + "/v1", "model": "local-coder", "apiKey": "sk-test-123"}, nil); code != 204 {
		t.Fatalf("settings = %d %s", code, b)
	}
	_, sb := a.req("GET", "/api/0/organizations/acme/ai", nil, nil)
	if strings.Contains(string(sb), "sk-test") || !strings.Contains(string(sb), `"hasKey":true`) {
		t.Errorf("settings = %s", sb)
	}
	code, b := a.req("POST", path, map[string]any{}, nil)
	if code != 200 || !strings.Contains(string(b), "Check its length") {
		t.Fatalf("suggest = %d %s", code, b)
	}
	if auth != "Bearer sk-test-123" || !strings.Contains(got, "return items[0].price") || !strings.Contains(got, "IndexError") {
		t.Errorf("request to model: %s %s", auth, got)
	}
	if strings.Contains(got, "jane@example.com") {
		t.Errorf("user data sent to the model: %s", got)
	}
}
