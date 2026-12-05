package api

import (
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/errorlenshq/errorlens/internal/audit"
	"github.com/errorlenshq/errorlens/internal/forward"
	"github.com/errorlenshq/errorlens/internal/notify"
)

// Forwarder as listed (never with its secret).
type Forwarder struct {
	ID         string         `json:"id"`
	Kind       string         `json:"kind"`
	Config     forward.Config `json:"config"`
	HasSecret  bool           `json:"hasSecret"`
	Enabled    bool           `json:"enabled"`
	LastSentAt *time.Time     `json:"lastSentAt"`
	LastError  string         `json:"lastError"`
}

var (
	bucketPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
	regionPattern = regexp.MustCompile(`^[a-z0-9-]{2,32}$`)
	accessKeyPat  = regexp.MustCompile(`^[A-Za-z0-9]{8,128}$`)
	indexPattern  = regexp.MustCompile(`^[A-Za-z0-9_-]{0,80}$`)
	prefixPattern = regexp.MustCompile(`^[A-Za-z0-9!_.*'()/-]{0,200}$`)
)

func (s *Server) forwarderURL(raw string) error {
	if err := notify.ValidateURL(raw); err != nil {
		return err
	}
	if u, _ := url.Parse(raw); u.Scheme != "https" && !s.cfg.AllowPrivateWebhooks {
		return errNotHTTPS
	}
	return nil
}

var errNotHTTPS = &httpError{http.StatusBadRequest, "the address must start with https://"}

func (s *Server) listForwarders(w http.ResponseWriter, r *http.Request) {
	out := []Forwarder{}
	err := s.db.InScope(r.Context(), scope(r), func(tx pgx.Tx) error {
		rows, err := tx.Query(r.Context(), `SELECT f.id, f.kind, f.config, length(f.secret) > 0, f.enabled, f.last_sent_at, f.last_error
			FROM data_forwarders f JOIN projects p ON p.id = f.project_id WHERE p.slug = $1 ORDER BY f.created_at`, chi.URLParam(r, "project"))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var f Forwarder
			var id uuid.UUID
			if err := rows.Scan(&id, &f.Kind, &f.Config, &f.HasSecret, &f.Enabled, &f.LastSentAt, &f.LastError); err != nil {
				return err
			}
			f.ID = id.String()
			out = append(out, f)
		}
		return rows.Err()
	})
	s.finish(w, r, err, out)
}

func (s *Server) createForwarder(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Kind   string         `json:"kind"`
		Config forward.Config `json:"config"`
		Secret string         `json:"secret"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	c := req.Config
	bad := func(msg string) { writeError(w, http.StatusBadRequest, msg) }
	if len(req.Secret) > 512 || strings.ContainsAny(req.Secret, "\r\n") {
		bad("invalid secret")
		return
	}
	switch req.Kind {
	case "webhook":
		if err := s.forwarderURL(c.URL); err != nil {
			bad("url " + err.Error())
			return
		}
		c = forward.Config{URL: c.URL}
	case "splunk":
		if err := s.forwarderURL(c.URL); err != nil {
			bad("HEC url " + err.Error())
			return
		}
		if !indexPattern.MatchString(c.Index) || req.Secret == "" {
			bad("an HEC token is required, and the index may hold letters, digits, - and _")
			return
		}
		c = forward.Config{URL: strings.TrimRight(c.URL, "/"), Index: c.Index}
	case "s3":
		if !bucketPattern.MatchString(c.Bucket) || (c.Region != "" && !regionPattern.MatchString(c.Region)) || !prefixPattern.MatchString(c.Prefix) ||
			strings.Contains(c.Prefix, "..") || !accessKeyPat.MatchString(c.AccessKeyID) || req.Secret == "" {
			bad("bucket, access key id and secret key are required")
			return
		}
		if c.Endpoint != "" {
			if err := s.forwarderURL(c.Endpoint); err != nil {
				bad("endpoint " + err.Error())
				return
			}
		}
		c = forward.Config{Bucket: c.Bucket, Region: c.Region, Prefix: c.Prefix, Endpoint: strings.TrimRight(c.Endpoint, "/"), AccessKeyID: c.AccessKeyID}
	default:
		bad("kind must be webhook, splunk or s3")
		return
	}
	ctx := r.Context()
	id := uuid.New()
	out := Forwarder{ID: id.String(), Kind: req.Kind, Config: c, HasSecret: req.Secret != "", Enabled: true}
	err := s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		pid, err := projectIDBySlug(ctx, tx, chi.URLParam(r, "project"))
		if err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM data_forwarders WHERE project_id = $1`, pid).Scan(&n); err != nil {
			return err
		}
		if n >= 5 {
			return &httpError{http.StatusBadRequest, "at most 5 forwarders per project"}
		}
		secret, sealed := []byte(req.Secret), false
		if s.keyring != nil && req.Secret != "" {
			if secret, err = s.keyring.Seal(ctx, orgFrom(ctx).ID, secret, id[:]); err != nil {
				return err
			}
			sealed = true
		}
		if _, err := tx.Exec(ctx, `INSERT INTO data_forwarders (id, org_id, project_id, kind, config, secret, sealed) VALUES ($1, $2, $3, $4, $5, $6, $7)`,
			id, orgFrom(ctx).ID, pid, req.Kind, c, secret, sealed); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{OrgID: orgFrom(ctx).ID, ActorID: userFrom(ctx).ID, Action: "forwarder.create", Target: chi.URLParam(r, "project") + ": " + req.Kind, IP: clientIP(r)})
	})
	s.finish(w, r, err, out)
}

func (s *Server) deleteForwarder(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "forwarderID"))
	if err != nil {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	ctx := r.Context()
	err = s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		var kind string
		if err := tx.QueryRow(ctx, `DELETE FROM data_forwarders f USING projects p WHERE f.id = $1 AND p.id = f.project_id AND p.slug = $2 RETURNING f.kind`,
			id, chi.URLParam(r, "project")).Scan(&kind); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{OrgID: orgFrom(ctx).ID, ActorID: userFrom(ctx).ID, Action: "forwarder.delete", Target: chi.URLParam(r, "project") + ": " + kind, IP: clientIP(r)})
	})
	s.finish(w, r, err, nil)
}

// testForwarder sends a sample event now and reports the destination's answer.
func (s *Server) testForwarder(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "forwarderID"))
	if err != nil {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	svc := &forward.Service{DB: s.db, Keyring: s.keyring, HTTP: s.sender.HTTP, Log: s.log}
	t, err := svc.Load(r.Context(), orgFrom(r.Context()).ID, id)
	if err != nil {
		s.finish(w, r, err, nil)
		return
	}
	sample, _ := json.Marshal(map[string]any{"event_id": strings.ReplaceAll(uuid.NewString(), "-", ""), "message": "ErrorLens test event",
		"level": "info", "timestamp": time.Now().UTC().Format(time.RFC3339), "tags": map[string]string{"test": "true"}})
	if err := svc.Send(r.Context(), t, 0, sample); err != nil {
		writeError(w, http.StatusBadGateway, "the destination refused the test event: "+err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
