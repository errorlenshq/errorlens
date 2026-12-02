package mail

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/errorlenshq/errorlens/internal/config"
)

// AWS's own worked example for Signature Version 4 (IAM ListUsers, from the "create a signed request" guide).
func TestSigV4MatchesAWSExample(t *testing.T) {
	req, _ := http.NewRequest("GET", "https://iam.amazonaws.com/?Action=ListUsers&Version=2010-05-08", nil)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8")
	now, _ := time.Parse("20060102T150405Z", "20150830T123600Z")
	signV4(req, nil, "us-east-1", "iam", "AKIDEXAMPLE", "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY", "", now)
	want := "AWS4-HMAC-SHA256 Credential=AKIDEXAMPLE/20150830/us-east-1/iam/aws4_request, " +
		"SignedHeaders=content-type;host;x-amz-date, " +
		"Signature=5d672d79c15b13162d9279b0855cfba6789a8edb4c82c400e06b5924a6f2b5d7"
	if got := req.Header.Get("Authorization"); got != want {
		t.Fatalf("signature mismatch\n got: %s\nwant: %s", got, want)
	}
}

type captured struct {
	method, path, contentType string
	header                    http.Header
	body                      []byte
}

// fakeAPI answers like a provider and records the request; status/reply control the answer.
func fakeAPI(t *testing.T, status int, reply string) (*httptest.Server, *captured) {
	t.Helper()
	c := &captured{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.method, c.path, c.contentType, c.header = r.Method, r.URL.Path, r.Header.Get("Content-Type"), r.Header.Clone()
		c.body, _ = io.ReadAll(r.Body)
		w.WriteHeader(status)
		io.WriteString(w, reply)
	}))
	t.Cleanup(srv.Close)
	return srv, c
}

func pointAt(m *httpMailer, srv *httptest.Server) *httpMailer {
	u, _ := url.Parse(m.endpoint)
	m.endpoint = srv.URL + u.Path
	m.client = srv.Client()
	return m
}

var testMsg = Message{To: []string{"dev@example.com", "ops@example.com"}, Subject: "New issue: KeyError\nBcc: x", Text: "body\nline 2"}

func jsonBody(t *testing.T, c *captured) map[string]any {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal(c.body, &v); err != nil {
		t.Fatalf("body is not JSON: %s", c.body)
	}
	return v
}

func TestProvidersSendTheRightRequest(t *testing.T) {
	from := Sender{Name: "ErrorLens", Address: "alerts@example.com"}
	cases := []struct {
		name   string
		mailer *httpMailer
		check  func(t *testing.T, c *captured)
	}{
		{"sendgrid", newSendGrid("SG.key", from), func(t *testing.T, c *captured) {
			if c.path != "/v3/mail/send" || c.header.Get("Authorization") != "Bearer SG.key" {
				t.Errorf("path=%s auth=%s", c.path, c.header.Get("Authorization"))
			}
			b := jsonBody(t, c)
			if b["subject"] != "New issue: KeyError Bcc: x" || b["from"].(map[string]any)["email"] != "alerts@example.com" {
				t.Errorf("body = %s", c.body)
			}
			to := b["personalizations"].([]any)[0].(map[string]any)["to"].([]any)
			if len(to) != 2 || b["content"].([]any)[0].(map[string]any)["value"] != "body\nline 2" {
				t.Errorf("body = %s", c.body)
			}
		}},
		{"resend", newResend("re_key", from), func(t *testing.T, c *captured) {
			b := jsonBody(t, c)
			if c.path != "/emails" || c.header.Get("Authorization") != "Bearer re_key" || b["from"] != `"ErrorLens" <alerts@example.com>` ||
				len(b["to"].([]any)) != 2 || b["text"] != "body\nline 2" {
				t.Errorf("path=%s body=%s", c.path, c.body)
			}
		}},
		{"postmark", newPostmark("pm-token", from), func(t *testing.T, c *captured) {
			b := jsonBody(t, c)
			if c.path != "/email" || c.header.Get("X-Postmark-Server-Token") != "pm-token" ||
				b["To"] != "dev@example.com,ops@example.com" || b["TextBody"] != "body\nline 2" || b["MessageStream"] != "outbound" {
				t.Errorf("path=%s body=%s", c.path, c.body)
			}
		}},
		{"brevo", newBrevo("xkeysib", from), func(t *testing.T, c *captured) {
			b := jsonBody(t, c)
			if c.path != "/v3/smtp/email" || c.header.Get("api-key") != "xkeysib" || b["textContent"] != "body\nline 2" ||
				b["sender"].(map[string]any)["email"] != "alerts@example.com" {
				t.Errorf("path=%s body=%s", c.path, c.body)
			}
		}},
		{"mailgun", newMailgun("mg-key", "mg.example.com", "eu", from), func(t *testing.T, c *captured) {
			form, _ := url.ParseQuery(string(c.body))
			user, pass, _ := (&http.Request{Header: c.header}).BasicAuth()
			if c.path != "/v3/mg.example.com/messages" || user != "api" || pass != "mg-key" ||
				len(form["to"]) != 2 || form.Get("text") != "body\nline 2" || form.Get("subject") != "New issue: KeyError Bcc: x" {
				t.Errorf("path=%s auth=%s:%s form=%v", c.path, user, pass, form)
			}
		}},
		{"ses", newSES(sesCreds{region: "eu-west-1", keyID: "AKIDEXAMPLE", secret: "secret", token: "session"}, from), func(t *testing.T, c *captured) {
			b := jsonBody(t, c)
			auth := c.header.Get("Authorization")
			if c.path != "/v2/email/outbound-emails" || !strings.HasPrefix(auth, "AWS4-HMAC-SHA256 Credential=AKIDEXAMPLE/") ||
				!strings.Contains(auth, "/eu-west-1/ses/aws4_request") || c.header.Get("X-Amz-Security-Token") != "session" {
				t.Errorf("path=%s auth=%s", c.path, auth)
			}
			simple := b["Content"].(map[string]any)["Simple"].(map[string]any)
			if simple["Body"].(map[string]any)["Text"].(map[string]any)["Data"] != "body\nline 2" {
				t.Errorf("body = %s", c.body)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "mailgun" && !strings.Contains(tc.mailer.endpoint, "api.eu.mailgun.net") {
				t.Fatalf("eu region endpoint = %s", tc.mailer.endpoint)
			}
			srv, c := fakeAPI(t, 202, `{"id":"1"}`)
			m := pointAt(tc.mailer, srv)
			if err := m.Send(context.Background(), testMsg); err != nil {
				t.Fatal(err)
			}
			if c.method != "POST" {
				t.Errorf("method = %s", c.method)
			}
			tc.check(t, c)

			// A rejected send reports the provider's reason and never the key.
			srv2, _ := fakeAPI(t, 403, `{"message":"The from address does not match a verified Sender Identity"}`)
			m = pointAt(tc.mailer, srv2)
			err := m.Send(context.Background(), testMsg)
			if err == nil || !strings.Contains(err.Error(), "verified Sender Identity") || !strings.Contains(err.Error(), "403") {
				t.Fatalf("error = %v", err)
			}
			for _, secret := range []string{"SG.key", "re_key", "pm-token", "xkeysib", "mg-key", "secret"} {
				if strings.Contains(err.Error(), secret) {
					t.Fatalf("error leaks the key: %v", err)
				}
			}
			// Header injection is refused before anything is sent.
			if err := m.Send(context.Background(), Message{To: []string{"a@example.com\r\nBcc: x@evil.test"}, Subject: "x"}); err == nil {
				t.Fatal("injected recipient accepted")
			}
		})
	}
}

func TestProviderTimeout(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select { // hang until the test ends
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer srv.Close()
	defer close(release) // runs first, so Close doesn't wait on the hung handler
	m := pointAt(newResend("k", Sender{Address: "a@example.com"}), srv)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := m.Send(ctx, testMsg); err == nil {
		t.Fatal("hung provider: no error")
	}
	if time.Since(start) > 3*time.Second {
		t.Fatal("did not give up")
	}
}

func TestEmailConfig(t *testing.T) {
	load := func(env map[string]string) (*config.Config, error) {
		env["ERRORLENS_DATABASE_URL"] = "x"
		return config.Load(func(k string) string { return env[k] })
	}
	// older setups: only SMTP settings
	cfg, err := load(map[string]string{"ERRORLENS_SMTP_HOST": "smtp.example.com", "ERRORLENS_SMTP_FROM": "A <a@example.com>"})
	if err != nil || cfg.Email.Provider != "smtp" || cfg.Email.From != "A <a@example.com>" {
		t.Fatalf("legacy smtp: %+v %v", cfg.Email, err)
	}
	if m, err := New(cfg); err != nil || m == nil {
		t.Fatalf("legacy smtp mailer: %v %v", m, err)
	}
	// no email
	cfg, _ = load(map[string]string{})
	if m, _ := New(cfg); m != nil {
		t.Fatal("mailer without configuration")
	}
	for _, bad := range []map[string]string{
		{"ERRORLENS_EMAIL_PROVIDER": "pigeon"},
		{"ERRORLENS_EMAIL_PROVIDER": "sendgrid", "ERRORLENS_EMAIL_FROM": "a@example.com"},                                // no key
		{"ERRORLENS_EMAIL_PROVIDER": "resend", "ERRORLENS_EMAIL_API_KEY": "k"},                                           // no from
		{"ERRORLENS_EMAIL_PROVIDER": "mailgun", "ERRORLENS_EMAIL_API_KEY": "k", "ERRORLENS_EMAIL_FROM": "a@example.com"}, // no domain
		{"ERRORLENS_EMAIL_PROVIDER": "ses", "ERRORLENS_EMAIL_FROM": "a@example.com"},                                     // no credentials
		{"ERRORLENS_EMAIL_PROVIDER": "smtp", "ERRORLENS_EMAIL_FROM": "a@example.com"},                                    // no host
	} {
		if _, err := load(bad); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
	cfg, err = load(map[string]string{"ERRORLENS_EMAIL_PROVIDER": "SES", "ERRORLENS_EMAIL_FROM": "ErrorLens <a@example.com>",
		"AWS_REGION": "eu-west-1", "AWS_ACCESS_KEY_ID": "id", "AWS_SECRET_ACCESS_KEY": "s"})
	if err != nil || cfg.Email.SESRegion != "eu-west-1" {
		t.Fatalf("ses via AWS_* vars: %+v %v", cfg.Email, err)
	}
	if m, err := New(cfg); err != nil || m.(*httpMailer).endpoint != "https://email.eu-west-1.amazonaws.com/v2/email/outbound-emails" {
		t.Fatalf("ses mailer: %v", err)
	}
	if _, err := load(map[string]string{"ERRORLENS_EMAIL_PROVIDER": "resend", "ERRORLENS_EMAIL_API_KEY": "k", "ERRORLENS_EMAIL_FROM": "not an address"}); err != nil {
		t.Fatal(err) // config accepts it; New rejects it
	}
	cfg, _ = load(map[string]string{"ERRORLENS_EMAIL_PROVIDER": "resend", "ERRORLENS_EMAIL_API_KEY": "k", "ERRORLENS_EMAIL_FROM": "not an address"})
	if _, err := New(cfg); err == nil {
		t.Fatal("invalid sender accepted")
	}
}
