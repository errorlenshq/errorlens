package api

import (
	"net/http"

	"github.com/errorlenshq/errorlens/internal/mail"
)

// adminEmail shows how this server sends email (never the credentials).
func (s *Server) adminEmail(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":  s.mailer != nil,
		"provider": s.cfg.Email.Provider,
		"from":     s.cfg.Email.From,
	})
}

// adminEmailTest sends a test email so an administrator can check the email settings.
func (s *Server) adminEmailTest(w http.ResponseWriter, r *http.Request) {
	var req struct {
		To string `json:"to"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	to, ok := normalizeEmail(req.To)
	if !ok {
		writeError(w, http.StatusBadRequest, "a valid email is required")
		return
	}
	if s.mailer == nil {
		writeError(w, http.StatusBadRequest, "email is not configured on this server: set ERRORLENS_EMAIL_PROVIDER")
		return
	}
	if !s.loginByIP.Allow("email-test:" + clientIP(r)) {
		writeError(w, http.StatusTooManyRequests, "too many test emails, try again in a minute")
		return
	}
	if err := s.mailer.Send(r.Context(), mail.TestMessage(to, s.cfg.PublicURL.String())); err != nil {
		s.log.Warn("test email failed", "err", err)
		writeError(w, http.StatusBadGateway, "sending failed: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"sent": true, "to": to})
}
