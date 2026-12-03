package ingest

import (
	"context"
	_ "embed"
	"encoding/json"
	"net/http"
	"net/mail"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/errorlenshq/errorlens/internal/db"
	"github.com/errorlenshq/errorlens/internal/jsonsafe"
	"github.com/errorlenshq/errorlens/internal/metrics"
	"github.com/errorlenshq/errorlens/internal/scrub"
)

// User feedback arrives four ways: the envelope items "feedback" (the feedback widget) and "user_report"
// (older SDKs), POST /api/{project}/feedback/ for your own forms, and the crash-report form SDKs open after
// an error (/api/embed/error-page/).

const (
	maxFeedbackMessage = 4096
	maxFeedbackBody    = 32 << 10
)

// Feedback is one message from a user.
type Feedback struct {
	EventID     *uuid.UUID
	Name        string
	Email       string
	Message     string
	URL         string
	Environment string
	Release     string
	Source      string
}

func clipRunes(s string, n int) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n])
}

// clean bounds every field, keeps only a well-formed email and an http(s) URL, and scrubs the message
// with the project's data scrubbing rules. It reports false when there is no message.
func (f *Feedback) clean(sc scrub.Config) bool {
	f.Message = clipRunes(f.Message, maxFeedbackMessage)
	if f.Message == "" {
		return false
	}
	f.Message = scrub.New(sc).String(f.Message)
	f.Name = clipRunes(f.Name, 128)
	f.Email = clipRunes(f.Email, 254)
	if a, err := mail.ParseAddress(f.Email); err != nil || a.Address != f.Email {
		f.Email = ""
	}
	f.URL = clipRunes(f.URL, 2000)
	if u, err := url.Parse(f.URL); err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		f.URL = "" // never store a javascript: or data: link that the dashboard might show
	}
	f.Environment, f.Release = clipRunes(f.Environment, 64), clipRunes(f.Release, 250)
	return true
}

func parseEventID(s string) *uuid.UUID {
	if id, err := uuid.Parse(strings.TrimSpace(s)); err == nil && id != uuid.Nil {
		return &id
	}
	return nil
}

// saveFeedback stores feedback after the project's rate limit allows it. Feedback doesn't count against
// the event quota.
func (h *Handler) saveFeedback(ctx context.Context, key *projectKey, f *Feedback) (bool, error) {
	if !f.clean(key.Scrub) {
		return false, nil
	}
	if !h.limiter.Allow(key.ProjectID.String()) {
		metrics.IngestItems.WithLabelValues("feedback", "rate_limited").Inc()
		return false, nil
	}
	err := h.DB.InScope(ctx, db.Scope{OrgID: key.OrgID}, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO feedback (id, org_id, project_id, event_id, name, email, message, url, environment, release, source)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
			uuid.New(), key.OrgID, key.ProjectID, f.EventID, f.Name, f.Email, f.Message, f.URL, f.Environment, f.Release, f.Source)
		return err
	})
	if err == nil {
		metrics.IngestItems.WithLabelValues("feedback", "accepted").Inc()
	}
	return err == nil, err
}

// feedbackFromItem reads an envelope "feedback" or "user_report" item.
func feedbackFromItem(it Item) *Feedback {
	payload := jsonsafe.NoNUL(it.Payload)
	if len(payload) > maxFeedbackBody {
		return nil
	}
	if it.Type == "user_report" {
		var r struct {
			EventID  string `json:"event_id"`
			Name     string `json:"name"`
			Email    string `json:"email"`
			Comments string `json:"comments"`
		}
		if json.Unmarshal(payload, &r) != nil {
			return nil
		}
		return &Feedback{EventID: parseEventID(r.EventID), Name: r.Name, Email: r.Email, Message: r.Comments, Source: "crash-report"}
	}
	var ev struct {
		Release     string `json:"release"`
		Environment string `json:"environment"`
		Contexts    struct {
			Feedback struct {
				Message           string `json:"message"`
				ContactEmail      string `json:"contact_email"`
				Name              string `json:"name"`
				URL               string `json:"url"`
				AssociatedEventID string `json:"associated_event_id"`
				Source            string `json:"source"`
			} `json:"feedback"`
		} `json:"contexts"`
	}
	if json.Unmarshal(payload, &ev) != nil {
		return nil
	}
	fb := ev.Contexts.Feedback
	return &Feedback{EventID: parseEventID(fb.AssociatedEventID), Name: fb.Name, Email: fb.ContactEmail, Message: fb.Message,
		URL: fb.URL, Environment: ev.Environment, Release: ev.Release, Source: "widget"}
}

// feedbackAPI: POST /api/{projectID}/feedback/ {"message", "name", "email", "url", "eventId", "environment",
// "release"}, authenticated with the DSN key like events.
func (h *Handler) feedbackAPI(w http.ResponseWriter, r *http.Request) {
	key, status, msg := h.authenticate(r, "")
	if key == nil {
		fail(w, status, msg)
		return
	}
	body, err := readBody(w, r)
	if err != nil {
		fail(w, statusFor(err), err.Error())
		return
	}
	if len(body) > maxFeedbackBody {
		fail(w, http.StatusRequestEntityTooLarge, "feedback too large")
		return
	}
	var req struct {
		Message, Name, Email, URL, EventID, Environment, Release string
	}
	if err := json.Unmarshal(jsonsafe.NoNUL(body), &req); err != nil {
		fail(w, http.StatusBadRequest, "invalid feedback JSON")
		return
	}
	saved, err := h.saveFeedback(r.Context(), key, &Feedback{EventID: parseEventID(req.EventID), Name: req.Name, Email: req.Email,
		Message: req.Message, URL: req.URL, Environment: req.Environment, Release: req.Release, Source: "api"})
	switch {
	case err != nil:
		h.Log.Error("ingest: store feedback", "err", err)
		fail(w, http.StatusServiceUnavailable, "temporarily unavailable")
	case !saved && strings.TrimSpace(req.Message) == "":
		fail(w, http.StatusBadRequest, "message is required")
	case !saved:
		fail(w, http.StatusTooManyRequests, "rate limit exceeded")
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

//go:embed errorpage.js
var errorPageJS []byte

// keyFromDSN authenticates the crash-report form, which carries the DSN in its query.
func (h *Handler) keyFromDSN(r *http.Request) (*projectKey, int, string) {
	u, err := url.Parse(r.URL.Query().Get("dsn"))
	if err != nil || u.User == nil {
		return nil, http.StatusUnauthorized, "missing or invalid dsn"
	}
	seq, err := strconv.ParseInt(u.Path[strings.LastIndex(u.Path, "/")+1:], 10, 64)
	if err != nil {
		return nil, http.StatusUnauthorized, "invalid dsn"
	}
	key, err := h.lookup(r.Context(), u.User.Username())
	if err != nil {
		h.Log.Error("ingest: key lookup", "err", err)
		return nil, http.StatusServiceUnavailable, "temporarily unavailable"
	}
	if key == nil || key.ProjectSeq != seq {
		return nil, http.StatusUnauthorized, "invalid dsn"
	}
	return key, 0, ""
}

// errorPage: GET returns the crash-report form script SDKs inject after an error; POST receives the form.
func (h *Handler) errorPage(w http.ResponseWriter, r *http.Request) {
	key, status, msg := h.keyFromDSN(r)
	if key == nil {
		fail(w, status, msg)
		return
	}
	if r.Method == http.MethodGet {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=3600")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write(errorPageJS)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxFeedbackBody)
	if err := r.ParseForm(); err != nil {
		fail(w, http.StatusBadRequest, "invalid form")
		return
	}
	saved, err := h.saveFeedback(r.Context(), key, &Feedback{EventID: parseEventID(r.URL.Query().Get("eventId")),
		Name: r.PostForm.Get("name"), Email: r.PostForm.Get("email"), Message: r.PostForm.Get("comments"),
		URL: r.Header.Get("Referer"), Source: "crash-report"})
	switch {
	case err != nil:
		h.Log.Error("ingest: store feedback", "err", err)
		fail(w, http.StatusServiceUnavailable, "temporarily unavailable")
	case !saved && strings.TrimSpace(r.PostForm.Get("comments")) == "":
		fail(w, http.StatusBadRequest, "please describe what happened")
	case !saved:
		fail(w, http.StatusTooManyRequests, "rate limit exceeded")
	default:
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}
}
