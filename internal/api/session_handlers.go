package api

import (
	"context"
	"encoding/hex"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/errorlenshq/errorlens/internal/audit"
	"github.com/errorlenshq/errorlens/internal/auth"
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
