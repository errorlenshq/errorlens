package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/errorlenshq/errorlens/internal/audit"
	"github.com/errorlenshq/errorlens/internal/auth"
	"github.com/errorlenshq/errorlens/internal/mail"
)

// currentSession returns the hash of the request's session token (nil for API tokens or no session).
func (s *Server) currentSession(r *http.Request) []byte {
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return nil
	}
	return auth.HashToken(c.Value)
}

// revokeOtherSessions signs the user out everywhere except keep (the session making the change).
func revokeOtherSessions(ctx context.Context, tx pgx.Tx, userID any, keep []byte) error {
	_, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1 AND ($2::bytea IS NULL OR token_hash <> $2)`, userID, keep)
	return err
}

// sessionID is a short, non-secret handle for a session: the start of its token's hash.
func sessionID(hash []byte) string { return hex.EncodeToString(hash)[:16] }

type sessionInfo struct {
	ID         string    `json:"id"`
	CreatedAt  time.Time `json:"createdAt"`
	LastSeenAt time.Time `json:"lastSeenAt"`
	IP         string    `json:"ip"`
	UserAgent  string    `json:"userAgent"`
	Current    bool      `json:"current"`
}

// listSessions shows where the user is signed in.
func (s *Server) listSessions(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r.Context())
	current := s.currentSession(r)
	out := []sessionInfo{}
	err := s.db.System(r.Context(), func(tx pgx.Tx) error {
		rows, err := tx.Query(r.Context(), `SELECT token_hash, created_at, last_seen_at, ip, user_agent FROM sessions
			WHERE user_id = $1 AND expires_at > now() ORDER BY last_seen_at DESC`, u.ID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var h []byte
			var si sessionInfo
			if err := rows.Scan(&h, &si.CreatedAt, &si.LastSeenAt, &si.IP, &si.UserAgent); err != nil {
				return err
			}
			si.ID = sessionID(h)
			si.Current = current != nil && string(h) == string(current)
			out = append(out, si)
		}
		return rows.Err()
	})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// revokeSession signs one of the user's sessions out.
func (s *Server) revokeSession(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r.Context())
	id := strings.ToLower(chi.URLParam(r, "sessionID"))
	if len(id) != 16 || strings.Trim(id, "0123456789abcdef") != "" {
		writeError(w, http.StatusNotFound, "session not found")
		return
	}
	err := s.db.System(r.Context(), func(tx pgx.Tx) error {
		tag, err := tx.Exec(r.Context(), `DELETE FROM sessions WHERE user_id = $1 AND left(encode(token_hash, 'hex'), 16) = $2`, u.ID, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return pgx.ErrNoRows
		}
		return audit.Record(r.Context(), tx, audit.Entry{ActorID: u.ID, Action: "session.revoke", Target: id, IP: clientIP(r)})
	})
	s.finish(w, r, err, nil)
}

// revokeOtherSessionsHandler signs the user out everywhere but here.
func (s *Server) revokeOtherSessionsHandler(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r.Context())
	err := s.db.System(r.Context(), func(tx pgx.Tx) error {
		if err := revokeOtherSessions(r.Context(), tx, u.ID, s.currentSession(r)); err != nil {
			return err
		}
		return audit.Record(r.Context(), tx, audit.Entry{ActorID: u.ID, Action: "session.revoke_others", IP: clientIP(r)})
	})
	s.finish(w, r, err, nil)
}

// orgSecurity shows the organization's security and protection settings.
func (s *Server) orgSecurity(w http.ResponseWriter, r *http.Request) {
	o := orgFrom(r.Context())
	var spike, scim bool
	var quota *int64
	err := s.db.InScope(r.Context(), scope(r), func(tx pgx.Tx) error {
		return tx.QueryRow(r.Context(), `SELECT spike_protection, monthly_event_quota, scim_token_hash IS NOT NULL FROM organizations WHERE id = $1`,
			o.ID).Scan(&spike, &quota, &scim)
	})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"require2fa": o.Require2FA, "spikeProtection": spike, "hasQuota": quota != nil,
		"teamProjectAccess": o.TeamAccess, "scim": scim})
}

// updateOrgSecurity lets an owner require two-factor authentication for every member. The owner must use
// it themselves first, so they can't lock themselves out.
func (s *Server) updateOrgSecurity(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Require2FA      *bool `json:"require2fa"`      // omitted: unchanged
		SpikeProtection *bool `json:"spikeProtection"` // omitted: unchanged
		TeamAccess      *bool `json:"teamProjectAccess"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	ctx := r.Context()
	u, o := userFrom(ctx), orgFrom(ctx)
	if req.Require2FA != nil && *req.Require2FA && !u.MFAEnabled {
		writeError(w, http.StatusBadRequest, "turn on two-factor authentication for your own account first")
		return
	}
	var out struct {
		Require2FA      bool `json:"require2fa"`
		SpikeProtection bool `json:"spikeProtection"`
		TeamAccess      bool `json:"teamProjectAccess"`
	}
	err := s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `UPDATE organizations SET require_2fa = COALESCE($2, require_2fa),
			spike_protection = COALESCE($3, spike_protection), team_project_access = COALESCE($4, team_project_access)
			WHERE id = $1 RETURNING require_2fa, spike_protection, team_project_access`,
			o.ID, req.Require2FA, req.SpikeProtection, req.TeamAccess).Scan(&out.Require2FA, &out.SpikeProtection, &out.TeamAccess); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{OrgID: o.ID, ActorID: u.ID, Action: "org.security", IP: clientIP(r),
			Data: map[string]any{"require2fa": out.Require2FA, "spikeProtection": out.SpikeProtection, "teamProjectAccess": out.TeamAccess}})
	})
	s.finish(w, r, err, out)
}

// deviceFingerprint identifies a browser on a network: the user agent plus the address's network
// (/24 for IPv4, /48 for IPv6), so a changing address within the same network isn't "new".
func deviceFingerprint(ua, ip string) string {
	network := ip
	if parsed := net.ParseIP(ip); parsed != nil {
		if v4 := parsed.To4(); v4 != nil {
			network = v4.Mask(net.CIDRMask(24, 32)).String()
		} else {
			network = parsed.Mask(net.CIDRMask(48, 128)).String()
		}
	}
	h := sha256.Sum256([]byte(ua + "|" + network))
	return hex.EncodeToString(h[:16])
}

// noteDevice records the device a user just signed in from and, when it's new for an account that has
// signed in before, emails them: an unexpected sign-in is often the first sign of a stolen password.
func (s *Server) noteDevice(r *http.Request, userID any, ua string) {
	ctx := context.WithoutCancel(r.Context())
	ip := clientIP(r)
	fp := deviceFingerprint(ua, ip)
	var isNew, hadOthers bool
	var email string
	err := s.db.System(ctx, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM known_devices WHERE user_id = $1), (SELECT email FROM users WHERE id = $1)`,
			userID).Scan(&hadOthers, &email); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `INSERT INTO known_devices (user_id, fingerprint) VALUES ($1, $2)
			ON CONFLICT (user_id, fingerprint) DO UPDATE SET last_seen = now()
			RETURNING xmax = 0`, userID, fp).Scan(&isNew)
	})
	if err != nil {
		s.log.Warn("record sign-in device", "err", err)
		return
	}
	if !isNew || !hadOthers || s.mailer == nil {
		return
	}
	go func() {
		text := "Your ErrorLens account was just signed in to from a new device.\n\n" +
			"Device: " + clipString(ua, 200) + "\nAddress: " + ip + "\nTime: " + time.Now().UTC().Format(time.RFC1123) + "\n\n" +
			"If this was you, there's nothing to do. If not, change your password and sign out the other sessions:\n" +
			s.cfg.PublicURL.String() + "/account\n"
		if err := s.mailer.Send(ctx, mail.Message{To: []string{email}, Subject: "New sign-in to your ErrorLens account", Text: text}); err != nil {
			s.log.Warn("new sign-in email failed", "err", err)
		}
	}()
}

func clipString(s string, n int) string {
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}
