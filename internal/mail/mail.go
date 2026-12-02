// Package mail sends ErrorLens's own emails (invitations, sign-up confirmation, password resets, alert
// notifications) through SMTP or an email provider's HTTP API.
package mail

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"net/mail"
	"strings"
	"time"
)

// Message is a plain-text email.
type Message struct {
	To      []string
	Subject string
	Text    string
}

// Mailer delivers messages. A nil Mailer means email is not configured.
type Mailer interface {
	Send(ctx context.Context, m Message) error
}

// ErrNotConfigured is returned where email is needed but no provider is configured.
var ErrNotConfigured = errors.New("email is not configured on this server")

// sendTimeout bounds one delivery attempt, so a slow or silent mail server never holds a request.
const sendTimeout = 20 * time.Second

// check rejects messages that could inject headers or address no one.
func check(m Message) error {
	if len(m.To) == 0 {
		return errors.New("no recipients")
	}
	for _, addr := range m.To {
		if strings.ContainsAny(addr, "\r\n,;<>") {
			return fmt.Errorf("invalid recipient %q", addr)
		}
		if _, err := mail.ParseAddress(addr); err != nil {
			return fmt.Errorf("invalid recipient %q", addr)
		}
	}
	return nil
}

func oneLine(s string) string { return strings.NewReplacer("\r", " ", "\n", " ").Replace(s) }

// Sender is a parsed From address: "ErrorLens <alerts@example.com>" or "alerts@example.com".
type Sender struct {
	Name    string
	Address string
}

// ParseSender parses a From setting.
func ParseSender(from string) (Sender, error) {
	a, err := mail.ParseAddress(strings.TrimSpace(from))
	if err != nil {
		return Sender{}, fmt.Errorf("invalid sender address %q: use \"Name <address@example.com>\" or \"address@example.com\"", from)
	}
	return Sender{Name: a.Name, Address: a.Address}, nil
}

// String formats the sender for a From header, quoting/encoding the name as needed.
func (s Sender) String() string { return (&mail.Address{Name: s.Name, Address: s.Address}).String() }

// TestMessage is what "send a test email" sends.
func TestMessage(to, server string) Message {
	return Message{To: []string{to}, Subject: "ErrorLens test email",
		Text: "This is a test email from the ErrorLens server at " + server + ".\n\n" +
			"If you can read it, email is set up: invitations, sign-up confirmations, password resets and email alerts will arrive.\n"}
}

// rfc5322 renders m as a complete message for SMTP.
func rfc5322(from Sender, m Message) []byte {
	host := from.Address[strings.LastIndex(from.Address, "@")+1:]
	id := make([]byte, 12)
	_, _ = rand.Read(id)
	var b strings.Builder
	b.WriteString("From: " + from.String() + "\r\n")
	b.WriteString("To: " + strings.Join(m.To, ", ") + "\r\n")
	b.WriteString("Subject: " + mime.QEncoding.Encode("utf-8", oneLine(m.Subject)) + "\r\n")
	b.WriteString("Date: " + time.Now().Format(time.RFC1123Z) + "\r\n")
	b.WriteString("Message-ID: <" + hex.EncodeToString(id) + "@" + host + ">\r\n")
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: text/plain; charset=utf-8\r\n")
	b.WriteString("Content-Transfer-Encoding: 8bit\r\n\r\n")
	// net/smtp's DATA writer escapes lines starting with "." (which would otherwise end the message)
	b.WriteString(strings.ReplaceAll(strings.ReplaceAll(m.Text, "\r\n", "\n"), "\n", "\r\n"))
	return []byte(b.String())
}
