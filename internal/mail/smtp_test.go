package mail

import (
	"bufio"
	"context"
	"encoding/base64"
	"net"
	"net/smtp"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeSMTP is a minimal SMTP server that records one conversation.
type fakeSMTP struct {
	ln   net.Listener
	mu   sync.Mutex
	auth string   // decoded AUTH PLAIN payload
	from string   // MAIL FROM
	rcpt []string // RCPT TO
	data string   // message as received (dot-stuffing removed)
}

func startFakeSMTP(t *testing.T) *fakeSMTP {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeSMTP{ln: ln}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go f.serve(c)
		}
	}()
	return f
}

func (f *fakeSMTP) port() int { return f.ln.Addr().(*net.TCPAddr).Port }

func (f *fakeSMTP) serve(c net.Conn) {
	defer c.Close()
	r := bufio.NewReader(c)
	say := func(s string) { c.Write([]byte(s + "\r\n")) }
	say("220 fake ESMTP")
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		cmd := strings.ToUpper(strings.SplitN(line, " ", 2)[0])
		switch cmd {
		case "EHLO", "HELO":
			say("250-fake")
			say("250-AUTH PLAIN")
			say("250 8BITMIME")
		case "AUTH":
			parts := strings.Fields(line)
			b, _ := base64.StdEncoding.DecodeString(parts[len(parts)-1])
			f.mu.Lock()
			f.auth = string(b)
			f.mu.Unlock()
			say("235 ok")
		case "MAIL":
			f.mu.Lock()
			f.from = line
			f.mu.Unlock()
			say("250 ok")
		case "RCPT":
			f.mu.Lock()
			f.rcpt = append(f.rcpt, line)
			f.mu.Unlock()
			say("250 ok")
		case "DATA":
			say("354 go")
			var b strings.Builder
			for {
				l, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if l == ".\r\n" {
					break
				}
				b.WriteString(strings.TrimPrefix(l, ".")) // undo dot-stuffing
			}
			f.mu.Lock()
			f.data = b.String()
			f.mu.Unlock()
			say("250 queued")
		case "QUIT":
			say("221 bye")
			return
		default:
			say("250 ok")
		}
	}
}

func TestSMTPDeliversMessage(t *testing.T) {
	f := startFakeSMTP(t)
	from, _ := ParseSender("ErrorLens Alerts <alerts@example.com>")
	s := &SMTP{Host: "127.0.0.1", Port: f.port(), Username: "apikey", Password: "s3cret", From: from}
	err := s.Send(context.Background(), Message{
		To:      []string{"dev@example.com", "ops@example.com"},
		Subject: "Spike: 120 events — ünïcode",
		Text:    "line one\n.\nline three",
	})
	if err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.auth != "\x00apikey\x00s3cret" {
		t.Errorf("auth = %q", f.auth)
	}
	if !strings.Contains(f.from, "<alerts@example.com>") || len(f.rcpt) != 2 {
		t.Errorf("envelope from=%q rcpt=%v", f.from, f.rcpt)
	}
	for _, want := range []string{
		"From: \"ErrorLens Alerts\" <alerts@example.com>\r\n",
		"To: dev@example.com, ops@example.com\r\n",
		"Subject: =?utf-8?q?",
		"Content-Type: text/plain; charset=utf-8\r\n",
		"Message-ID: <",
		"\r\n\r\nline one\r\n.\r\nline three",
	} {
		if !strings.Contains(f.data, want) {
			t.Errorf("message lacks %q:\n%s", want, f.data)
		}
	}
}

func TestSMTPRejectsHeaderInjection(t *testing.T) {
	from, _ := ParseSender("a@example.com")
	s := &SMTP{Host: "127.0.0.1", Port: 1, From: from}
	for _, to := range []string{"a@example.com\r\nBcc: x@evil.test", "a@example.com, b@evil.test", "not an address", ""} {
		if err := s.Send(context.Background(), Message{To: []string{to}, Subject: "x"}); err == nil {
			t.Errorf("recipient %q accepted", to)
		}
	}
	if err := s.Send(context.Background(), Message{Subject: "x"}); err == nil {
		t.Error("message without recipients accepted")
	}
}

// A server that accepts the connection and never answers must not hold the caller forever.
func TestSMTPGivesUpOnSilentServer(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer c.Close() // hold it open, say nothing
		}
	}()
	from, _ := ParseSender("a@example.com")
	s := &SMTP{Host: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port, From: from}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := s.Send(ctx, Message{To: []string{"b@example.com"}, Subject: "x"}); err == nil {
		t.Fatal("silent server: no error")
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("took %v", d)
	}
}

// Credentials are never sent in the clear: the PLAIN mechanism we use refuses a remote server without TLS.
func TestSMTPWontSendPasswordWithoutTLS(t *testing.T) {
	a := smtp.PlainAuth("", "u", "p", "smtp.example.com")
	if _, _, err := a.Start(&smtp.ServerInfo{Name: "smtp.example.com", TLS: false, Auth: []string{"PLAIN"}}); err == nil {
		t.Fatal("PLAIN auth allowed without TLS to a remote host")
	}
	if _, _, err := a.Start(&smtp.ServerInfo{Name: "smtp.example.com", TLS: true, Auth: []string{"PLAIN"}}); err != nil {
		t.Fatalf("PLAIN auth over TLS refused: %v", err)
	}
}
