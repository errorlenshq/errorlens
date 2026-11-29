package api_test

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/errorlenshq/errorlens/internal/api"
	"github.com/errorlenshq/errorlens/internal/mail"
)

// captureMailer records messages instead of sending them; fail makes every send fail.
type captureMailer struct {
	mu   sync.Mutex
	sent []mail.Message
	fail bool
}

func (m *captureMailer) Send(_ context.Context, msg mail.Message) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail {
		return errors.New("provider down")
	}
	m.sent = append(m.sent, msg)
	return nil
}

func (m *captureMailer) last(t *testing.T, to string) mail.Message {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := len(m.sent) - 1; i >= 0; i-- {
		if m.sent[i].To[0] == to {
			return m.sent[i]
		}
	}
	t.Fatalf("no email to %s (sent: %d)", to, len(m.sent))
	return mail.Message{}
}

var inviteLink = regexp.MustCompile(`https?://\S+/invite/(\S+)`)

func memberEmails(t *testing.T, c *client, org string) []string {
	t.Helper()
	_, body, _ := c.do("GET", "/api/0/organizations/"+org+"/members", nil)
	var out []string
	for _, m := range body["members"].([]any) {
		out = append(out, m.(map[string]any)["email"].(string))
	}
	return out
}

// Inviting an address that already has an account must not add it directly or reveal that it exists, and
// only that account, signed in, can accept.
func TestInvitingAnExistingAccountNeedsAcceptance(t *testing.T) {
	_, newClient := newEnv(t)
	owner := setupOwner(t, newClient)

	// A second user with their own organization.
	_, inv, _ := owner.do("POST", "/api/0/organizations/acme/members", map[string]string{"email": "dev@example.com", "role": "member"})
	tok := inv["link"].(string)[strings.LastIndex(inv["link"].(string), "/")+1:]
	dev := newClient()
	if code, body, _ := dev.do("POST", "/api/0/invitations/"+tok+"/accept", map[string]string{"name": "Dev", "password": pw}); code != 200 {
		t.Fatalf("dev accept = %d %v", code, body)
	}
	if code, body, _ := owner.do("POST", "/api/0/organizations", map[string]string{"name": "Beta"}); code != 201 {
		t.Fatalf("create org = %d %v", code, body)
	}

	// Owner invites dev@example.com (an existing account) to Beta: same answer as for a new address.
	code, resp, _ := owner.do("POST", "/api/0/organizations/beta/members", map[string]string{"email": "Dev@Example.com", "role": "admin"})
	if code != 201 || resp["added"] != nil || resp["invited"] != true {
		t.Fatalf("invite existing account = %d %v", code, resp)
	}
	if got := memberEmails(t, owner, "beta"); len(got) != 1 {
		t.Fatalf("existing account was added without accepting: %v", got)
	}
	if code, _, _ := dev.do("GET", "/api/0/organizations/beta/issues", nil); code != 404 {
		t.Fatalf("invitee sees the organization before accepting: %d", code)
	}
	link := resp["link"].(string)
	tok = link[strings.LastIndex(link, "/")+1:]

	// Someone else (signed out, or signed in as another user) can't use it.
	stranger := newClient()
	if code, _, _ := stranger.do("POST", "/api/0/invitations/"+tok+"/accept", map[string]string{"name": "X", "password": pw}); code != 401 {
		t.Fatalf("signed-out accept of an existing account's invite = %d", code)
	}
	if code, _, _ := owner.do("POST", "/api/0/invitations/"+tok+"/accept", map[string]string{}); code != 401 {
		t.Fatalf("another user accepted the invite: %d", code)
	}
	// The invited account, signed in, accepts with the invited role.
	if code, body, _ := dev.do("POST", "/api/0/invitations/"+tok+"/accept", map[string]string{}); code != 200 {
		t.Fatalf("accept = %d %v", code, body)
	}
	if code, _, _ := dev.do("GET", "/api/0/organizations/beta/alerts/rules", nil); code != 200 {
		t.Fatalf("admin role not granted: %d", code)
	}
	// Inviting a current member is a conflict, not a new invitation.
	if code, _, _ := owner.do("POST", "/api/0/organizations/beta/members", map[string]string{"email": "dev@example.com", "role": "member"}); code != 409 {
		t.Fatalf("re-inviting a member = %d", code)
	}
}

// On the hosted service the invitation link goes only to the invited address, never to the inviter.
func TestHostedInvitationLinkOnlyByEmail(t *testing.T) {
	mailer := &captureMailer{}
	_, newClient := newEnvOpts(t, map[string]string{"ERRORLENS_SIGNUP_ENABLED": "true"}, func(s *api.Server) { s.WithMailer(mailer) })
	owner := setupOwner(t, newClient)

	code, resp, _ := owner.do("POST", "/api/0/organizations/acme/members", map[string]string{"email": "dev@example.com", "role": "member"})
	if code != 201 || resp["emailed"] != true || resp["link"] != nil {
		t.Fatalf("hosted invite = %d %v (the link must not be returned)", code, resp)
	}
	msg := mailer.last(t, "dev@example.com")
	if !strings.Contains(msg.Subject, "Acme") || !strings.Contains(msg.Text, "as member") {
		t.Fatalf("invitation email = %+v", msg)
	}
	m := inviteLink.FindStringSubmatch(msg.Text)
	if m == nil {
		t.Fatalf("no link in the invitation email: %q", msg.Text)
	}
	dev := newClient()
	if code, body, _ := dev.do("POST", "/api/0/invitations/"+m[1]+"/accept", map[string]string{"name": "Dev", "password": pw}); code != 200 {
		t.Fatalf("accept from emailed link = %d %v", code, body)
	}

	// If the email can't be sent, the invite fails rather than handing out the link.
	mailer.fail = true
	code, resp, _ = owner.do("POST", "/api/0/organizations/acme/members", map[string]string{"email": "ops@example.com", "role": "member"})
	if code != 502 || resp["link"] != nil {
		t.Fatalf("hosted invite with failing email = %d %v", code, resp)
	}
}

// The hosted service refuses invitations outright when email isn't configured.
func TestHostedInvitationsNeedEmail(t *testing.T) {
	_, newClient := newEnvWith(t, map[string]string{"ERRORLENS_SIGNUP_ENABLED": "true"})
	owner := setupOwner(t, newClient)
	code, resp, _ := owner.do("POST", "/api/0/organizations/acme/members", map[string]string{"email": "dev@example.com", "role": "member"})
	if code != 503 || resp["link"] != nil {
		t.Fatalf("hosted invite without email = %d %v", code, resp)
	}
}

// A self-hosted server with email set up also keeps the link out of the response.
func TestSelfHostedInvitationEmailed(t *testing.T) {
	mailer := &captureMailer{}
	_, newClient := newEnvOpts(t, nil, func(s *api.Server) { s.WithMailer(mailer) })
	owner := setupOwner(t, newClient)
	code, resp, _ := owner.do("POST", "/api/0/organizations/acme/members", map[string]string{"email": "dev@example.com", "role": "viewer"})
	if code != 201 || resp["emailed"] != true || resp["link"] != nil {
		t.Fatalf("invite = %d %v", code, resp)
	}
	mailer.last(t, "dev@example.com")
	// With email failing, the admin gets the link to pass on.
	mailer.fail = true
	code, resp, _ = owner.do("POST", "/api/0/organizations/acme/members", map[string]string{"email": "ops@example.com", "role": "viewer"})
	if code != 201 || resp["emailed"] != false || resp["link"] == nil {
		t.Fatalf("invite with failing email = %d %v", code, resp)
	}
}
