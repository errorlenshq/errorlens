package mail

import (
	"github.com/errorlenshq/errorlens/internal/config"
)

// New returns the mailer configured in cfg, or nil when email is not configured.
func New(cfg *config.Config) (Mailer, error) {
	if cfg.SMTP.Host == "" {
		return nil, nil
	}
	from, err := ParseSender(cfg.SMTP.From)
	if err != nil {
		return nil, err
	}
	return &SMTP{Host: cfg.SMTP.Host, Port: cfg.SMTP.Port, Username: cfg.SMTP.Username, Password: cfg.SMTP.Password, From: from}, nil
}
