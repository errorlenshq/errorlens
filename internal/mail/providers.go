package mail

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// httpMailer sends through an email provider's HTTP API. Useful where outgoing SMTP ports are blocked,
// as they are on many cloud hosts.
type httpMailer struct {
	provider string
	endpoint string // API URL; tests point it at a local server
	from     Sender
	client   *http.Client
	build    func(h *httpMailer, m Message) (*http.Request, error)
	okStatus func(code int) bool

	apiKey string
	ses    *sesCreds
}

type sesCreds struct{ region, keyID, secret, token string }

var defaultClient = &http.Client{Timeout: sendTimeout}

func ok2xx(code int) bool { return code >= 200 && code < 300 }

func (h *httpMailer) Send(ctx context.Context, m Message) error {
	if err := check(m); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	req, err := h.build(h, m)
	if err != nil {
		return err
	}
	req = req.WithContext(ctx)
	req.Header.Set("User-Agent", "ErrorLens")
	resp, err := h.client.Do(req)
	if err != nil {
		return fmt.Errorf("%s: %w", h.provider, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if !h.okStatus(resp.StatusCode) {
		return fmt.Errorf("%s: %s: %s", h.provider, resp.Status, providerMessage(body))
	}
	return nil
}

// providerMessage pulls a readable error out of a provider's response, never more than a short line.
func providerMessage(body []byte) string {
	var v map[string]any
	if json.Unmarshal(body, &v) == nil {
		for _, k := range []string{"message", "Message", "error", "errors", "detail"} {
			if x, ok := v[k]; ok {
				b, _ := json.Marshal(x)
				return clip(strings.Trim(string(b), `"`), 300)
			}
		}
	}
	return clip(strings.TrimSpace(string(body)), 300)
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

func jsonRequest(endpoint string, body any) (*http.Request, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	return req, nil
}

type nameEmail struct {
	Email string `json:"email"`
	Name  string `json:"name,omitempty"`
}

func recipients(to []string) []nameEmail {
	out := make([]nameEmail, len(to))
	for i, a := range to {
		out[i] = nameEmail{Email: a}
	}
	return out
}

// SendGrid: https://www.twilio.com/docs/sendgrid/api-reference/mail-send/mail-send
func newSendGrid(apiKey string, from Sender) *httpMailer {
	return &httpMailer{provider: "sendgrid", endpoint: "https://api.sendgrid.com/v3/mail/send", from: from, apiKey: apiKey,
		client: defaultClient, okStatus: ok2xx,
		build: func(h *httpMailer, m Message) (*http.Request, error) {
			req, err := jsonRequest(h.endpoint, map[string]any{
				"personalizations": []any{map[string]any{"to": recipients(m.To)}},
				"from":             nameEmail{Email: h.from.Address, Name: h.from.Name},
				"subject":          oneLine(m.Subject),
				"content":          []any{map[string]string{"type": "text/plain", "value": m.Text}},
			})
			if err == nil {
				req.Header.Set("Authorization", "Bearer "+h.apiKey)
			}
			return req, err
		}}
}

// Resend: https://resend.com/docs/api-reference/emails/send-email
func newResend(apiKey string, from Sender) *httpMailer {
	return &httpMailer{provider: "resend", endpoint: "https://api.resend.com/emails", from: from, apiKey: apiKey,
		client: defaultClient, okStatus: ok2xx,
		build: func(h *httpMailer, m Message) (*http.Request, error) {
			req, err := jsonRequest(h.endpoint, map[string]any{
				"from": h.from.String(), "to": m.To, "subject": oneLine(m.Subject), "text": m.Text,
			})
			if err == nil {
				req.Header.Set("Authorization", "Bearer "+h.apiKey)
			}
			return req, err
		}}
}

// Postmark: https://postmarkapp.com/developer/api/email-api
func newPostmark(serverToken string, from Sender) *httpMailer {
	return &httpMailer{provider: "postmark", endpoint: "https://api.postmarkapp.com/email", from: from, apiKey: serverToken,
		client: defaultClient, okStatus: ok2xx,
		build: func(h *httpMailer, m Message) (*http.Request, error) {
			req, err := jsonRequest(h.endpoint, map[string]any{
				"From": h.from.String(), "To": strings.Join(m.To, ","), "Subject": oneLine(m.Subject),
				"TextBody": m.Text, "MessageStream": "outbound",
			})
			if err == nil {
				req.Header.Set("X-Postmark-Server-Token", h.apiKey)
			}
			return req, err
		}}
}

// Brevo: https://developers.brevo.com/reference/sendtransacemail
func newBrevo(apiKey string, from Sender) *httpMailer {
	return &httpMailer{provider: "brevo", endpoint: "https://api.brevo.com/v3/smtp/email", from: from, apiKey: apiKey,
		client: defaultClient, okStatus: ok2xx,
		build: func(h *httpMailer, m Message) (*http.Request, error) {
			req, err := jsonRequest(h.endpoint, map[string]any{
				"sender": nameEmail{Email: h.from.Address, Name: h.from.Name}, "to": recipients(m.To),
				"subject": oneLine(m.Subject), "textContent": m.Text,
			})
			if err == nil {
				req.Header.Set("api-key", h.apiKey)
			}
			return req, err
		}}
}

// Mailgun: https://documentation.mailgun.com/docs/mailgun/api-reference/send/mailgun/messages
func newMailgun(apiKey, domain, region string, from Sender) *httpMailer {
	host := "api.mailgun.net"
	if region == "eu" {
		host = "api.eu.mailgun.net"
	}
	return &httpMailer{provider: "mailgun", endpoint: "https://" + host + "/v3/" + url.PathEscape(domain) + "/messages",
		from: from, apiKey: apiKey, client: defaultClient, okStatus: ok2xx,
		build: func(h *httpMailer, m Message) (*http.Request, error) {
			form := url.Values{"from": {h.from.String()}, "subject": {oneLine(m.Subject)}, "text": {m.Text}}
			for _, to := range m.To {
				form.Add("to", to)
			}
			req, err := http.NewRequest(http.MethodPost, h.endpoint, strings.NewReader(form.Encode()))
			if err == nil {
				req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				req.SetBasicAuth("api", h.apiKey)
			}
			return req, err
		}}
}

// Amazon SES (API v2, SendEmail): https://docs.aws.amazon.com/ses/latest/APIReference-V2/API_SendEmail.html
func newSES(c sesCreds, from Sender) *httpMailer {
	return &httpMailer{provider: "ses", endpoint: "https://email." + c.region + ".amazonaws.com/v2/email/outbound-emails",
		from: from, ses: &c, client: defaultClient, okStatus: ok2xx,
		build: func(h *httpMailer, m Message) (*http.Request, error) {
			body, err := json.Marshal(map[string]any{
				"FromEmailAddress": h.from.String(),
				"Destination":      map[string]any{"ToAddresses": m.To},
				"Content": map[string]any{"Simple": map[string]any{
					"Subject": map[string]string{"Data": oneLine(m.Subject), "Charset": "UTF-8"},
					"Body":    map[string]any{"Text": map[string]string{"Data": m.Text, "Charset": "UTF-8"}},
				}},
			})
			if err != nil {
				return nil, err
			}
			req, err := http.NewRequest(http.MethodPost, h.endpoint, bytes.NewReader(body))
			if err != nil {
				return nil, err
			}
			req.Header.Set("Content-Type", "application/json")
			signV4(req, body, h.ses.region, "ses", h.ses.keyID, h.ses.secret, h.ses.token, time.Now())
			return req, nil
		}}
}
