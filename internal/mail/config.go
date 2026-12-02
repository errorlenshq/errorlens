package mail

import (
	"github.com/errorlenshq/errorlens/internal/config"
)

// New returns the mailer configured in cfg, or nil when email is not configured.
func New(cfg *config.Config) (Mailer, error) {
	e := cfg.Email
	if e.Provider == "" {
		return nil, nil
	}
	from, err := ParseSender(e.From)
	if err != nil {
		return nil, err
	}
	switch e.Provider {
	case "smtp":
		return &SMTP{Host: cfg.SMTP.Host, Port: cfg.SMTP.Port, Username: cfg.SMTP.Username, Password: cfg.SMTP.Password, From: from}, nil
	case "sendgrid":
		return newSendGrid(e.APIKey, from), nil
	case "resend":
		return newResend(e.APIKey, from), nil
	case "postmark":
		return newPostmark(e.APIKey, from), nil
	case "brevo":
		return newBrevo(e.APIKey, from), nil
	case "mailgun":
		return newMailgun(e.APIKey, e.MailgunDomain, e.MailgunRegion, from), nil
	case "ses":
		return newSES(sesCreds{region: e.SESRegion, keyID: e.SESAccessKeyID, secret: e.SESSecretAccessKey, token: e.SESSessionToken}, from), nil
	}
	return nil, nil
}
