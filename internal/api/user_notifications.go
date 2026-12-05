package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/errorlenshq/errorlens/internal/db"
	"github.com/errorlenshq/errorlens/internal/mail"
)

// NotificationSettings are one user's email preferences in one organization.
type NotificationSettings struct {
	Assigned    bool `json:"assigned"`    // an issue was assigned to me
	Comments    bool `json:"comments"`    // someone commented on an issue assigned to me
	Regressions bool `json:"regressions"` // an issue assigned to me came back
}

func (s *Server) getNotificationSettings(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	out := NotificationSettings{true, true, true}
	err := s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT assigned, comments, regressions FROM user_notifications WHERE user_id = $1`, userFrom(ctx).ID).
			Scan(&out.Assigned, &out.Comments, &out.Regressions)
		if err == pgx.ErrNoRows {
			return nil
		}
		return err
	})
	s.finish(w, r, err, out)
}

func (s *Server) saveNotificationSettings(w http.ResponseWriter, r *http.Request) {
	var req NotificationSettings
	if !decodeJSON(w, r, &req) {
		return
	}
	ctx := r.Context()
	err := s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO user_notifications (user_id, org_id, assigned, comments, regressions) VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (user_id, org_id) DO UPDATE SET assigned = $3, comments = $4, regressions = $5`,
			userFrom(ctx).ID, orgFrom(ctx).ID, req.Assigned, req.Comments, req.Regressions)
		return err
	})
	s.finish(w, r, err, req)
}

type activityNote struct {
	org            uuid.UUID
	orgSlug        string
	issue          int64
	title, project string
	kind           string
	actor          *uuid.UUID
	data           map[string]any
	assignee       *uuid.UUID
}

// NotifyWorkflow emails users about new activity on their issues, as their settings allow. It reads
// issue_activity after a cursor, so every entry is considered once, also with several replicas.
func NotifyWorkflow(ctx context.Context, d *db.DB, mailer mail.Mailer, orgURL func(org, path string) string, log *slog.Logger) error {
	type email struct {
		to, subject, body string
	}
	var out []email
	err := d.System(ctx, func(tx pgx.Tx) error {
		var last int64
		if err := tx.QueryRow(ctx, `SELECT last_activity FROM notification_cursor WHERE id = 1 FOR UPDATE SKIP LOCKED`).Scan(&last); err != nil {
			if err == pgx.ErrNoRows {
				return nil // another replica is on it
			}
			return err
		}
		rows, err := tx.Query(ctx, `SELECT a.id, a.org_id, o.slug, a.issue_id, i.title, p.slug, a.kind, a.user_id, a.data, i.assignee_id
			FROM issue_activity a JOIN issues i ON i.id = a.issue_id JOIN projects p ON p.id = i.project_id JOIN organizations o ON o.id = a.org_id
			WHERE a.id > $1 ORDER BY a.id LIMIT 500`, last)
		if err != nil {
			return err
		}
		var notes []activityNote
		for rows.Next() {
			var n activityNote
			var raw []byte
			if err := rows.Scan(&last, &n.org, &n.orgSlug, &n.issue, &n.title, &n.project, &n.kind, &n.actor, &raw, &n.assignee); err != nil {
				rows.Close()
				return err
			}
			_ = json.Unmarshal(raw, &n.data)
			notes = append(notes, n)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE notification_cursor SET last_activity = $1 WHERE id = 1`, last); err != nil {
			return err
		}
		if mailer == nil {
			return nil // nothing can be sent: just move the cursor
		}
		for _, n := range notes {
			var recipient *uuid.UUID
			var setting, subject, body string
			link := orgURL(n.orgSlug, fmt.Sprintf("issues/%d", n.issue))
			switch n.kind {
			case "assigned":
				a, _ := n.data["assignee"].(string)
				id, err := uuid.Parse(a)
				if err != nil || (n.actor != nil && *n.actor == id) {
					continue
				}
				recipient, setting = &id, "assigned"
				subject = fmt.Sprintf("[%s] Assigned to you: %s", n.project, clip(n.title, 120))
				body = fmt.Sprintf("%s was assigned to you.\n\n%s\n", n.title, link)
			case "comment":
				if n.assignee == nil || (n.actor != nil && *n.actor == *n.assignee) {
					continue
				}
				text, _ := n.data["text"].(string)
				recipient, setting = n.assignee, "comments"
				subject = fmt.Sprintf("[%s] New comment on %s", n.project, clip(n.title, 120))
				body = fmt.Sprintf("%s\n\n%s\n\n%s\n", n.title, clip(text, 2000), link)
			case "regression":
				if n.assignee == nil {
					continue
				}
				rel, _ := n.data["release"].(string)
				recipient, setting = n.assignee, "regressions"
				subject = fmt.Sprintf("[%s] Came back: %s", n.project, clip(n.title, 120))
				body = fmt.Sprintf("%s was resolved and happened again%s.\n\n%s\n", n.title, map[bool]string{true: " in " + rel, false: ""}[rel != ""], link)
			default:
				continue
			}
			// still a member, and the setting is on (default on)
			var to string
			var on bool
			err := tx.QueryRow(ctx, `SELECT u.email, COALESCE((SELECT CASE $3 WHEN 'assigned' THEN n.assigned WHEN 'comments' THEN n.comments ELSE n.regressions END
				FROM user_notifications n WHERE n.user_id = u.id AND n.org_id = $2), true)
				FROM users u JOIN memberships m ON m.user_id = u.id AND m.org_id = $2 WHERE u.id = $1`, *recipient, n.org, setting).Scan(&to, &on)
			if err == pgx.ErrNoRows || (err == nil && !on) {
				continue
			}
			if err != nil {
				return err
			}
			out = append(out, email{to, subject, body + "\nChange these emails under Your account → Notifications.\n"})
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, e := range out {
		if err := mailer.Send(ctx, mail.Message{To: []string{e.to}, Subject: strings.ReplaceAll(e.subject, "\n", " "), Text: e.body}); err != nil {
			log.Warn("workflow notification failed", "err", err)
		}
	}
	return nil
}

// RunWorkflowNotifications runs NotifyWorkflow every 20 seconds.
func RunWorkflowNotifications(ctx context.Context, d *db.DB, mailer mail.Mailer, orgURL func(org, path string) string, log *slog.Logger) {
	t := time.NewTicker(20 * time.Second)
	defer t.Stop()
	for {
		if err := NotifyWorkflow(ctx, d, mailer, orgURL, log); err != nil && ctx.Err() == nil {
			log.Error("workflow notifications", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
