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
	"github.com/errorlenshq/errorlens/internal/mail"
)

type mailbox struct{ sent []mail.Message }

func (m *mailbox) Send(_ context.Context, msg mail.Message) error {
	m.sent = append(m.sent, msg)
	return nil
}

func TestWorkflowNotifications(t *testing.T) {
	a := newApp(t, false)
	key, seq := a.bootstrap("python")
	bob := a.join("bob@example.com", "member")
	a.sendEvent(key, seq, `{"message":"boom","level":"error"}`)
	a.drain()
	var issue int64
	var bobID string
	a.db.Pool.QueryRow(context.Background(), `SELECT id FROM issues LIMIT 1`).Scan(&issue)
	a.db.Pool.QueryRow(context.Background(), `SELECT id::text FROM users WHERE email = 'bob@example.com'`).Scan(&bobID)

	box := &mailbox{}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	orgURL := func(org, path string) string { return "https://el.example/" + org + "/" + path }
	run := func() {
		if err := api.NotifyWorkflow(context.Background(), a.db, box, orgURL, log); err != nil {
			t.Fatal(err)
		}
	}
	issuePath := fmt.Sprintf("/api/0/organizations/acme/issues/%d", issue)
	if code, b := a.req("PUT", issuePath, map[string]any{"assignee": bobID}, nil); code != 200 {
		t.Fatalf("assign = %d %s", code, b)
	}
	a.req("POST", issuePath+"/comments", map[string]string{"text": "Looking at the logs"}, nil)
	bob.req("POST", issuePath+"/comments", map[string]string{"text": "my own comment"}) // no email to yourself
	run()
	if len(box.sent) != 2 || box.sent[0].To[0] != "bob@example.com" || !strings.Contains(box.sent[0].Subject, "Assigned to you") ||
		!strings.Contains(box.sent[1].Text, "Looking at the logs") {
		t.Fatalf("emails = %+v", box.sent)
	}
	run() // every entry is handled once
	if len(box.sent) != 2 {
		t.Fatalf("sent again: %d", len(box.sent))
	}

	// bob turns comment emails off
	if code, b := bob.req("PUT", "/api/0/organizations/acme/notifications", map[string]bool{"assigned": true, "comments": false, "regressions": true}); code != 200 {
		t.Fatalf("settings = %d %s", code, b)
	}
	_, b := bob.req("GET", "/api/0/organizations/acme/notifications", nil)
	var st api.NotificationSettings
	json.Unmarshal(b, &st)
	if st.Comments || !st.Assigned {
		t.Fatalf("settings = %s", b)
	}
	a.req("POST", issuePath+"/comments", map[string]string{"text": "another"}, nil)
	run()
	if len(box.sent) != 2 {
		t.Errorf("comment email despite setting: %+v", box.sent[len(box.sent)-1])
	}
}
