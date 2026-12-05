// Package forward sends new error events, after scrubbing, to destinations a project owns: a signed
// webhook, Splunk's HTTP Event Collector, or an S3-compatible bucket.
package forward

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/errorlenshq/errorlens/internal/crypto"
	"github.com/errorlenshq/errorlens/internal/db"
	"github.com/errorlenshq/errorlens/internal/process"
	"github.com/errorlenshq/errorlens/internal/queue"
)

// JobKind delivers one event to one forwarder.
const JobKind = "forward.deliver"

// Config is a forwarder's non-secret settings.
type Config struct {
	URL         string `json:"url,omitempty"`         // webhook; Splunk HEC base URL
	Index       string `json:"index,omitempty"`       // splunk
	Bucket      string `json:"bucket,omitempty"`      // s3
	Region      string `json:"region,omitempty"`      // s3
	Prefix      string `json:"prefix,omitempty"`      // s3 key prefix
	Endpoint    string `json:"endpoint,omitempty"`    // s3-compatible endpoint (path-style); empty: AWS
	AccessKeyID string `json:"accessKeyId,omitempty"` // s3
}

// Service forwards events.
type Service struct {
	DB      *db.DB
	Keyring *crypto.Keyring
	HTTP    *http.Client // must refuse private addresses (notify.NewHTTPClient)
	Log     *slog.Logger

	mu    sync.Mutex
	cache map[uuid.UUID]cached // project → enabled forwarder ids
}

type cached struct {
	ids []uuid.UUID
	at  time.Time
}

type payload struct {
	OrgID     uuid.UUID       `json:"org"`
	Forwarder uuid.UUID       `json:"forwarder"`
	IssueID   int64           `json:"issue"`
	Event     json.RawMessage `json:"event"`
}

func (s *Service) forwarders(ctx context.Context, org, project uuid.UUID) ([]uuid.UUID, error) {
	s.mu.Lock()
	c, ok := s.cache[project]
	s.mu.Unlock()
	if ok && time.Since(c.at) < 30*time.Second {
		return c.ids, nil
	}
	var ids []uuid.UUID
	err := s.DB.InScope(ctx, db.Scope{OrgID: org}, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id FROM data_forwarders WHERE project_id = $1 AND enabled`, project)
		if err != nil {
			return err
		}
		ids, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		return err
	})
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	if s.cache == nil || len(s.cache) > 10_000 {
		s.cache = map[uuid.UUID]cached{}
	}
	s.cache[project] = cached{ids, time.Now()}
	s.mu.Unlock()
	return ids, nil
}

// OnOutcome queues a stored event for the project's forwarders.
func (s *Service) OnOutcome(ctx context.Context, job *process.Job, ev *process.Event, out process.Outcome) {
	if out.Duplicate || job.Category != "" {
		return
	}
	ids, err := s.forwarders(ctx, job.OrgID, job.ProjectID)
	if err != nil {
		s.Log.Error("forward: load forwarders", "err", err)
		return
	}
	if len(ids) == 0 {
		return
	}
	body, err := json.Marshal(ev.Payload)
	if err != nil || len(body) > 1<<20 {
		return
	}
	for _, id := range ids {
		if _, err := queue.Enqueue(ctx, s.DB.Pool, JobKind, payload{OrgID: job.OrgID, Forwarder: id, IssueID: out.IssueID, Event: body}, time.Time{}); err != nil {
			s.Log.Error("forward: enqueue", "err", err)
		}
	}
}

// Target is a forwarder ready to send.
type Target struct {
	Kind    string
	Config  Config
	Secret  string
	Project string
	Org     string
}

// Load reads a forwarder with its secret.
func (s *Service) Load(ctx context.Context, org, id uuid.UUID) (Target, error) {
	var t Target
	var secret []byte
	var sealed bool
	err := s.DB.InScope(ctx, db.Scope{OrgID: org}, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT f.kind, f.config, f.secret, f.sealed, p.slug, o.slug FROM data_forwarders f
			JOIN projects p ON p.id = f.project_id JOIN organizations o ON o.id = f.org_id WHERE f.id = $1 AND f.enabled`, id).
			Scan(&t.Kind, &t.Config, &secret, &sealed, &t.Project, &t.Org)
	})
	if err != nil {
		return t, err
	}
	if sealed {
		if s.Keyring == nil {
			return t, errors.New("forwarder secret is encrypted but ERRORLENS_ENCRYPTION_KEY is not set")
		}
		if secret, err = s.Keyring.Open(ctx, org, secret, id[:]); err != nil {
			return t, err
		}
	}
	t.Secret = string(secret)
	return t, nil
}

// Deliver is the queue handler.
func (s *Service) Deliver(ctx context.Context, j queue.Job) error {
	var p payload
	if err := json.Unmarshal(j.Payload, &p); err != nil {
		return err
	}
	t, err := s.Load(ctx, p.OrgID, p.Forwarder)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // removed or turned off meanwhile
	}
	if err != nil {
		return err
	}
	sendErr := s.Send(ctx, t, p.IssueID, p.Event)
	msg := ""
	if sendErr != nil {
		msg = sendErr.Error()
	}
	_ = s.DB.InScope(ctx, db.Scope{OrgID: p.OrgID}, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE data_forwarders SET last_error = $2, last_sent_at = CASE WHEN $2 = '' THEN now() ELSE last_sent_at END WHERE id = $1`,
			p.Forwarder, msg)
		return err
	})
	return sendErr // retried by the queue
}

// Send delivers one event.
func (s *Service) Send(ctx context.Context, t Target, issueID int64, event json.RawMessage) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var id string
	var ts float64
	var meta struct {
		EventID   string `json:"event_id"`
		Timestamp any    `json:"timestamp"`
	}
	_ = json.Unmarshal(event, &meta)
	id = meta.EventID
	switch v := meta.Timestamp.(type) {
	case float64:
		ts = v
	case string:
		if tm, err := time.Parse(time.RFC3339Nano, v); err == nil {
			ts = float64(tm.UnixNano()) / 1e9
		}
	}
	if ts == 0 {
		ts = float64(time.Now().UnixNano()) / 1e9
	}
	switch t.Kind {
	case "webhook":
		body, _ := json.Marshal(map[string]any{"action": "event.created", "organization": t.Org, "project": t.Project, "issue_id": issueID, "event": event})
		h := map[string]string{"Content-Type": "application/json"}
		if t.Secret != "" {
			mac := hmac.New(sha256.New, []byte(t.Secret))
			mac.Write(body)
			h["X-ErrorLens-Signature"] = "sha256=" + hex.EncodeToString(mac.Sum(nil))
		}
		return s.do(ctx, http.MethodPost, t.Config.URL, body, h, t.Secret)
	case "splunk":
		ev := map[string]any{"time": ts, "host": "errorlens", "source": "errorlens:" + t.Project, "sourcetype": "errorlens:event",
			"event": map[string]any{"organization": t.Org, "project": t.Project, "issue_id": issueID, "event": event}}
		if t.Config.Index != "" {
			ev["index"] = t.Config.Index
		}
		body, _ := json.Marshal(ev)
		return s.do(ctx, http.MethodPost, strings.TrimRight(t.Config.URL, "/")+"/services/collector/event", body,
			map[string]string{"Authorization": "Splunk " + t.Secret, "Content-Type": "application/json"}, t.Secret)
	case "s3":
		if id == "" {
			id = uuid.NewString()
		}
		day := time.Unix(int64(ts), 0).UTC().Format("2006/01/02")
		key := strings.Trim(t.Config.Prefix, "/")
		if key != "" {
			key += "/"
		}
		key += fmt.Sprintf("%s/%s/%s.json", t.Project, day, id)
		return s.putS3(ctx, t, key, event)
	}
	return fmt.Errorf("unknown forwarder kind %q", t.Kind)
}

func (s *Service) do(ctx context.Context, method, endpoint string, body []byte, headers map[string]string, secret string) error {
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "ErrorLens-Forwarder/1.0")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := s.HTTP.Do(req)
	if err != nil {
		if secret != "" {
			return errors.New(strings.ReplaceAll(err.Error(), secret, "<secret>"))
		}
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("destination answered %d", resp.StatusCode)
	}
	return nil
}

// putS3 uploads with AWS Signature Version 4.
func (s *Service) putS3(ctx context.Context, t Target, key string, body []byte) error {
	region := t.Config.Region
	if region == "" {
		region = "us-east-1"
	}
	var endpoint string
	escapedKey := (&url.URL{Path: key}).EscapedPath()
	if t.Config.Endpoint != "" {
		endpoint = strings.TrimRight(t.Config.Endpoint, "/") + "/" + t.Config.Bucket + "/" + escapedKey
	} else {
		endpoint = fmt.Sprintf("https://%s.s3.%s.amazonaws.com/%s", t.Config.Bucket, region, escapedKey)
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	h := SignV4(http.MethodPut, u, region, "s3", t.Config.AccessKeyID, t.Secret, body, map[string]string{"content-type": "application/json"}, now)
	return s.do(ctx, http.MethodPut, endpoint, body, h, t.Secret)
}

// SignV4 returns the headers that sign a request with AWS Signature Version 4.
func SignV4(method string, u *url.URL, region, service, accessKey, secretKey string, body []byte, extra map[string]string, now time.Time) map[string]string {
	amzDate := now.Format("20060102T150405Z")
	date := now.Format("20060102")
	sum := sha256.Sum256(body)
	payloadHash := hex.EncodeToString(sum[:])
	headers := map[string]string{"host": u.Host, "x-amz-content-sha256": payloadHash, "x-amz-date": amzDate}
	for k, v := range extra {
		headers[strings.ToLower(k)] = v
	}
	names := make([]string, 0, len(headers))
	for k := range headers {
		names = append(names, k)
	}
	sortStrings(names)
	var canonHeaders strings.Builder
	for _, k := range names {
		canonHeaders.WriteString(k + ":" + strings.TrimSpace(headers[k]) + "\n")
	}
	signed := strings.Join(names, ";")
	path := u.EscapedPath()
	if path == "" {
		path = "/"
	}
	canonical := strings.Join([]string{method, path, u.Query().Encode(), canonHeaders.String(), signed, payloadHash}, "\n")
	scope := date + "/" + region + "/" + service + "/aws4_request"
	ch := sha256.Sum256([]byte(canonical))
	toSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + hex.EncodeToString(ch[:])
	mac := func(k []byte, s string) []byte { m := hmac.New(sha256.New, k); m.Write([]byte(s)); return m.Sum(nil) }
	kSigning := mac(mac(mac(mac([]byte("AWS4"+secretKey), date), region), service), "aws4_request")
	sig := hex.EncodeToString(mac(kSigning, toSign))
	out := map[string]string{
		"Authorization":        fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s", accessKey, scope, signed, sig),
		"X-Amz-Date":           amzDate,
		"X-Amz-Content-Sha256": payloadHash,
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

func sortStrings(a []string) {
	for i := 1; i < len(a); i++ {
		for j := i; j > 0 && a[j] < a[j-1]; j-- {
			a[j], a[j-1] = a[j-1], a[j]
		}
	}
}
