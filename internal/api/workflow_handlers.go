package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/errorlenshq/errorlens/internal/audit"
)

// updateIssueRequest changes one or more things about an issue; omitted fields stay as they are.
type updateIssueRequest struct {
	Status        *string         `json:"status"`        // unresolved | resolved | ignored (shown as "archived")
	Assignee      *string         `json:"assignee"`      // "me", a member's user id, or "" to unassign
	Priority      *string         `json:"priority"`      // high | medium | low
	Archive       *archiveRequest `json:"archive"`       // with status "ignored": when it should come back
	InNextRelease bool            `json:"inNextRelease"` // with status "resolved": only newer releases reopen it
}

// archiveRequest: an archived issue comes back (unresolved) when any condition is met. None: archived for good.
type archiveRequest struct {
	ForMinutes      int   `json:"forMinutes"`      // come back after this long
	UntilCount      int64 `json:"untilCount"`      // come back after this many more events
	UntilEscalating bool  `json:"untilEscalating"` // come back when events jump well above the usual rate
}

const maxArchiveMinutes = 366 * 24 * 60

// issueUpdate applies req to one issue inside tx and records what changed in its activity. It returns
// pgx.ErrNoRows when the issue doesn't exist (or is merged away).
func (s *Server) issueUpdate(ctx context.Context, tx pgx.Tx, r *http.Request, id int64, req *updateIssueRequest) error {
	org, actor := orgFrom(ctx), userFrom(ctx)
	var status, priority, lastRelease string
	var assignee *uuid.UUID
	var timesSeen int64
	if err := tx.QueryRow(ctx, `SELECT status, assignee_id, priority, times_seen, last_release FROM issues
		WHERE id = $1 AND status <> 'merged' FOR UPDATE`, id).Scan(&status, &assignee, &priority, &timesSeen, &lastRelease); err != nil {
		return err
	}
	act := func(kind string, data map[string]any) error {
		return recordActivity(ctx, tx, org.ID, id, kind, &actor.ID, data)
	}

	if req.Status != nil {
		data := map[string]any{"status": *req.Status}
		switch *req.Status {
		case "resolved":
			var inRelease *string
			if req.InNextRelease {
				if lastRelease == "" {
					return &httpError{http.StatusBadRequest, "this issue has no release yet: resolve it without \"in the next release\""}
				}
				inRelease = &lastRelease
				data["inNextRelease"] = lastRelease
			}
			if _, err := tx.Exec(ctx, `UPDATE issues SET status = 'resolved', resolved_at = now(), resolved_in_release = $2,
				ignore_until = NULL, ignore_until_times_seen = NULL, ignore_until_escalating = false, ignore_baseline_hourly = NULL
				WHERE id = $1`, id, inRelease); err != nil {
				return err
			}
		case "unresolved":
			if _, err := tx.Exec(ctx, `UPDATE issues SET status = 'unresolved', resolved_at = NULL, resolved_in_release = NULL,
				ignore_until = NULL, ignore_until_times_seen = NULL, ignore_until_escalating = false, ignore_baseline_hourly = NULL
				WHERE id = $1`, id); err != nil {
				return err
			}
		case "ignored":
			var until *time.Time
			var untilCount *int64
			var baseline *float64
			a := req.Archive
			if a == nil {
				a = &archiveRequest{}
			}
			if a.ForMinutes < 0 || a.ForMinutes > maxArchiveMinutes || a.UntilCount < 0 {
				return &httpError{http.StatusBadRequest, "archive: forMinutes must be 0 to 527040 and untilCount 0 or more"}
			}
			if a.ForMinutes > 0 {
				t := time.Now().Add(time.Duration(a.ForMinutes) * time.Minute)
				until, data["forMinutes"] = &t, a.ForMinutes
			}
			if a.UntilCount > 0 {
				c := timesSeen + a.UntilCount
				untilCount, data["untilCount"] = &c, a.UntilCount
			}
			if a.UntilEscalating {
				var b float64
				if err := tx.QueryRow(ctx, `SELECT COALESCE(sum(count), 0) / 168.0 FROM issue_counts
					WHERE issue_id = $1 AND bucket >= now() - interval '7 days'`, id).Scan(&b); err != nil {
					return err
				}
				baseline, data["untilEscalating"] = &b, true
			}
			if _, err := tx.Exec(ctx, `UPDATE issues SET status = 'ignored', resolved_at = NULL, resolved_in_release = NULL,
				ignore_until = $2, ignore_until_times_seen = $3, ignore_until_escalating = $4, ignore_baseline_hourly = $5,
				ignored_at = now(), ignored_times_seen = times_seen
				WHERE id = $1`, id, until, untilCount, a.UntilEscalating, baseline); err != nil {
				return err
			}
		default:
			return &httpError{http.StatusBadRequest, "status must be resolved, unresolved or ignored"}
		}
		if err := act("status", data); err != nil {
			return err
		}
		if err := audit.Record(ctx, tx, audit.Entry{OrgID: org.ID, ActorID: actor.ID, Action: "issue." + *req.Status,
			Target: strconv.FormatInt(id, 10), IP: clientIP(r)}); err != nil {
			return err
		}
	}

	if req.Assignee != nil {
		var to *uuid.UUID
		switch a := strings.TrimSpace(*req.Assignee); a {
		case "":
		case "me":
			to = &actor.ID
		default:
			uid, err := uuid.Parse(a)
			if err != nil {
				return &httpError{http.StatusBadRequest, "assignee must be \"me\", a member's user id, or \"\" to unassign"}
			}
			to = &uid
		}
		if to != nil {
			var member bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM memberships WHERE org_id = $1 AND user_id = $2)`,
				org.ID, *to).Scan(&member); err != nil {
				return err
			}
			if !member {
				return &httpError{http.StatusBadRequest, "the assignee must be a member of this organization"}
			}
		}
		if !sameUser(assignee, to) {
			if _, err := tx.Exec(ctx, `UPDATE issues SET assignee_id = $2 WHERE id = $1`, id, to); err != nil {
				return err
			}
			data := map[string]any{"assignee": nil}
			if to != nil {
				data["assignee"] = to.String()
			}
			if err := act("assigned", data); err != nil {
				return err
			}
		}
	}

	if req.Priority != nil && *req.Priority != priority {
		switch *req.Priority {
		case "high", "medium", "low":
		default:
			return &httpError{http.StatusBadRequest, "priority must be high, medium or low"}
		}
		if _, err := tx.Exec(ctx, `UPDATE issues SET priority = $2 WHERE id = $1`, id, *req.Priority); err != nil {
			return err
		}
		if err := act("priority", map[string]any{"from": priority, "to": *req.Priority}); err != nil {
			return err
		}
	}
	return nil
}

func sameUser(a, b *uuid.UUID) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// recordActivity adds an entry to an issue's timeline. user nil: ErrorLens did it (regression, auto-unarchive).
func recordActivity(ctx context.Context, tx pgx.Tx, org uuid.UUID, issue int64, kind string, user *uuid.UUID, data map[string]any) error {
	if data == nil {
		data = map[string]any{}
	}
	_, err := tx.Exec(ctx, `INSERT INTO issue_activity (org_id, issue_id, kind, user_id, data) VALUES ($1, $2, $3, $4, $5)`,
		org, issue, kind, user, data)
	return err
}

func (r *updateIssueRequest) empty() bool {
	return r.Status == nil && r.Assignee == nil && r.Priority == nil
}

func (s *Server) updateIssue(w http.ResponseWriter, r *http.Request) {
	id, ok := issueID(w, r)
	if !ok {
		return
	}
	var req updateIssueRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.empty() {
		writeError(w, http.StatusBadRequest, "nothing to change: send status, assignee or priority")
		return
	}
	var is Issue
	err := s.db.InScope(r.Context(), scope(r), func(tx pgx.Tx) error {
		if err := s.issueUpdate(r.Context(), tx, r, id, &req); err != nil {
			return err
		}
		return scanIssue(tx.QueryRow(r.Context(), `SELECT `+issueColumns+` FROM `+issueFrom+` WHERE i.id = $1`, id), &is)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "issue not found")
		return
	}
	s.finish(w, r, err, is)
}

// bulkUpdateIssues applies one change to up to 100 issues at once; issues that don't exist are skipped.
func (s *Server) bulkUpdateIssues(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs []int64 `json:"ids"`
		updateIssueRequest
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if len(req.IDs) == 0 || len(req.IDs) > 100 {
		writeError(w, http.StatusBadRequest, "ids: 1 to 100 issue ids")
		return
	}
	if req.empty() {
		writeError(w, http.StatusBadRequest, "nothing to change: send status, assignee or priority")
		return
	}
	updated := 0
	err := s.db.InScope(r.Context(), scope(r), func(tx pgx.Tx) error {
		for _, id := range req.IDs {
			err := s.issueUpdate(r.Context(), tx, r, id, &req.updateIssueRequest)
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			updated++
		}
		return nil
	})
	s.finish(w, r, err, map[string]int{"updated": updated})
}

// --- activity and comments ------------------------------------------------------------------------------

type activityUser struct {
	ID    uuid.UUID `json:"id"`
	Name  string    `json:"name"`
	Email string    `json:"email"`
}

type activityEntry struct {
	ID        int64           `json:"id"`
	Kind      string          `json:"kind"`
	User      *activityUser   `json:"user"` // null: ErrorLens
	Data      json.RawMessage `json:"data"`
	CreatedAt time.Time       `json:"createdAt"`
	EditedAt  *time.Time      `json:"editedAt"`
}

func (s *Server) listIssueActivity(w http.ResponseWriter, r *http.Request) {
	id, ok := issueID(w, r)
	if !ok {
		return
	}
	out := []activityEntry{}
	err := s.db.InScope(r.Context(), scope(r), func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM issues WHERE id = $1)`, id).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return pgx.ErrNoRows
		}
		rows, err := tx.Query(r.Context(), `SELECT a.id, a.kind, a.user_id, COALESCE(u.name, ''), COALESCE(u.email, ''), a.data, a.created_at, a.edited_at
			FROM issue_activity a LEFT JOIN users u ON u.id = a.user_id WHERE a.issue_id = $1 ORDER BY a.id LIMIT 1000`, id)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var e activityEntry
			var uid *uuid.UUID
			var name, email string
			if err := rows.Scan(&e.ID, &e.Kind, &uid, &name, &email, &e.Data, &e.CreatedAt, &e.EditedAt); err != nil {
				return err
			}
			if uid != nil {
				e.User = &activityUser{ID: *uid, Name: name, Email: email}
			}
			out = append(out, e)
		}
		return rows.Err()
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "issue not found")
		return
	}
	s.finish(w, r, err, out)
}

const maxCommentLen = 10_000

func commentText(w http.ResponseWriter, r *http.Request) (string, bool) {
	var req struct {
		Text string `json:"text"`
	}
	if !decodeJSON(w, r, &req) {
		return "", false
	}
	req.Text = strings.TrimSpace(req.Text)
	if req.Text == "" || utf8.RuneCountInString(req.Text) > maxCommentLen {
		writeError(w, http.StatusBadRequest, "a comment needs 1 to 10,000 characters")
		return "", false
	}
	return req.Text, true
}

func (s *Server) addComment(w http.ResponseWriter, r *http.Request) {
	id, ok := issueID(w, r)
	if !ok {
		return
	}
	text, ok := commentText(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	var entryID int64
	err := s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `INSERT INTO issue_activity (org_id, issue_id, kind, user_id, data)
			SELECT $1, i.id, 'comment', $3, jsonb_build_object('text', $4::text) FROM issues i WHERE i.id = $2
			RETURNING id`, orgFrom(ctx).ID, id, userFrom(ctx).ID, text).Scan(&entryID)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "issue not found")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]int64{"id": entryID})
}

// editComment: only the author may change a comment.
func (s *Server) editComment(w http.ResponseWriter, r *http.Request) {
	id, ok := issueID(w, r)
	if !ok {
		return
	}
	cid, err := strconv.ParseInt(chi.URLParam(r, "commentID"), 10, 64)
	if err != nil {
		writeError(w, http.StatusNotFound, "comment not found")
		return
	}
	text, ok := commentText(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	err = s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		var author *uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT user_id FROM issue_activity WHERE id = $1 AND issue_id = $2 AND kind = 'comment' FOR UPDATE`,
			cid, id).Scan(&author); err != nil {
			return err
		}
		if author == nil || *author != userFrom(ctx).ID {
			return &httpError{http.StatusForbidden, "only the author can edit a comment"}
		}
		_, err := tx.Exec(ctx, `UPDATE issue_activity SET data = jsonb_build_object('text', $2::text), edited_at = now()
			WHERE id = $1 AND data->>'text' IS DISTINCT FROM $2::text`, cid, text)
		return err
	})
	s.finish(w, r, err, nil)
}

// deleteComment: the author, or an admin or owner, may remove a comment.
func (s *Server) deleteComment(w http.ResponseWriter, r *http.Request) {
	id, ok := issueID(w, r)
	if !ok {
		return
	}
	cid, err := strconv.ParseInt(chi.URLParam(r, "commentID"), 10, 64)
	if err != nil {
		writeError(w, http.StatusNotFound, "comment not found")
		return
	}
	ctx := r.Context()
	err = s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		var author *uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT user_id FROM issue_activity WHERE id = $1 AND issue_id = $2 AND kind = 'comment' FOR UPDATE`,
			cid, id).Scan(&author); err != nil {
			return err
		}
		role := orgFrom(ctx).Role
		if (author == nil || *author != userFrom(ctx).ID) && role != "owner" && role != "admin" {
			return &httpError{http.StatusForbidden, "only the author or an admin can delete a comment"}
		}
		if _, err := tx.Exec(ctx, `DELETE FROM issue_activity WHERE id = $1`, cid); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{OrgID: orgFrom(ctx).ID, ActorID: userFrom(ctx).ID, Action: "issue.comment_delete",
			Target: strconv.FormatInt(id, 10), IP: clientIP(r)})
	})
	s.finish(w, r, err, nil)
}
