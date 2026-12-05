package ingest

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/errorlenshq/errorlens/internal/custommetrics"
	"github.com/errorlenshq/errorlens/internal/metrics"
	"github.com/errorlenshq/errorlens/internal/profiles"
	"golang.org/x/time/rate"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/errorlenshq/errorlens/internal/jsonsafe"

	"github.com/andybalholm/brotli"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/errorlenshq/errorlens/internal/auth"
	"github.com/errorlenshq/errorlens/internal/crypto"
	"github.com/errorlenshq/errorlens/internal/db"
	"github.com/errorlenshq/errorlens/internal/logs"
	"github.com/errorlenshq/errorlens/internal/monitor"
	"github.com/errorlenshq/errorlens/internal/perf"
	"github.com/errorlenshq/errorlens/internal/process"
	"github.com/errorlenshq/errorlens/internal/queue"
	"github.com/errorlenshq/errorlens/internal/scrub"
	"github.com/errorlenshq/errorlens/internal/usage"
)

// Size limits (SDKs keep events well below these).
const (
	maxCompressed   = 20 << 20
	maxDecompressed = 40 << 20
	maxEventSize    = 1 << 20
)

// Handler serves the ingestion endpoints.
type Handler struct {
	DB  *db.DB
	Log *slog.Logger
	// Per-key rate limit: Burst events, refilling one every Every.
	limiter *auth.Limiter
	// Sessions have their own, larger allowance: one arrives with every app start or page load.
	sessionLimiter *auth.Limiter
	metricLimiter  *auth.Limiter
	replayLimiter  *auth.Limiter
	profileLimiter *auth.Limiter

	mu        sync.Mutex
	cache     map[string]cachedKey // public key -> project
	keyLimits map[uuid.UUID]*keyLimit

	// Monitors, when set, receives cron check-ins.
	Monitors *monitor.Service

	// Meter, when set, enforces monthly quotas and records usage.
	Meter *usage.Meter

	// Keyring, when set, encrypts stored attachments.
	Keyring *crypto.Keyring

	// Extra handles additional envelope item types (e.g. transactions,
	// check-ins). It returns true if it consumed the item.
	Extra func(ctx context.Context, org, project uuid.UUID, sc scrub.Config, it Item) bool
}

type projectKey struct {
	KeyID      uuid.UUID
	OrgID      uuid.UUID
	ProjectID  uuid.UUID
	ProjectSeq int64
	Scrub      scrub.Config
	Filters    *Filters // nil: none
	RateCount  int      // per-key limit: RateCount events per RateWindow seconds (0: none)
	RateWindow int

	StoreAttachments bool
	StoreReplays     bool
}

type cachedKey struct {
	key     *projectKey // nil = unknown/inactive key
	expires time.Time
}

// NewHandler returns an ingest handler. Rate limit defaults to a sustained
// 100 events/s with bursts of 1000 per DSN key.
func NewHandler(d *db.DB, log *slog.Logger) *Handler {
	return &Handler{
		DB:             d,
		Log:            log,
		limiter:        auth.NewLimiter(10*time.Millisecond, 1000),
		sessionLimiter: auth.NewLimiter(2*time.Millisecond, 10000),
		metricLimiter:  auth.NewLimiter(5*time.Millisecond, 2000),
		replayLimiter:  auth.NewLimiter(20*time.Millisecond, 500),
		profileLimiter: auth.NewLimiter(100*time.Millisecond, 100),
		cache:          map[string]cachedKey{},
	}
}

// Routes mounts the ingest endpoints on r.
func (h *Handler) Routes(r chi.Router) {
	r.Group(func(r chi.Router) {
		r.Use(cors)
		r.Options("/api/{projectID}/envelope/", noContent)
		r.Options("/api/{projectID}/store/", noContent)
		r.Post("/api/{projectID}/envelope/", h.envelope)
		r.Post("/api/{projectID}/store/", h.store)
		// Content Security Policy violation reports (report-uri and the Reporting API).
		r.Options("/api/{projectID}/security/", noContent)
		r.Post("/api/{projectID}/security/", h.security)
		// User feedback from your own forms, and the crash-report form SDKs open after an error.
		r.Options("/api/{projectID}/feedback/", noContent)
		r.Post("/api/{projectID}/feedback/", h.feedbackAPI)
		r.Get("/api/embed/error-page/", h.errorPage)
		r.Post("/api/embed/error-page/", h.errorPage)
		// OpenTelemetry logs (OTLP/HTTP, protobuf or JSON). Authenticate with the
		// DSN public key: "Authorization: Bearer <key>" or "x-errorlens-key: <key>".
		r.Options("/v1/logs", noContent)
		r.Post("/v1/logs", h.otlpLogs)
		r.Options("/v1/traces", noContent)
		r.Post("/v1/traces", h.otlpTraces)
		// Simple cron check-ins for shell scripts:
		//   curl "https://host/api/1/monitors/nightly-backup/checkin?key=<dsn key>&status=ok"
		r.Get("/api/{projectID}/monitors/{slug}/checkin", h.checkin)
		r.Post("/api/{projectID}/monitors/{slug}/checkin", h.checkin)
	})
}

// Browser SDKs post cross-origin. The DSN key is public by design, so any
// origin may submit; per-project origin allow-lists come later.
func cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hd := w.Header()
		hd.Set("Access-Control-Allow-Origin", "*")
		hd.Set("Access-Control-Allow-Methods", "POST, OPTIONS")
		hd.Set("Access-Control-Allow-Headers", "Content-Type, Content-Encoding, "+hdrAuth+", Authorization, X-ErrorLens-Key, "+hdrTrace+", traceparent, tracestate, baggage")
		hd.Set("Access-Control-Expose-Headers", hdrError+", "+hdrRateLimits+", Retry-After")
		hd.Set("Access-Control-Max-Age", "3600")
		next.ServeHTTP(w, r)
	})
}

func noContent(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }

func fail(w http.ResponseWriter, status int, msg string) {
	w.Header().Set(hdrError, msg)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"detail": msg})
}

func ok(w http.ResponseWriter, eventID string) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"id": eventID})
}

// --- endpoints ---------------------------------------------------------------

func (h *Handler) envelope(w http.ResponseWriter, r *http.Request) {
	body, err := readBody(w, r)
	if err != nil {
		fail(w, statusFor(err), err.Error())
		return
	}
	env, err := ParseEnvelope(body)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	dsnKey := ""
	if dsn, _ := env.Header["dsn"].(string); dsn != "" {
		if u, err := url.Parse(dsn); err == nil && u.User != nil {
			dsnKey = u.User.Username()
		}
	}
	key, status, msg := h.authenticate(r, dsnKey)
	if key == nil {
		fail(w, status, msg)
		return
	}

	var events []map[string]any
	var attachments []*attachment
	var logRecords []logs.Record
	var transactions []perf.Transaction
	var sessions []*sessionCounts
	var points []custommetrics.Point
	var replayEvent *replayEvent
	var profileList []*profiles.Profile
	var recordings []*replaySegment
	now := time.Now().UTC()
	for _, it := range env.Items {
		switch it.Type {
		case "event", "transaction", "check_in", "log", "span":
			it.Payload = jsonsafe.NoNUL(it.Payload) // JSON items only: attachments are binary
		}
		switch it.Type {
		case "event":
			if len(it.Payload) > maxEventSize {
				h.Log.Debug("ingest: dropping oversized event", "size", len(it.Payload))
				continue
			}
			var ev map[string]any
			if err := json.Unmarshal(it.Payload, &ev); err != nil {
				fail(w, http.StatusBadRequest, "invalid event JSON")
				return
			}
			if reason := key.Filters.Match(ev); reason != "" {
				h.filtered(key, reason)
				continue
			}
			events = append(events, ev)
		case "transaction":
			var ev map[string]any
			if len(it.Payload) > 4*maxEventSize || json.Unmarshal(it.Payload, &ev) != nil {
				continue
			}
			ev = scrub.New(key.Scrub).Event(ev)
			if t, err := perf.FromSDKEvent(ev); err == nil {
				perf.Scrub(t, scrub.New(key.Scrub))
				transactions = append(transactions, *t)
			}
		case "span":
			// standalone spans: only those carrying web vitals (INP) are kept, as vitals of their page
			if t := perf.FromSpanItem(it.Payload, env.Header); t != nil && len(transactions) < 1000 {
				perf.Scrub(t, scrub.New(key.Scrub))
				transactions = append(transactions, *t)
			}
		case "check_in":
			var c monitor.CheckIn
			if h.Monitors != nil && json.Unmarshal(it.Payload, &c) == nil {
				if err := h.Monitors.RecordCheckIn(r.Context(), key.OrgID, key.ProjectID, c); err != nil {
					h.Log.Debug("ingest: check-in rejected", "err", err)
					h.stat(key, "check_in", "invalid", 1)
				} else {
					h.stat(key, "check_in", "accepted", 1)
				}
			}
		case "attachment":
			if a := attachmentFromItem(it); a != nil && key.StoreAttachments && len(attachments) < maxAttachmentsPerItem {
				attachments = append(attachments, a)
			} else {
				h.stat(key, "attachment", "filtered", 1)
			}
		case "feedback", "user_report":
			if fb := feedbackFromItem(it); fb != nil {
				if _, err := h.saveFeedback(r.Context(), key, fb); err != nil {
					h.Log.Error("ingest: store feedback", "err", err)
				} else {
					h.stat(key, "feedback", "accepted", 1)
				}
			}
		case "session", "sessions":
			if len(sessions) >= maxSessionItems || !h.sessionLimiter.Allow(key.ProjectID.String()) {
				metrics.IngestItems.WithLabelValues("session", "rate_limited").Inc()
				h.stat(key, "session", "rate_limited", 1)
				continue
			}
			if it.Type == "session" {
				if c := parseSession(it.Payload, now); c != nil {
					sessions = append(sessions, c)
				}
				continue
			}
			for _, c := range parseSessionAggregates(it.Payload, now) {
				sessions = append(sessions, &c)
			}
		case "replay_event", "replay_recording":
			if !key.StoreReplays {
				h.stat(key, "replay", "filtered", 1)
				continue
			}
			if !h.replayLimiter.Allow(key.ProjectID.String()) {
				h.stat(key, "replay", "rate_limited", 1)
				continue
			}
			if it.Type == "replay_event" {
				replayEvent = parseReplayEvent(it.Payload, now)
			} else if seg := parseReplayRecording(it.Payload); seg != nil {
				recordings = append(recordings, seg)
			}
		case "profile":
			if len(profileList) >= 5 || !h.profileLimiter.Allow(key.ProjectID.String()) {
				h.stat(key, "profile", "rate_limited", 1)
				continue
			}
			if p, err := profiles.Parse(it.Payload, now); err == nil {
				profileList = append(profileList, p)
			} else {
				h.Log.Debug("ingest: profile rejected", "err", err)
				h.stat(key, "profile", "invalid", 1)
			}
		case "statsd", "metric_buckets":
			if it.Type == "statsd" && len(points) < 5000 && h.metricLimiter.Allow(key.ProjectID.String()) {
				points = append(points, custommetrics.ParseStatsd(it.Payload, now, scrub.New(key.Scrub))...)
			} else {
				h.stat(key, "metric", "rate_limited", 1)
			}
		case "log":
			recs, err := logs.ParseEnvelopeItem(it.Payload)
			if err != nil {
				h.Log.Debug("ingest: bad log item", "err", err)
				continue
			}
			logRecords = append(logRecords, recs...)
		case "client_report":
			h.clientReport(key, it.Payload)
		default:
			if h.Extra != nil && h.Extra(r.Context(), key.OrgID, key.ProjectID, key.Scrub, it) {
				continue
			}
			// client_report, replay, profile …:
			// accepted but not stored, so SDKs don't retry.
		}
	}
	// sessions are kept even when the envelope's events are over a limit
	if len(sessions) > 0 {
		if err := h.saveSessions(r.Context(), key, sessions); err != nil {
			h.Log.Error("ingest: store sessions", "err", err)
		} else {
			countSessions(len(sessions))
			h.stat(key, "session", "accepted", len(sessions))
		}
	}
	// replays are kept even when the envelope's events are over a limit (they have their own)
	if replayEvent != nil || len(recordings) > 0 {
		if err := h.saveReplay(r.Context(), key, replayEvent, recordings); err != nil {
			h.Log.Error("ingest: store replay", "err", err)
		} else {
			h.stat(key, "replay", "accepted", len(recordings))
		}
	}
	// metrics, like sessions, are kept even when the envelope's events are over a limit
	if points = custommetrics.Limit(key.ProjectID, points); len(points) > 0 {
		if err := custommetrics.Enqueue(r.Context(), h.DB, key.OrgID, key.ProjectID, points); err != nil {
			h.Log.Error("ingest: enqueue metrics", "err", err)
		} else {
			metrics.IngestItems.WithLabelValues("metric", "accepted").Add(float64(len(points)))
			h.stat(key, "metric", "accepted", len(points))
		}
	}
	if !h.allow(w, key, len(events)) {
		h.stat(key, "transaction", "rate_limited", len(transactions))
		h.stat(key, "profile", "rate_limited", len(profileList))
		h.stat(key, "log", "rate_limited", len(logRecords))
		h.stat(key, "attachment", "rate_limited", len(attachments))
		return
	}
	for _, p := range profileList {
		if err := profiles.Enqueue(r.Context(), h.DB, key.OrgID, key.ProjectID, p); err != nil {
			h.Log.Error("ingest: enqueue profile", "err", err)
		} else {
			metrics.IngestItems.WithLabelValues("profile", "accepted").Inc()
			h.stat(key, "profile", "accepted", 1)
		}
	}
	if len(transactions) > 0 {
		if err := perf.Enqueue(r.Context(), h.DB, key.OrgID, key.ProjectID, transactions); err != nil {
			h.Log.Error("ingest: enqueue transactions", "err", err)
			fail(w, http.StatusServiceUnavailable, "temporarily unavailable")
			return
		}
		metrics.IngestItems.WithLabelValues("transaction", "accepted").Add(float64(len(transactions)))
		h.stat(key, "transaction", "accepted", len(transactions))
	}
	if len(logRecords) > 0 {
		recs := logs.Clean(logRecords, scrub.New(key.Scrub), time.Now().UTC())
		if h.Meter != nil {
			h.Meter.Logs(key.OrgID, len(recs))
		}
		if err := logs.Enqueue(r.Context(), h.DB, key.OrgID, key.ProjectID, recs); err != nil {
			h.Log.Error("ingest: enqueue logs", "err", err)
			fail(w, http.StatusServiceUnavailable, "temporarily unavailable")
			return
		}
		metrics.IngestItems.WithLabelValues("log", "accepted").Add(float64(len(recs)))
		h.stat(key, "log", "accepted", len(recs))
	}
	eventID, _ := env.Header["event_id"].(string)
	storedID := ""
	for _, ev := range events {
		// an attachment belongs to the envelope's event: make sure the stored event has that id
		if eventID != "" && len(events) == 1 {
			if _, has := ev["event_id"].(string); !has {
				ev["event_id"] = eventID
			}
		}
		id, err := h.enqueue(r.Context(), key, ev)
		if err != nil {
			h.Log.Error("ingest: enqueue", "err", err)
			fail(w, http.StatusServiceUnavailable, "temporarily unavailable")
			return
		}
		if eventID == "" {
			eventID = id
		}
		storedID = id
	}
	h.stat(key, "error", "accepted", len(events))
	// attachments are kept only with an accepted event (not one that was filtered or rate limited)
	if len(attachments) > 0 && len(events) == 1 {
		if err := h.saveAttachments(r.Context(), key, storedID, attachments); err != nil {
			h.Log.Error("ingest: store attachments", "err", err)
		} else {
			h.stat(key, "attachment", "accepted", len(attachments))
		}
	}
	ok(w, eventID)
}

// store is the legacy single-event endpoint used by older SDKs.
func (h *Handler) store(w http.ResponseWriter, r *http.Request) {
	body, err := readBody(w, r)
	if err != nil {
		fail(w, statusFor(err), err.Error())
		return
	}
	key, status, msg := h.authenticate(r, "")
	if key == nil {
		fail(w, status, msg)
		return
	}
	// Very old SDKs send base64(zlib(json)).
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) > 0 && trimmed[0] != '{' {
		if dec, err := base64.StdEncoding.DecodeString(string(trimmed)); err == nil {
			if zr, err := zlib.NewReader(bytes.NewReader(dec)); err == nil {
				if out, err := io.ReadAll(io.LimitReader(zr, maxEventSize+1)); err == nil {
					trimmed = out
				}
			}
		}
	}
	if len(trimmed) > maxEventSize {
		fail(w, http.StatusRequestEntityTooLarge, "event too large")
		return
	}
	var ev map[string]any
	if err := json.Unmarshal(jsonsafe.NoNUL(trimmed), &ev); err != nil {
		fail(w, http.StatusBadRequest, "invalid event JSON")
		return
	}
	if reason := key.Filters.Match(ev); reason != "" {
		h.filtered(key, reason)
		id, _ := ev["event_id"].(string)
		ok(w, id) // accepted as far as the SDK knows: it must not retry
		return
	}
	if !h.allow(w, key, 1) {
		return
	}
	id, err := h.enqueue(r.Context(), key, ev)
	if err != nil {
		h.Log.Error("ingest: enqueue", "err", err)
		fail(w, http.StatusServiceUnavailable, "temporarily unavailable")
		return
	}
	h.stat(key, "error", "accepted", 1)
	ok(w, id)
}

// allow decides whether n events from key may be queued: the server-wide per-project limit, the key's own
// limit, then the organization's monthly quota and spike protection. SDKs back off on the rate-limit header.
func (h *Handler) allow(w http.ResponseWriter, key *projectKey, n int) bool {
	if n == 0 {
		return true
	}
	refuse := func(reason, limits string, retry int) bool {
		metrics.IngestItems.WithLabelValues("event", reason).Add(float64(n))
		if reason == "over_quota" {
			h.stat(key, "error", "over_quota", n)
		} else {
			h.stat(key, "error", "rate_limited", n)
		}
		w.Header().Set("Retry-After", strconv.Itoa(retry))
		w.Header().Set(hdrRateLimits, limits)
		msg := map[string]string{"rate_limited": "rate limit exceeded", "key_rate_limited": "this DSN key's rate limit is exceeded",
			"over_quota": "monthly event quota exceeded", "spike_protected": "spike protection: far more events than usual this hour"}[reason]
		fail(w, http.StatusTooManyRequests, msg)
		return false
	}
	for i := 0; i < n; i++ {
		if !h.limiter.Allow(key.ProjectID.String()) {
			if h.Meter != nil {
				h.Meter.Dropped(key.OrgID, n)
			}
			return refuse("rate_limited", "1::key", 1)
		}
	}
	if key.RateCount > 0 {
		if lim := h.keyLimiter(key); !lim.AllowN(time.Now(), n) {
			if h.Meter != nil {
				h.Meter.Dropped(key.OrgID, n)
			}
			retry := int(float64(key.RateWindow)/float64(key.RateCount)*float64(n)) + 1
			return refuse("key_rate_limited", strconv.Itoa(retry)+"::key", retry)
		}
	}
	if h.Meter != nil {
		switch d := h.Meter.Check(context.Background(), key.OrgID, n); {
		case d.OK:
		case d.Reason == "spike":
			return refuse("spike_protected", strconv.Itoa(d.RetryAfter)+"::organization:spike_protection", d.RetryAfter)
		default:
			return refuse("over_quota", "3600::organization:quota_exceeded", 3600)
		}
	}
	return true
}

// keyLimiter returns the token bucket for a key's own limit, rebuilt when the limit changes.
func (h *Handler) keyLimiter(key *projectKey) *rate.Limiter {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.keyLimits == nil {
		h.keyLimits = map[uuid.UUID]*keyLimit{}
	}
	kl := h.keyLimits[key.KeyID]
	if kl == nil || kl.count != key.RateCount || kl.window != key.RateWindow {
		if len(h.keyLimits) > 10_000 {
			h.keyLimits = map[uuid.UUID]*keyLimit{}
		}
		kl = &keyLimit{count: key.RateCount, window: key.RateWindow,
			lim: rate.NewLimiter(rate.Limit(float64(key.RateCount)/float64(key.RateWindow)), key.RateCount)}
		h.keyLimits[key.KeyID] = kl
	}
	return kl.lim
}

type keyLimit struct {
	count, window int
	lim           *rate.Limiter
}

// filtered counts an event dropped by an inbound filter.
func (h *Handler) filtered(key *projectKey, reason string) {
	metrics.IngestItems.WithLabelValues("event", "filtered_"+reason).Inc()
	h.stat(key, "error", "filtered", 1)
	if h.Meter != nil {
		h.Meter.Filtered(key.OrgID, 1)
	}
}

// enqueue scrubs the event and queues it for processing. The unscrubbed
// event never leaves this function.
func (h *Handler) enqueue(ctx context.Context, key *projectKey, ev map[string]any) (string, error) {
	s := scrub.New(key.Scrub)
	ev = s.Event(ev)
	id, _ := ev["event_id"].(string)
	if id == "" {
		id = strings.ReplaceAll(uuid.NewString(), "-", "")
		ev["event_id"] = id
	}
	_, err := queue.Enqueue(ctx, h.DB.Pool, process.JobKind, process.Job{
		OrgID:      key.OrgID,
		ProjectID:  key.ProjectID,
		ReceivedAt: time.Now().UTC(),
		Scrubbed:   s.Count,
		Event:      ev,
	}, time.Time{})
	if err == nil {
		metrics.IngestItems.WithLabelValues("event", "accepted").Inc()
	}
	return id, err
}

// --- authentication ------------------------------------------------------------

// authenticate finds the DSN public key in the SDK auth header, Authorization,
// the public-key query parameter or the envelope header, and checks it
// belongs to the project in the URL.
func (h *Handler) authenticate(r *http.Request, envelopeKey string) (*projectKey, int, string) {
	public := keyFromAuthHeader(r.Header.Get(hdrAuth))
	if public == "" {
		public = keyFromAuthHeader(r.Header.Get("Authorization"))
	}
	if public == "" {
		public = strings.TrimSpace(r.Header.Get("X-ErrorLens-Key")) // for hand-written clients
	}
	if public == "" {
		public = r.URL.Query().Get(paramPublicKey)
	}
	if public == "" {
		public = r.URL.Query().Get("key")
	}
	if public == "" {
		public = envelopeKey
	}
	if public == "" {
		return nil, http.StatusUnauthorized, "missing authentication"
	}
	seq, err := strconv.ParseInt(chi.URLParam(r, "projectID"), 10, 64)
	if err != nil {
		return nil, http.StatusBadRequest, "invalid project id"
	}
	key, err := h.lookup(r.Context(), public)
	if err != nil {
		h.Log.Error("ingest: key lookup", "err", err)
		return nil, http.StatusServiceUnavailable, "temporarily unavailable"
	}
	if key == nil || key.ProjectSeq != seq {
		return nil, http.StatusUnauthorized, "invalid DSN"
	}
	return key, 0, ""
}

// keyFromAuthHeader extracts the public key from an SDK auth header
// ("<scheme> <key-param>=abc, <version-param>=7").
func keyFromAuthHeader(header string) string {
	header = strings.TrimSpace(header)
	if !strings.HasPrefix(strings.ToLower(header), authScheme) {
		return ""
	}
	for _, part := range strings.Split(header[len(authScheme):], ",") {
		k, v, found := strings.Cut(strings.TrimSpace(part), "=")
		if found && strings.TrimSpace(k) == paramPublicKey {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// lookup resolves a public key, caching results briefly so ingestion does
// not hit the database for every event.
func (h *Handler) lookup(ctx context.Context, public string) (*projectKey, error) {
	h.mu.Lock()
	if c, ok := h.cache[public]; ok && time.Now().Before(c.expires) {
		h.mu.Unlock()
		return c.key, nil
	}
	h.mu.Unlock()

	var k projectKey
	var ipMode string
	var fExt, fLocal, fCrawl bool
	var fMsgs, fRels []string
	var rateCount, rateWindow *int
	// Key lookup is cross-tenant by nature: the key identifies the tenant.
	err := h.DB.System(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			SELECT k.id, p.org_id, p.id, p.seq, p.scrub_defaults, p.scrub_ip, p.sensitive_fields, p.safe_fields,
			       p.filter_browser_extensions, p.filter_localhost, p.filter_web_crawlers, p.filter_error_messages, p.filter_releases,
			       k.rate_limit_count, k.rate_limit_window, p.store_attachments, p.store_replays
			FROM project_keys k JOIN projects p ON p.id = k.project_id
			WHERE k.public_key = $1 AND k.is_active
			  AND NOT EXISTS (SELECT 1 FROM organizations o WHERE o.id = p.org_id AND o.suspended_at IS NOT NULL)`, public,
		).Scan(&k.KeyID, &k.OrgID, &k.ProjectID, &k.ProjectSeq, &k.Scrub.Defaults, &ipMode, &k.Scrub.SensitiveFields, &k.Scrub.SafeFields,
			&fExt, &fLocal, &fCrawl, &fMsgs, &fRels, &rateCount, &rateWindow, &k.StoreAttachments, &k.StoreReplays)
	})
	var result *projectKey
	switch {
	case err == nil:
		k.Scrub.IP = scrub.IPMode(ipMode)
		if f, ferr := NewFilters(fExt, fLocal, fCrawl, fMsgs, fRels); ferr == nil {
			k.Filters = f
		} else {
			h.Log.Warn("ingest: invalid inbound filters, ignoring them", "project", k.ProjectID, "err", ferr)
		}
		if rateCount != nil && rateWindow != nil {
			k.RateCount, k.RateWindow = *rateCount, *rateWindow
		}
		result = &k
	case errors.Is(err, pgx.ErrNoRows):
	default:
		return nil, err
	}
	h.mu.Lock()
	if len(h.cache) > 10_000 {
		h.cache = map[string]cachedKey{}
	}
	h.cache[public] = cachedKey{key: result, expires: time.Now().Add(30 * time.Second)}
	h.mu.Unlock()
	return result, nil
}

// --- body decoding -------------------------------------------------------------

var errTooLarge = errors.New("payload too large")

func statusFor(err error) int {
	if errors.Is(err, errTooLarge) {
		return http.StatusRequestEntityTooLarge
	}
	return http.StatusBadRequest
}

func readBody(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	var rd io.Reader = http.MaxBytesReader(w, r.Body, maxCompressed)
	switch enc := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Encoding"))); enc {
	case "", "identity":
	case "gzip", "x-gzip":
		gz, err := gzip.NewReader(rd)
		if err != nil {
			return nil, fmt.Errorf("invalid gzip body")
		}
		rd = gz
	case "deflate":
		// "deflate" is zlib-wrapped per HTTP; some clients send raw deflate.
		buf, err := io.ReadAll(rd)
		if err != nil {
			return nil, tooLarge(err)
		}
		if zr, err := zlib.NewReader(bytes.NewReader(buf)); err == nil {
			rd = zr
		} else {
			rd = flate.NewReader(bytes.NewReader(buf))
		}
	case "br":
		rd = brotli.NewReader(rd)
	default:
		return nil, fmt.Errorf("unsupported content encoding %q", enc)
	}
	body, err := io.ReadAll(io.LimitReader(rd, maxDecompressed+1))
	if err != nil {
		return nil, tooLarge(err)
	}
	if len(body) > maxDecompressed {
		return nil, errTooLarge
	}
	return body, nil
}

func tooLarge(err error) error {
	var mbe *http.MaxBytesError
	if errors.As(err, &mbe) {
		return errTooLarge
	}
	return fmt.Errorf("could not read body: %v", err)
}

// InvalidateCache forgets cached DSN keys (call after keys change).
func (h *Handler) InvalidateCache() {
	h.mu.Lock()
	h.cache = map[string]cachedKey{}
	h.mu.Unlock()
}

// stat counts items for the Stats page.
func (h *Handler) stat(key *projectKey, category, outcome string, n int) {
	if h.Meter != nil && n > 0 {
		h.Meter.Outcome(key.OrgID, key.ProjectID, category, outcome, n)
	}
}

// clientReport counts what the SDK discarded itself (sampling, its own rate limits, network errors, a full queue).
func (h *Handler) clientReport(key *projectKey, payload []byte) {
	var rep struct {
		Discarded []struct {
			Category string  `json:"category"`
			Quantity float64 `json:"quantity"`
		} `json:"discarded_events"`
	}
	if json.Unmarshal(payload, &rep) != nil {
		return
	}
	for i, d := range rep.Discarded {
		if i >= 50 || d.Quantity <= 0 || d.Quantity > 1e7 {
			continue
		}
		cat := map[string]string{"default": "error", "error": "error", "security": "error", "transaction": "transaction", "span": "span",
			"log_item": "log", "session": "session", "replay": "replay", "profile": "profile", "profile_chunk": "profile",
			"attachment": "attachment", "metric_bucket": "metric", "statsd": "metric", "user_report_v2": "feedback", "feedback": "feedback",
			"monitor": "check_in"}[d.Category]
		h.stat(key, cat, "client_discarded", int(d.Quantity))
	}
}
