package api

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/errorlenshq/errorlens/internal/audit"
	"github.com/errorlenshq/errorlens/internal/auth"
	"github.com/errorlenshq/errorlens/internal/db"
	"github.com/errorlenshq/errorlens/internal/queue"
)

// OrgPurgeJob removes a deleted organization's data.
const OrgPurgeJob = "org.purge"

// confirmIdentity checks a destructive request: the account's password, or a sign-in in the last 15 minutes
// (for accounts that sign in with SSO and have no password of their own).
func (s *Server) confirmIdentity(r *http.Request, password string) error {
	u := userFrom(r.Context())
	var hash string
	var recent bool
	err := s.db.Pool.QueryRow(r.Context(), `SELECT u.password_hash,
		EXISTS (SELECT 1 FROM sessions WHERE token_hash = $2 AND created_at > now() - interval '15 minutes')
		FROM users u WHERE u.id = $1`, u.ID, s.currentSession(r)).Scan(&hash, &recent)
	if err != nil {
		return err
	}
	if password != "" {
		if ok, _ := auth.CheckPassword(hash, password); ok {
			return nil
		}
		return &httpError{http.StatusBadRequest, "the password is incorrect"}
	}
	if recent {
		return nil
	}
	return &httpError{http.StatusBadRequest, "enter your password (or, with single sign-on, sign in again first)"}
}

// exportOrg (owner) streams a ZIP of the organization's data: one JSON-lines file per table. Secrets,
// hashes and encrypted values are left out.
func (s *Server) exportOrg(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	o := orgFrom(ctx)
	if r.Context().Value(tokenKey) != nil {
		writeError(w, http.StatusForbidden, "not available with API tokens")
		return
	}
	type table struct {
		name string
		drop []string // columns left out
	}
	var tables []table
	err := s.db.System(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT c.relname, COALESCE(array_agg(a2.attname) FILTER (WHERE a2.attname IS NOT NULL), '{}')
			FROM pg_class c
			JOIN pg_namespace n ON n.oid = c.relnamespace AND n.nspname = current_schema()
			JOIN pg_attribute a ON a.attrelid = c.oid AND a.attname = 'org_id' AND NOT a.attisdropped
			LEFT JOIN pg_attribute a2 ON a2.attrelid = c.oid AND a2.attnum > 0 AND NOT a2.attisdropped
			     AND (a2.atttypid = 'bytea'::regtype OR a2.attname ~ '(hash|secret|token|password|key)')
			WHERE c.relkind IN ('r', 'p') AND NOT c.relispartition AND c.relname NOT IN ('audit_log', 'jobs')
			GROUP BY c.relname ORDER BY c.relname`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var t table
			if err := rows.Scan(&t.name, &t.drop); err != nil {
				return err
			}
			tables = append(tables, t)
		}
		return rows.Err()
	})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="errorlens-%s-%s.zip"`, o.Slug, time.Now().UTC().Format("2006-01-02")))
	zw := zip.NewWriter(w)
	defer zw.Close()
	write := func(name, query string, args ...any) error {
		f, err := zw.Create(name + ".jsonl")
		if err != nil {
			return err
		}
		// Every table is read in the organization's row-level-security scope, so nothing of another
		// organization can end up in the file even if a query here were wrong.
		return s.db.InScope(ctx, db.Scope{OrgID: o.ID, UserID: userFrom(ctx).ID}, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `SET LOCAL statement_timeout = 0`); err != nil {
				return err
			}
			rows, err := tx.Query(ctx, query, args...)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var b []byte
				if err := rows.Scan(&b); err != nil {
					return err
				}
				f.Write(b)
				f.Write([]byte("\n"))
			}
			return rows.Err()
		})
	}
	if err := write("members", `SELECT json_build_object('email', u.email, 'name', u.name, 'role', m.role, 'joined_at', m.created_at)::text
		FROM memberships m JOIN users u ON u.id = m.user_id WHERE m.org_id = $1`, o.ID); err != nil {
		s.log.Error("export", "table", "members", "err", err)
	}
	for _, t := range tables {
		expr := "to_jsonb(t)"
		for _, c := range t.drop {
			expr += " - " + quoteLiteral(c)
		}
		if err := write(t.name, `SELECT (`+expr+`)::text FROM `+pgx.Identifier{t.name}.Sanitize()+` t WHERE t.org_id = $1`, o.ID); err != nil {
			// A table the application role can't read (internal bookkeeping) is skipped.
			s.log.Debug("export skipped a table", "table", t.name, "err", err)
		}
	}
	_ = s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		return audit.Record(ctx, tx, audit.Entry{OrgID: o.ID, ActorID: userFrom(ctx).ID, Action: "org.export", IP: clientIP(r)})
	})
}

func quoteLiteral(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// deleteOrg (owner) closes the organization at once and removes its data in the background.
func (s *Server) deleteOrg(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Confirm  string `json:"confirm"` // the organization's slug
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	ctx := r.Context()
	o, u := orgFrom(ctx), userFrom(ctx)
	if ctx.Value(tokenKey) != nil {
		writeError(w, http.StatusForbidden, "not available with API tokens")
		return
	}
	if req.Confirm != o.Slug {
		writeError(w, http.StatusBadRequest, "type the organization's slug to confirm")
		return
	}
	if err := s.confirmIdentity(r, req.Password); err != nil {
		s.finish(w, r, err, nil)
		return
	}
	err := s.db.System(ctx, func(tx pgx.Tx) error {
		return closeOrg(ctx, tx, o.ID, u.ID, clientIP(r))
	})
	s.finish(w, r, err, nil)
}

// PurgeOrg removes a deleted organization's rows: the large tables without cascading keys first, in
// batches, then the organization itself (everything else cascades).
func PurgeOrg(d *db.DB) queue.Handler {
	return func(ctx context.Context, job queue.Job) error {
		var p struct{ Org uuid.UUID }
		if err := json.Unmarshal(job.Payload, &p); err != nil {
			return nil
		}
		var deleted bool
		if err := d.Pool.QueryRow(ctx, `SELECT deleted_at IS NOT NULL FROM organizations WHERE id = $1`, p.Org).Scan(&deleted); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil // already gone
			}
			return err
		}
		if !deleted {
			return nil // never purge a live organization
		}
		rows, err := d.Pool.Query(ctx, `
			SELECT c.relname FROM pg_class c
			JOIN pg_namespace n ON n.oid = c.relnamespace AND n.nspname = current_schema()
			JOIN pg_attribute a ON a.attrelid = c.oid AND a.attname = 'org_id' AND NOT a.attisdropped
			WHERE c.relkind IN ('r', 'p') AND NOT c.relispartition AND NOT EXISTS (
				SELECT 1 FROM pg_constraint k WHERE k.conrelid = c.oid AND k.contype = 'f'
				AND k.confrelid = 'organizations'::regclass AND k.confdeltype = 'c')`)
		if err != nil {
			return err
		}
		tables, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		for _, t := range tables {
			if t == "audit_log" {
				continue // the record of the deletion stays
			}
			for {
				// Batches keep each transaction short on big tables (events, logs, transactions). ctid is only
				// unique within a partition, hence org_id in the outer condition too.
				tag, err := d.Pool.Exec(ctx, `DELETE FROM `+pgx.Identifier{t}.Sanitize()+` WHERE org_id = $1 AND ctid = ANY (ARRAY(
					SELECT ctid FROM `+pgx.Identifier{t}.Sanitize()+` WHERE org_id = $1 LIMIT 5000))`, p.Org)
				if err != nil {
					return fmt.Errorf("purge %s: %w", t, err)
				}
				if tag.RowsAffected() == 0 {
					break
				}
			}
		}
		_, err = d.Pool.Exec(ctx, `DELETE FROM organizations WHERE id = $1 AND deleted_at IS NOT NULL`, p.Org)
		return err
	}
}

// closeAccount deletes the signed-in user's account. Organizations they alone own must be deleted or
// handed over first, so closing an account never strands other people's data.
func (s *Server) closeAccount(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	ctx := r.Context()
	if ctx.Value(tokenKey) != nil {
		writeError(w, http.StatusForbidden, "not available with API tokens")
		return
	}
	u := userFrom(ctx)
	if err := s.confirmIdentity(r, req.Password); err != nil {
		s.finish(w, r, err, nil)
		return
	}
	err := s.db.System(ctx, func(tx pgx.Tx) error {
		if err := removeUser(ctx, tx, u.ID, clientIP(r)); err != nil {
			if he, ok := err.(*httpError); ok && he.status == http.StatusConflict {
				return &httpError{http.StatusConflict, "you are the " + he.msg}
			}
			return err
		}
		return nil
	})
	if err == nil {
		http.SetCookie(w, &http.Cookie{Name: sessionCookie, Path: "/", MaxAge: -1})
	}
	s.finish(w, r, err, nil)
}

// closeOrg closes an organization at once and queues the purge of its data. Refused while a subscription runs.
func closeOrg(ctx context.Context, tx pgx.Tx, orgID, actorID uuid.UUID, ip string) error {
	var status, slug, name string
	var deleted bool
	if err := tx.QueryRow(ctx, `SELECT billing_status, slug, name, deleted_at IS NOT NULL FROM organizations WHERE id = $1 FOR UPDATE`,
		orgID).Scan(&status, &slug, &name, &deleted); err != nil {
		return err
	}
	if deleted {
		return &httpError{http.StatusConflict, "this organization is already being deleted"}
	}
	if status == "active" || status == "trialing" || status == "past_due" {
		return &httpError{http.StatusConflict, "cancel the subscription under Usage & billing first"}
	}
	// Closed at once: nobody can open it, SDK keys stop working, the slug is free again.
	if _, err := tx.Exec(ctx, `UPDATE organizations SET deleted_at = now(), slug = 'deleted-' || id::text,
		scim_token_hash = NULL WHERE id = $1`, orgID); err != nil {
		return err
	}
	for _, q := range []string{
		`DELETE FROM memberships WHERE org_id = $1`,
		`DELETE FROM invitations WHERE org_id = $1`,
		`DELETE FROM api_tokens WHERE org_id = $1`,
		`UPDATE project_keys SET is_active = false WHERE project_id IN (SELECT id FROM projects WHERE org_id = $1)`,
	} {
		if _, err := tx.Exec(ctx, q, orgID); err != nil {
			return err
		}
	}
	if err := audit.Record(ctx, tx, audit.Entry{ActorID: actorID, Action: "org.delete", Target: slug, IP: ip,
		Data: map[string]any{"org_id": orgID, "name": name}}); err != nil {
		return err
	}
	// Two minutes later: SDK keys are cached for 30 seconds by ingestion, and events already queued finish first.
	_, err := queue.Enqueue(ctx, tx, OrgPurgeJob, map[string]uuid.UUID{"org": orgID}, time.Now().Add(2*time.Minute))
	return err
}

// removeUser deletes an account. Refused while the user is the only owner of an organization.
func removeUser(ctx context.Context, tx pgx.Tx, userID uuid.UUID, ip string) error {
	var email string
	if err := tx.QueryRow(ctx, `SELECT email FROM users WHERE id = $1 FOR UPDATE`, userID).Scan(&email); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT o.name FROM memberships m JOIN organizations o ON o.id = m.org_id
		WHERE m.user_id = $1 AND m.role = 'owner' AND NOT EXISTS (
			SELECT 1 FROM memberships m2 WHERE m2.org_id = m.org_id AND m2.role = 'owner' AND m2.user_id <> $1)`, userID)
	if err != nil {
		return err
	}
	sole, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	if len(sole) > 0 {
		return &httpError{http.StatusConflict, "only owner of " + strings.Join(sole, ", ") +
			": make someone else an owner or delete the organization first"}
	}
	if _, err := tx.Exec(ctx, `UPDATE issues SET assignee_id = NULL WHERE assignee_id = $1`, userID); err != nil {
		return err
	}
	if err := audit.Record(ctx, tx, audit.Entry{Action: "user.close", Target: email, IP: ip}); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `DELETE FROM users WHERE id = $1`, userID)
	return err
}
