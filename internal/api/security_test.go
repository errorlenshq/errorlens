package api_test

import (
	"encoding/base32"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/errorlenshq/errorlens/internal/api"
	"github.com/errorlenshq/errorlens/internal/auth"
)

// enableMFA turns on two-factor authentication for c's account through the API.
func enableMFA(t *testing.T, c *client) {
	t.Helper()
	setup := mustDo(t, c, 200, "POST", "/api/0/auth/mfa/setup", map[string]string{})
	secret, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(setup["secret"].(string))
	if err != nil {
		t.Fatal(err)
	}
	mustDo(t, c, 200, "POST", "/api/0/auth/mfa/confirm", map[string]string{"code": auth.TOTPCode(secret, time.Now())})
}

func TestOrganizationCanRequireTwoFactor(t *testing.T) {
	w := newWorld(t)
	acme := "/api/0/organizations/acme"
	// The owner must use two-factor first; admins can't change the setting at all.
	if code, body, _ := w.owner.do("PUT", acme+"/security", map[string]bool{"require2fa": true}); code != 400 {
		t.Fatalf("enabled without owner 2FA: %d %v", code, body)
	}
	if code, _, _ := w.admin.do("PUT", acme+"/security", map[string]bool{"require2fa": true}); code != 403 {
		t.Fatalf("admin changed security settings: %d", code)
	}
	enableMFA(t, w.owner)
	mustDo(t, w.owner, 200, "PUT", acme+"/security", map[string]bool{"require2fa": true})

	// Members without two-factor are stopped at the organization, with a clear reason...
	code, body, _ := w.member.do("GET", acme+"/issues", nil)
	if code != 403 || body["code"] != "mfa_required" || !strings.Contains(body["error"].(string), "two-factor") {
		t.Fatalf("member without 2FA = %d %v", code, body)
	}
	// ...but can still reach their account to turn it on, and the setting itself.
	mustDo(t, w.member, 200, "GET", "/api/0/auth/mfa", nil)
	if code, sec, _ := w.member.do("GET", acme+"/security", nil); code != 200 || sec["require2fa"] != true {
		t.Fatalf("security settings = %d %v", code, sec)
	}
	enableMFA(t, w.member)
	mustDo(t, w.member, 200, "GET", acme+"/issues", nil)
	// The owner keeps access throughout; other organizations are unaffected.
	mustDo(t, w.owner, 200, "GET", acme+"/issues", nil)
	mustDo(t, w.out, 200, "GET", "/api/0/organizations/beta/issues", nil)
	// Turning it off lifts the requirement.
	mustDo(t, w.owner, 200, "PUT", acme+"/security", map[string]bool{"require2fa": false})
	mustDo(t, w.viewer, 200, "GET", acme+"/issues", nil)
}

func TestNewSignInAlert(t *testing.T) {
	mailer := &captureMailer{}
	_, newClient := newEnvOpts(t, nil, func(s *api.Server) { s.WithMailer(mailer) })
	setupOwner(t, newClient) // first device: nothing to compare with, no alert
	count := func() int {
		time.Sleep(200 * time.Millisecond) // the alert is sent in the background
		mailer.mu.Lock()
		defer mailer.mu.Unlock()
		n := 0
		for _, m := range mailer.sent {
			if strings.Contains(m.Subject, "New sign-in") {
				n++
			}
		}
		return n
	}
	login := func(ua string) {
		c := newClient()
		code, _, _ := c.do("POST", "/api/0/auth/login", map[string]string{"email": "owner@example.com", "password": pw}, "User-Agent", ua)
		if code != 204 {
			t.Fatalf("login = %d", code)
		}
	}
	login("Go-http-client/1.1") // same browser and network as setup
	if n := count(); n != 0 {
		t.Fatalf("alert for a known device: %d", n)
	}
	login("Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) Safari/604.1")
	if n := count(); n != 1 {
		t.Fatalf("new device alerts = %d, want 1", n)
	}
	msg := mailer.last(t, "owner@example.com")
	if !strings.Contains(msg.Text, "iPhone") || !strings.Contains(msg.Text, "/account") {
		t.Fatalf("alert text = %q", msg.Text)
	}
	login("Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) Safari/604.1")
	if n := count(); n != 1 {
		t.Fatalf("second sign-in from the same new device alerted again: %d", n)
	}
}

func TestSecurityHeaders(t *testing.T) {
	get := func(srvURL, path string) http.Header {
		t.Helper()
		resp, err := http.Get(srvURL + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.Header
	}
	srv, _ := newEnv(t) // http:// public URL
	h := get(srv.URL, "/")
	csp := h.Get("Content-Security-Policy")
	for _, want := range []string{"default-src 'self'", "script-src 'self'", "object-src 'none'", "frame-ancestors 'none'", "base-uri 'none'"} {
		if !strings.Contains(csp, want) {
			t.Errorf("CSP lacks %q: %s", want, csp)
		}
	}
	if strings.Contains(csp, "unsafe-eval") || strings.Contains(strings.Split(csp, "style-src")[0], "unsafe-inline") {
		t.Errorf("CSP allows unsafe scripts: %s", csp)
	}
	for k, v := range map[string]string{"X-Content-Type-Options": "nosniff", "X-Frame-Options": "DENY", "Referrer-Policy": "no-referrer",
		"Cross-Origin-Opener-Policy": "same-origin", "Cross-Origin-Resource-Policy": "same-origin"} {
		if h.Get(k) != v {
			t.Errorf("%s = %q, want %q", k, h.Get(k), v)
		}
	}
	if h.Get("Strict-Transport-Security") != "" {
		t.Error("HSTS sent for an http:// server")
	}
	// SDK ingest is called from other sites' pages: no cross-origin isolation there.
	if ing := get(srv.URL, "/api/1/envelope/"); ing.Get("Cross-Origin-Resource-Policy") != "" {
		t.Error("ingest responses carry CORP")
	}
	// HTTPS public URL: HSTS on.
	httpsSrv, _ := newEnvWith(t, map[string]string{"ERRORLENS_PUBLIC_URL": "https://errors.example.com"})
	if v := get(httpsSrv.URL, "/healthz").Get("Strict-Transport-Security"); v != "max-age=31536000" {
		t.Errorf("HSTS = %q", v)
	}
}
