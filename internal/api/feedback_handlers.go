package api

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// FeedbackItem is one piece of user feedback, with the issue of the error it is about.
type FeedbackItem struct {
	ID          uuid.UUID  `json:"id"`
	Project     string     `json:"project"`
	Name        string     `json:"name"`
	Email       string     `json:"email"`
	Message     string     `json:"message"`
	URL         string     `json:"url"`
	Environment string     `json:"environment"`
	Release     string     `json:"release"`
	Source      string     `json:"source"`
	Status      string     `json:"status"`
	ReceivedAt  time.Time  `json:"receivedAt"`
	EventID     *uuid.UUID `json:"eventId"`
	IssueID     *int64     `json:"issueId"`
	IssueTitle  *string    `json:"issueTitle"`
}

const feedbackColumns = `f.id, p.slug, f.name, f.email, f.message, f.url, f.environment, f.release, f.source, f.status,
	f.received_at, f.event_id, iss.id, iss.title`

// feedbackFrom joins each feedback to its error's issue (if the error was stored and still exists).
const feedbackFrom = `feedback f JOIN projects p ON p.id = f.project_id
	LEFT JOIN LATERAL (
		SELECT i.id, i.title FROM events e JOIN issues i ON i.id = e.issue_id
		WHERE f.event_id IS NOT NULL AND e.project_id = f.project_id AND e.id = f.event_id LIMIT 1
	) iss ON true`

// listFeedback: ?status=new|resolved|spam|all &project=slug &query=text &offset=0
func (s *Server) listFeedback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	where := []string{"true"}
	var args []any
	arg := func(v any) string { args = append(args, v); return "$" + strconv.Itoa(len(args)) }
	switch st := q.Get("status"); st {
	case "", "new":
		where = append(where, "f.status = 'new'")
	case "resolved", "spam":
		where = append(where, "f.status = "+arg(st))
	case "all":
	default:
		writeError(w, http.StatusBadRequest, "invalid status")
		return
	}
	if p := q.Get("project"); p != "" {
		where = append(where, "p.slug = "+arg(p))
	}
	if text := searchText(q.Get("query")); text != "" {
		like := "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(text) + "%"
		a := arg(like)
		where = append(where, "(f.message ILIKE "+a+" OR f.email ILIKE "+a+" OR f.name ILIKE "+a+")")
	}
	offset, _ := strconv.Atoi(q.Get("offset"))
	if offset < 0 || offset > 10_000 {
		offset = 0
	}
	out := []FeedbackItem{}
	var total int64
	ctx := r.Context()
	err := s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		cond := strings.Join(where, " AND ")
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM (SELECT 1 FROM feedback f JOIN projects p ON p.id = f.project_id
			WHERE `+cond+` LIMIT 10001) c`, args...).Scan(&total); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT `+feedbackColumns+` FROM `+feedbackFrom+` WHERE `+cond+`
			ORDER BY f.received_at DESC, f.id LIMIT 50 OFFSET `+strconv.Itoa(offset), args...)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, pgx.RowToStructByPos[FeedbackItem])
		return err
	})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"feedback": out, "total": total})
}

// issueFeedback: the feedback about this issue's errors.
func (s *Server) issueFeedback(w http.ResponseWriter, r *http.Request) {
	id, ok := issueID(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	out := []FeedbackItem{}
	err := s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		// from the issue's events to their feedback: both lookups use an index
		rows, err := tx.Query(ctx, `SELECT `+feedbackColumns+`
			FROM events e JOIN feedback f ON f.project_id = e.project_id AND f.event_id = e.id
			JOIN projects p ON p.id = f.project_id JOIN issues iss ON iss.id = e.issue_id
			WHERE e.issue_id = $1 AND f.status <> 'spam' ORDER BY f.received_at DESC LIMIT 100`, id)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, pgx.RowToStructByPos[FeedbackItem])
		return err
	})
	s.finish(w, r, err, out)
}

func feedbackID(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	id, err := uuid.Parse(chi.URLParam(r, "feedbackID"))
	if err != nil {
		writeError(w, http.StatusNotFound, "feedback not found")
		return uuid.Nil, false
	}
	return id, true
}

// updateFeedback: {"status": "new"|"resolved"|"spam"}.
func (s *Server) updateFeedback(w http.ResponseWriter, r *http.Request) {
	id, ok := feedbackID(w, r)
	if !ok {
		return
	}
	var req struct {
		Status string `json:"status"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Status != "new" && req.Status != "resolved" && req.Status != "spam" {
		writeError(w, http.StatusBadRequest, "status must be new, resolved or spam")
		return
	}
	ctx := r.Context()
	err := s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE feedback SET status = $2 WHERE id = $1`, id, req.Status)
		if err == nil && tag.RowsAffected() == 0 {
			return pgx.ErrNoRows
		}
		return err
	})
	s.finish(w, r, err, nil)
}

// deleteFeedback removes feedback for good (admins and owners), e.g. when someone asks for their data.
func (s *Server) deleteFeedback(w http.ResponseWriter, r *http.Request) {
	id, ok := feedbackID(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	err := s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM feedback WHERE id = $1`, id)
		if err == nil && tag.RowsAffected() == 0 {
			return pgx.ErrNoRows
		}
		return err
	})
	s.finish(w, r, err, nil)
}
