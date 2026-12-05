package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type recorder struct {
	reqs   []*http.Request
	bodies []string
}

func (r *recorder) RoundTrip(req *http.Request) (*http.Response, error) {
	b, _ := io.ReadAll(req.Body)
	r.reqs = append(r.reqs, req)
	r.bodies = append(r.bodies, string(b))
	return &http.Response{StatusCode: 202, Body: io.NopCloser(strings.NewReader("{}")), Header: http.Header{}}, nil
}

func TestMoreChannels(t *testing.T) {
	rec := &recorder{}
	s := &Sender{HTTP: &http.Client{Transport: rec}}
	m := Message{Reason: "Metric alert critical", Title: "Checkout slow", Project: "web", Level: "error", URL: "https://errorlens.example/acme/alerts", RuleName: "slow", Org: "acme"}
	ctx := context.Background()
	for _, ch := range []Channel{
		{Kind: "teams", Config: ChannelConfig{URL: "https://example.webhook.office.com/x"}},
		{Kind: "pagerduty", Config: ChannelConfig{Secret: "R0UT1NGKEY0000000000000000000000"}},
		{Kind: "opsgenie", Config: ChannelConfig{Secret: "0000-1111-2222-3333-4444", Region: "eu"}},
		{Kind: "telegram", Config: ChannelConfig{Secret: "123456:ABCdefGHIjklMNOpqrSTUvwxYZ0123456789", ChatID: "-100123"}},
	} {
		if err := s.Send(ctx, ch, m); err != nil {
			t.Fatalf("%s: %v", ch.Kind, err)
		}
	}
	wantURLs := []string{"https://example.webhook.office.com/x", "https://events.pagerduty.com/v2/enqueue",
		"https://api.eu.opsgenie.com/v2/alerts", "https://api.telegram.org/bot123456:ABCdefGHIjklMNOpqrSTUvwxYZ0123456789/sendMessage"}
	for i, u := range wantURLs {
		if rec.reqs[i].URL.String() != u {
			t.Errorf("request %d to %s, want %s", i, rec.reqs[i].URL, u)
		}
		if !json.Valid([]byte(rec.bodies[i])) {
			t.Errorf("request %d body not JSON: %s", i, rec.bodies[i])
		}
	}
	if !strings.Contains(rec.bodies[1], `"event_action":"trigger"`) || rec.reqs[2].Header.Get("Authorization") != "GenieKey 0000-1111-2222-3333-4444" {
		t.Errorf("pagerduty/opsgenie = %s %v", rec.bodies[1], rec.reqs[2].Header)
	}

	// recovering resolves the same incident
	m.Reason = "Metric alert resolved"
	s.Send(ctx, Channel{Kind: "pagerduty", Config: ChannelConfig{Secret: "R0UT1NGKEY0000000000000000000000"}}, m)
	s.Send(ctx, Channel{Kind: "opsgenie", Config: ChannelConfig{Secret: "k"}}, m)
	var trig, res map[string]any
	json.Unmarshal([]byte(rec.bodies[1]), &trig)
	json.Unmarshal([]byte(rec.bodies[4]), &res)
	if res["event_action"] != "resolve" || res["dedup_key"] != trig["dedup_key"] {
		t.Errorf("resolve = %v, trigger = %v", res, trig)
	}
	if u := rec.reqs[5].URL.String(); !strings.HasPrefix(u, "https://api.opsgenie.com/v2/alerts/") || !strings.HasSuffix(u, "/close?identifierType=alias") {
		t.Errorf("opsgenie close = %s", u)
	}
}
