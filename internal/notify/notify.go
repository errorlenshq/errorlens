package notify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/errorlenshq/errorlens/internal/mail"
)

// Message is a rendered alert.
type Message struct {
	Subject  string    `json:"subject"`
	Reason   string    `json:"reason"` // "New issue", "Regression", "Spike: 120 events in 5m"
	Title    string    `json:"title"`
	Culprit  string    `json:"culprit"`
	Project  string    `json:"project"`
	Level    string    `json:"level"`
	URL      string    `json:"url"`
	IssueID  int64     `json:"issueId"`
	Count    int64     `json:"count"`
	FiredAt  time.Time `json:"firedAt"`
	RuleName string    `json:"rule"`
	IsTest   bool      `json:"test,omitempty"`
	Org      string    `json:"organization"`
}

// Channel is an alert destination.
type Channel struct {
	Kind   string
	Config ChannelConfig
}

// ChannelConfig holds destination settings.
type ChannelConfig struct {
	URL    string   `json:"url,omitempty"`
	Secret string   `json:"secret,omitempty"` // webhook HMAC secret
	Emails []string `json:"emails,omitempty"`
	ChatID string   `json:"chatId,omitempty"` // telegram
	Region string   `json:"region,omitempty"` // opsgenie: "" or "eu"
}

// Sender delivers messages.
type Sender struct {
	HTTP *http.Client
	Mail mail.Mailer // nil: email is not configured
}

// ErrEmailDisabled is returned for email channels when no email provider is configured.
var ErrEmailDisabled = errors.New("email is not configured on this server (see the email settings in the configuration docs)")

func bytesReader(b []byte) io.Reader { return bytes.NewReader(b) }

// Send delivers m to ch.
func (s *Sender) Send(ctx context.Context, ch Channel, m Message) error {
	switch ch.Kind {
	case "webhook":
		body, _ := json.Marshal(map[string]any{"event": "issue.alert", "data": m})
		headers := map[string]string{}
		if ch.Config.Secret != "" {
			mac := hmac.New(sha256.New, []byte(ch.Config.Secret))
			mac.Write(body)
			headers["X-ErrorLens-Signature"] = "sha256=" + hex.EncodeToString(mac.Sum(nil))
		}
		return post(ctx, s.HTTP, ch.Config.URL, "application/json", body, headers)
	case "slack":
		text := fmt.Sprintf("*%s* · %s\n<%s|%s>\n`%s` · %s · %s", m.Reason, m.Project, m.URL, escSlack(m.Title), escSlack(m.Culprit), m.Level, plural(m.Count, "event"))
		body, _ := json.Marshal(map[string]any{"text": text, "unfurl_links": false})
		return post(ctx, s.HTTP, ch.Config.URL, "application/json", body, nil)
	case "discord":
		content := fmt.Sprintf("**%s** · %s\n[%s](%s)\n`%s` · %s · %s", m.Reason, m.Project, clip(m.Title, 300), m.URL, clip(m.Culprit, 200), m.Level, plural(m.Count, "event"))
		body, _ := json.Marshal(map[string]any{"content": clip(content, 1900), "allowed_mentions": map[string]any{"parse": []string{}}})
		return post(ctx, s.HTTP, ch.Config.URL, "application/json", body, nil)
	case "email":
		return s.email(ctx, ch.Config.Emails, m)
	case "teams":
		return post(ctx, s.HTTP, ch.Config.URL, "application/json", teamsCard(m), nil)
	case "pagerduty":
		return s.pagerDuty(ctx, ch.Config.Secret, m)
	case "opsgenie":
		return s.opsgenie(ctx, ch.Config, m)
	case "telegram":
		text := fmt.Sprintf("%s · %s\n%s\n%s · %s\n%s", m.Reason, m.Project, clip(m.Title, 300), clip(m.Culprit, 200), m.Level, m.URL)
		body, _ := json.Marshal(map[string]any{"chat_id": ch.Config.ChatID, "text": clip(text, 3500), "disable_web_page_preview": true})
		err := post(ctx, s.HTTP, "https://api.telegram.org/bot"+ch.Config.Secret+"/sendMessage", "application/json", body, nil)
		if err != nil && ch.Config.Secret != "" { // the token is part of the URL: keep it out of the recorded error
			return errors.New(strings.ReplaceAll(err.Error(), ch.Config.Secret, "<token>"))
		}
		return err
	}
	return fmt.Errorf("unknown channel kind %q", ch.Kind)
}

func (s *Sender) email(ctx context.Context, to []string, m Message) error {
	if s.Mail == nil {
		return ErrEmailDisabled
	}
	if len(to) == 0 {
		return errors.New("no recipients")
	}
	body := fmt.Sprintf("%s in %s\n\n%s\n%s\n\nLevel: %s\nEvents: %d\nRule: %s\n\nOpen: %s\n",
		m.Reason, m.Project, m.Title, m.Culprit, m.Level, m.Count, m.RuleName, m.URL)
	return s.Mail.Send(ctx, mail.Message{To: to, Subject: m.Subject, Text: body})
}

func escSlack(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(clip(s, 300))
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func plural(n int64, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

// resolves reports whether m says a problem is over (a monitor or metric alert recovered).
func resolves(m Message) bool {
	r := strings.ToLower(m.Reason)
	return strings.Contains(r, "resolved") || strings.Contains(r, "recovered")
}

// dedupKey ties a problem's trigger and resolve together: the same rule and link.
func dedupKey(m Message) string {
	h := sha256.Sum256([]byte(m.Org + "\x00" + m.RuleName + "\x00" + m.URL + "\x00" + m.Title))
	return hex.EncodeToString(h[:16])
}

func teamsCard(m Message) []byte {
	card := map[string]any{
		"type": "AdaptiveCard", "version": "1.4", "$schema": "http://adaptivecards.io/schemas/adaptive-card.json",
		"body": []any{
			map[string]any{"type": "TextBlock", "text": m.Reason + " · " + m.Project, "weight": "Bolder", "wrap": true},
			map[string]any{"type": "TextBlock", "text": clip(m.Title, 300), "wrap": true},
			map[string]any{"type": "TextBlock", "text": clip(m.Culprit, 200) + " · " + m.Level, "isSubtle": true, "wrap": true},
		},
		"actions": []any{map[string]any{"type": "Action.OpenUrl", "title": "Open in ErrorLens", "url": m.URL}},
	}
	body, _ := json.Marshal(map[string]any{"type": "message", "attachments": []any{
		map[string]any{"contentType": "application/vnd.microsoft.card.adaptive", "content": card},
	}})
	return body
}

func (s *Sender) pagerDuty(ctx context.Context, routingKey string, m Message) error {
	action := "trigger"
	if resolves(m) {
		action = "resolve"
	}
	severity := map[string]string{"fatal": "critical", "error": "error", "warning": "warning"}[m.Level]
	if severity == "" {
		severity = "info"
	}
	body, _ := json.Marshal(map[string]any{
		"routing_key": routingKey, "event_action": action, "dedup_key": dedupKey(m),
		"payload": map[string]any{"summary": clip(m.Reason+": "+m.Title, 1000), "source": "ErrorLens · " + m.Project, "severity": severity,
			"custom_details": map[string]any{"culprit": m.Culprit, "events": m.Count, "rule": m.RuleName}},
		"links": []any{map[string]any{"href": m.URL, "text": "Open in ErrorLens"}},
	})
	return post(ctx, s.HTTP, "https://events.pagerduty.com/v2/enqueue", "application/json", body, nil)
}

func (s *Sender) opsgenie(ctx context.Context, cfg ChannelConfig, m Message) error {
	base := "https://api.opsgenie.com"
	if cfg.Region == "eu" {
		base = "https://api.eu.opsgenie.com"
	}
	headers := map[string]string{"Authorization": "GenieKey " + cfg.Secret}
	alias := dedupKey(m)
	if resolves(m) {
		return post(ctx, s.HTTP, base+"/v2/alerts/"+alias+"/close?identifierType=alias", "application/json", []byte(`{"source":"ErrorLens"}`), headers)
	}
	priority := map[string]string{"fatal": "P1", "error": "P2", "warning": "P3"}[m.Level]
	if priority == "" {
		priority = "P4"
	}
	body, _ := json.Marshal(map[string]any{"message": clip(m.Reason+": "+m.Title, 130), "alias": alias, "description": clip(m.Culprit+"\n"+m.URL, 15000),
		"source": "ErrorLens", "priority": priority, "tags": []string{"errorlens", m.Project}, "details": map[string]string{"url": m.URL, "rule": m.RuleName}})
	return post(ctx, s.HTTP, base+"/v2/alerts", "application/json", body, headers)
}
