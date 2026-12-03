// Package config loads ErrorLens's runtime configuration from environment variables.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config holds all runtime settings.
type Config struct {
	DatabaseURL string
	ListenAddr  string
	PublicURL   *url.URL
	LogLevel    slog.Level
	SessionTTL  time.Duration

	// TrustedProxies are networks whose X-Forwarded-For header is believed.
	TrustedProxies []*net.IPNet
	// AllowPrivateWebhooks lets alert webhooks target private/loopback
	// addresses (useful for self-hosted chat; unsafe for multi-tenant hosting).
	AllowPrivateWebhooks bool
	// SignupEnabled allows anyone to create an account and organization
	// (hosted mode). Self-hosted instances usually keep it off.
	SignupEnabled bool
	// FreeEventQuota is the monthly event quota for new organizations created
	// through sign-up (hosted mode).
	FreeEventQuota int64
	// Workers is how many background jobs (event processing, alerts, …) run at once. Processing waits on
	// Postgres more than on CPU, so this is well above the core count.
	Workers int
	// Getenv is how settings were looked up (environment, then errorlens.yaml); other packages read their
	// own settings through it.
	Getenv func(string) string `json:"-"`
	// MetricsAddr serves Prometheus /metrics on its own listener (e.g. "127.0.0.1:9090"); "" = off.
	MetricsAddr string

	SMTP SMTP
	// Email chooses how ErrorLens sends email (SMTP or a provider's HTTP API). Provider "" disables email.
	Email Email

	// EncryptionKey (base64, 32 bytes) enables encryption of stored event
	// payloads. Losing it makes encrypted events unreadable.
	EncryptionKey string
	// EncryptionKeyPrevious is the master key being rotated away from (see errorlens rotate-encryption-key).
	EncryptionKeyPrevious string

	// TenantDomain (hosted mode), e.g. "errorlens.io": each organization's
	// dashboard lives at <org-slug>.<TenantDomain>, while sign-in, sign-up and
	// ingestion stay on PublicURL. Empty keeps /<org>/ paths on PublicURL.
	TenantDomain string
}

// SMTP configures outgoing email (alerts, invitations). Host "" disables email.
type SMTP struct {
	Host     string
	Port     int
	Username string
	Password string
	From     string
}

// EmailProviders are the supported values of ERRORLENS_EMAIL_PROVIDER.
var EmailProviders = []string{"smtp", "sendgrid", "resend", "ses", "postmark", "mailgun", "brevo"}

// Email configures outgoing email. SMTP settings live in Config.SMTP.
type Email struct {
	Provider string // one of EmailProviders; "" = email off
	From     string // "Name <address@example.com>"
	APIKey   string // sendgrid, resend, postmark (server token), mailgun, brevo

	MailgunDomain string
	MailgunRegion string // "us" or "eu"

	SESRegion          string
	SESAccessKeyID     string
	SESSecretAccessKey string
	SESSessionToken    string
}

// OrgURL is the absolute dashboard URL of path (no leading slash) inside an
// organization: https://<org>.<TenantDomain>/path in tenant mode, otherwise
// <PublicURL>/<org>/path.
func (c *Config) OrgURL(org, path string) string {
	path = strings.TrimLeft(path, "/")
	if c.TenantDomain != "" {
		host := org + "." + c.TenantDomain
		if port := c.PublicURL.Port(); port != "" {
			host += ":" + port
		}
		return c.PublicURL.Scheme + "://" + host + "/" + path
	}
	return c.PublicURL.String() + "/" + org + "/" + path
}

// IsTenantOrigin reports whether origin (scheme://host) is an organization
// subdomain of TenantDomain, e.g. https://acme.errorlens.io.
func (c *Config) IsTenantOrigin(origin string) bool {
	if c.TenantDomain == "" {
		return false
	}
	prefix := c.PublicURL.Scheme + "://"
	if !strings.HasPrefix(origin, prefix) {
		return false
	}
	host := strings.TrimPrefix(origin, prefix)
	if port := c.PublicURL.Port(); port != "" {
		var ok bool
		if host, ok = strings.CutSuffix(host, ":"+port); !ok {
			return false
		}
	}
	label, ok := strings.CutSuffix(host, "."+c.TenantDomain)
	return ok && validLabel(label)
}

func validLabel(s string) bool {
	if s == "" || len(s) > 63 || s[0] == '-' || s[len(s)-1] == '-' {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
			return false
		}
	}
	return true
}

// SecureCookies reports whether cookies must carry the Secure flag.
func (c *Config) SecureCookies() bool { return c.PublicURL.Scheme == "https" }

// Load reads configuration using getenv (os.Getenv in production).
func Load(getenv func(string) string) (*Config, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	get := func(key, def string) string {
		if v := strings.TrimSpace(getenv(key)); v != "" {
			return v
		}
		return def
	}

	cfg := &Config{
		Getenv:      getenv,
		DatabaseURL: get("ERRORLENS_DATABASE_URL", ""),
		ListenAddr:  get("ERRORLENS_LISTEN_ADDR", ":8080"),
	}
	if cfg.DatabaseURL == "" {
		return nil, errors.New("ERRORLENS_DATABASE_URL is required")
	}

	pub, err := url.Parse(get("ERRORLENS_PUBLIC_URL", "http://localhost:8080"))
	if err != nil || (pub.Scheme != "http" && pub.Scheme != "https") || pub.Host == "" {
		return nil, fmt.Errorf("ERRORLENS_PUBLIC_URL must be an absolute http(s) URL")
	}
	pub.Path = strings.TrimRight(pub.Path, "/")
	cfg.PublicURL = pub

	if err := cfg.LogLevel.UnmarshalText([]byte(get("ERRORLENS_LOG_LEVEL", "info"))); err != nil {
		return nil, fmt.Errorf("ERRORLENS_LOG_LEVEL: %w", err)
	}

	ttl, err := time.ParseDuration(get("ERRORLENS_SESSION_TTL", "336h"))
	if err != nil || ttl < time.Minute {
		return nil, fmt.Errorf("ERRORLENS_SESSION_TTL must be a duration of at least 1m")
	}
	cfg.SessionTTL = ttl

	for _, s := range strings.Split(get("ERRORLENS_TRUSTED_PROXIES", ""), ",") {
		if s = strings.TrimSpace(s); s == "" {
			continue
		}
		if !strings.Contains(s, "/") {
			if strings.Contains(s, ":") {
				s += "/128"
			} else {
				s += "/32"
			}
		}
		_, n, err := net.ParseCIDR(s)
		if err != nil {
			return nil, fmt.Errorf("ERRORLENS_TRUSTED_PROXIES: invalid network %q", s)
		}
		cfg.TrustedProxies = append(cfg.TrustedProxies, n)
	}

	cfg.AllowPrivateWebhooks = isTrue(get("ERRORLENS_ALLOW_PRIVATE_WEBHOOKS", "false"))
	if d := strings.ToLower(strings.Trim(get("ERRORLENS_TENANT_DOMAIN", ""), ".")); d != "" {
		for _, l := range strings.Split(d, ".") {
			if !validLabel(l) {
				return nil, fmt.Errorf("ERRORLENS_TENANT_DOMAIN must be a domain name like errorlens.io")
			}
		}
		if h := pub.Hostname(); h != d && !strings.HasSuffix(h, "."+d) {
			return nil, fmt.Errorf("ERRORLENS_PUBLIC_URL must be on ERRORLENS_TENANT_DOMAIN")
		}
		cfg.TenantDomain = d
	}
	cfg.SignupEnabled = isTrue(get("ERRORLENS_SIGNUP_ENABLED", "false"))
	cfg.EncryptionKey = get("ERRORLENS_ENCRYPTION_KEY", "")
	cfg.EncryptionKeyPrevious = get("ERRORLENS_ENCRYPTION_KEY_PREVIOUS", "")
	if cfg.EncryptionKeyPrevious != "" && cfg.EncryptionKey == "" {
		return nil, errors.New("ERRORLENS_ENCRYPTION_KEY_PREVIOUS needs ERRORLENS_ENCRYPTION_KEY (the new key)")
	}
	q, err := strconv.ParseInt(get("ERRORLENS_FREE_EVENT_QUOTA", "5000"), 10, 64)
	if err != nil || q < 0 {
		return nil, fmt.Errorf("ERRORLENS_FREE_EVENT_QUOTA must be a non-negative number")
	}
	cfg.FreeEventQuota = q
	cfg.Workers, err = strconv.Atoi(get("ERRORLENS_WORKERS", "16"))
	if err != nil || cfg.Workers < 1 || cfg.Workers > 256 {
		return nil, fmt.Errorf("ERRORLENS_WORKERS must be a number from 1 to 256")
	}

	cfg.SMTP = SMTP{
		Host:     get("ERRORLENS_SMTP_HOST", ""),
		Username: get("ERRORLENS_SMTP_USERNAME", ""),
		Password: get("ERRORLENS_SMTP_PASSWORD", ""),
		From:     get("ERRORLENS_SMTP_FROM", "ErrorLens <errorlens@localhost>"),
	}
	port, err := strconv.Atoi(get("ERRORLENS_SMTP_PORT", "587"))
	if err != nil || port <= 0 || port > 65535 {
		return nil, fmt.Errorf("ERRORLENS_SMTP_PORT must be a port number")
	}
	cfg.SMTP.Port = port

	if cfg.MetricsAddr = get("ERRORLENS_METRICS_ADDR", ""); cfg.MetricsAddr != "" {
		if _, _, err := net.SplitHostPort(cfg.MetricsAddr); err != nil {
			return nil, fmt.Errorf("ERRORLENS_METRICS_ADDR must be host:port, e.g. 127.0.0.1:9090")
		}
	}
	if err := loadEmail(cfg, get); err != nil {
		return nil, err
	}
	return cfg, nil
}

// loadEmail reads ERRORLENS_EMAIL_*. With only ERRORLENS_SMTP_HOST set (older setups) the provider is SMTP.
func loadEmail(cfg *Config, get func(key, def string) string) error {
	e := &cfg.Email
	e.Provider = strings.ToLower(get("ERRORLENS_EMAIL_PROVIDER", ""))
	if e.Provider == "" && cfg.SMTP.Host != "" {
		e.Provider = "smtp"
	}
	if e.Provider == "" || e.Provider == "none" || e.Provider == "off" {
		e.Provider = ""
		return nil
	}
	known := false
	for _, p := range EmailProviders {
		known = known || p == e.Provider
	}
	if !known {
		return fmt.Errorf("ERRORLENS_EMAIL_PROVIDER must be one of %s", strings.Join(EmailProviders, ", "))
	}
	e.From = get("ERRORLENS_EMAIL_FROM", get("ERRORLENS_SMTP_FROM", ""))
	e.APIKey = get("ERRORLENS_EMAIL_API_KEY", "")
	switch e.Provider {
	case "smtp":
		if cfg.SMTP.Host == "" {
			return errors.New("ERRORLENS_SMTP_HOST is required when ERRORLENS_EMAIL_PROVIDER is smtp")
		}
		if e.From == "" {
			e.From = "ErrorLens <errorlens@localhost>"
		}
		cfg.SMTP.From = e.From
	case "sendgrid", "resend", "postmark", "brevo", "mailgun":
		if e.APIKey == "" {
			return fmt.Errorf("ERRORLENS_EMAIL_API_KEY is required for %s", e.Provider)
		}
	case "ses":
		e.SESRegion = get("ERRORLENS_SES_REGION", get("AWS_REGION", ""))
		e.SESAccessKeyID = get("ERRORLENS_SES_ACCESS_KEY_ID", get("AWS_ACCESS_KEY_ID", ""))
		e.SESSecretAccessKey = get("ERRORLENS_SES_SECRET_ACCESS_KEY", get("AWS_SECRET_ACCESS_KEY", ""))
		e.SESSessionToken = get("ERRORLENS_SES_SESSION_TOKEN", get("AWS_SESSION_TOKEN", ""))
		if e.SESRegion == "" || e.SESAccessKeyID == "" || e.SESSecretAccessKey == "" {
			return errors.New("Amazon SES needs ERRORLENS_SES_REGION, ERRORLENS_SES_ACCESS_KEY_ID and ERRORLENS_SES_SECRET_ACCESS_KEY (or the AWS_* equivalents)")
		}
	}
	if e.Provider == "mailgun" {
		e.MailgunDomain = get("ERRORLENS_MAILGUN_DOMAIN", "")
		e.MailgunRegion = strings.ToLower(get("ERRORLENS_MAILGUN_REGION", "us"))
		if e.MailgunDomain == "" {
			return errors.New("ERRORLENS_MAILGUN_DOMAIN is required for mailgun (the sending domain, e.g. mg.example.com)")
		}
		if e.MailgunRegion != "us" && e.MailgunRegion != "eu" {
			return errors.New("ERRORLENS_MAILGUN_REGION must be us or eu")
		}
	}
	if e.From == "" {
		return fmt.Errorf("ERRORLENS_EMAIL_FROM is required for %s: a sender address verified with the provider, e.g. \"ErrorLens <alerts@example.com>\"", e.Provider)
	}
	return nil
}

func isTrue(s string) bool {
	switch strings.ToLower(s) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}
