package api_test

import (
	"strings"
	"testing"

	"github.com/errorlenshq/errorlens/internal/api"
)

func TestAdminEmailSettingsAndTest(t *testing.T) {
	mailer := &captureMailer{}
	env := map[string]string{"ERRORLENS_EMAIL_PROVIDER": "resend", "ERRORLENS_EMAIL_API_KEY": "re_secret_key",
		"ERRORLENS_EMAIL_FROM": "ErrorLens <alerts@example.com>"}
	_, newClient := newEnvOpts(t, env, func(s *api.Server) { s.WithMailer(mailer) })
	owner := setupOwner(t, newClient) // the first account is the instance administrator

	code, info, _ := owner.do("GET", "/api/0/admin/email", nil)
	if code != 200 || info["enabled"] != true || info["provider"] != "resend" || info["from"] != "ErrorLens <alerts@example.com>" {
		t.Fatalf("email info = %d %v", code, info)
	}
	for k, v := range info {
		if s, ok := v.(string); ok && strings.Contains(s, "re_secret_key") {
			t.Fatalf("credentials exposed in %s", k)
		}
	}
	if code, body, _ := owner.do("POST", "/api/0/admin/email/test", map[string]string{"to": "Me@Example.com"}); code != 200 || body["to"] != "me@example.com" {
		t.Fatalf("test email = %d %v", code, body)
	}
	if msg := mailer.last(t, "me@example.com"); !strings.Contains(msg.Text, "email is set up") {
		t.Fatalf("test email body = %q", msg.Text)
	}
	if code, _, _ := owner.do("POST", "/api/0/admin/email/test", map[string]string{"to": "not an address"}); code != 400 {
		t.Fatalf("invalid address = %d", code)
	}
	mailer.fail = true
	if code, body, _ := owner.do("POST", "/api/0/admin/email/test", map[string]string{"to": "me@example.com"}); code != 502 || !strings.Contains(body["error"].(string), "provider down") {
		t.Fatalf("failing provider = %d %v", code, body)
	}

	// Organization members who aren't instance administrators can't see or use it.
	mailer.fail = false
	owner.do("POST", "/api/0/organizations/acme/members", map[string]string{"email": "dev@example.com", "role": "admin"})
	m := inviteLink.FindStringSubmatch(mailer.last(t, "dev@example.com").Text)
	dev := newClient()
	if code, _, _ := dev.do("POST", "/api/0/invitations/"+m[1]+"/accept", map[string]string{"name": "Dev", "password": pw}); code != 200 {
		t.Fatalf("accept = %d", code)
	}
	if code, _, _ := dev.do("GET", "/api/0/admin/email", nil); code != 403 {
		t.Fatalf("org admin read instance email settings: %d", code)
	}
	if code, _, _ := dev.do("POST", "/api/0/admin/email/test", map[string]string{"to": "x@example.com"}); code != 403 {
		t.Fatalf("org admin sent a test email: %d", code)
	}
	if code, _, _ := newClient().do("GET", "/api/0/admin/email", nil); code != 401 {
		t.Fatalf("signed out: %d", code)
	}
}

func TestAdminEmailWhenOff(t *testing.T) {
	_, newClient := newEnv(t)
	owner := setupOwner(t, newClient)
	if code, info, _ := owner.do("GET", "/api/0/admin/email", nil); code != 200 || info["enabled"] != false {
		t.Fatalf("email info = %d %v", code, info)
	}
	if code, _, _ := owner.do("POST", "/api/0/admin/email/test", map[string]string{"to": "me@example.com"}); code != 400 {
		t.Fatalf("test without email = %d", code)
	}
}
