---
title: Email
description: Send ErrorLens email (invitations, sign-up confirmation, password resets, alerts) through SMTP, SendGrid, Resend, Amazon SES, Postmark, Mailgun or Brevo, and test the setup.
section: Self-hosting
order: 3
seo_title: Email Setup for Self-Hosted ErrorLens (SMTP, SendGrid, Resend, SES)
---

A self-hosted ErrorLens server sends its own email with your provider and your sender address. It
needs email for:

- **Invitations.** Without email, the dashboard shows the invitation link and you pass it on yourself.
- **Password resets.** Without email, an administrator has to reset passwords.
- **Sign-up confirmation**, when sign-up is enabled.
- **Email alerts.** Slack, Discord and webhook alerts work without email.

Pick one provider and set `ERRORLENS_EMAIL_PROVIDER`. The sender in `ERRORLENS_EMAIL_FROM` must be an address or domain you have verified with that provider.

## Test it

After setting the variables, send yourself a test email:

```bash
docker compose -f deploy/docker-compose.yml exec errorlens errorlens email-test --to you@example.com
```

Signed in as an instance administrator, you can also use **Admin → Email → Send test email**. A failed send shows the provider's reason, such as an unverified sender or a wrong key.

## SMTP

Any SMTP server works, including Google Workspace, Microsoft 365, Zoho, Amazon SES SMTP, SendGrid SMTP, Mailgun SMTP and your own.

```bash
ERRORLENS_EMAIL_PROVIDER=smtp
ERRORLENS_SMTP_HOST=smtp.example.com
ERRORLENS_SMTP_PORT=587            # 465 = TLS from the start; other ports upgrade with STARTTLS
ERRORLENS_SMTP_USERNAME=…
ERRORLENS_SMTP_PASSWORD=…
ERRORLENS_EMAIL_FROM=ErrorLens <alerts@example.com>
```

ErrorLens only sends the password over an encrypted connection: STARTTLS, or TLS on port 465. Many cloud
hosts block outgoing SMTP ports. If sending times out, use one of the HTTP APIs below; they go out over HTTPS.

## SendGrid

```bash
ERRORLENS_EMAIL_PROVIDER=sendgrid
ERRORLENS_EMAIL_API_KEY=SG.…        # API key with "Mail Send" permission
ERRORLENS_EMAIL_FROM=ErrorLens <alerts@example.com>
```

## Resend

```bash
ERRORLENS_EMAIL_PROVIDER=resend
ERRORLENS_EMAIL_API_KEY=re_…        # "Sending access" key
ERRORLENS_EMAIL_FROM=ErrorLens <alerts@example.com>
```

## Amazon SES

```bash
ERRORLENS_EMAIL_PROVIDER=ses
ERRORLENS_SES_REGION=eu-west-1
ERRORLENS_SES_ACCESS_KEY_ID=AKIA…
ERRORLENS_SES_SECRET_ACCESS_KEY=…
ERRORLENS_EMAIL_FROM=ErrorLens <alerts@example.com>
```

The standard `AWS_REGION`, `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY` and `AWS_SESSION_TOKEN` variables also work. The key needs `ses:SendEmail`. A new SES account starts in the sandbox, where it can only send to verified addresses until you request production access.

## Postmark

```bash
ERRORLENS_EMAIL_PROVIDER=postmark
ERRORLENS_EMAIL_API_KEY=…           # Server API token
ERRORLENS_EMAIL_FROM=ErrorLens <alerts@example.com>
```

## Mailgun

```bash
ERRORLENS_EMAIL_PROVIDER=mailgun
ERRORLENS_EMAIL_API_KEY=…           # Sending API key
ERRORLENS_MAILGUN_DOMAIN=mg.example.com
ERRORLENS_MAILGUN_REGION=us         # or eu
ERRORLENS_EMAIL_FROM=ErrorLens <alerts@mg.example.com>
```

## Brevo

```bash
ERRORLENS_EMAIL_PROVIDER=brevo
ERRORLENS_EMAIL_API_KEY=xkeysib-…
ERRORLENS_EMAIL_FROM=ErrorLens <alerts@example.com>
```

## Behaviour

- Every send gives up after 20 seconds, so a slow provider never holds up the dashboard.
- Errors show the provider's reason. API keys and passwords never appear in logs or in the dashboard.
- Invitation links are only sent to the invited address. The inviter never sees the link while email works,
  so an invitation can't be used to take over someone else's address.
- Older setups that only set `ERRORLENS_SMTP_HOST` keep working: the provider defaults to SMTP, and
  `ERRORLENS_SMTP_FROM` still sets the sender.
