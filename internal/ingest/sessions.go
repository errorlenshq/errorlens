package ingest

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/errorlenshq/errorlens/internal/db"
	"github.com/errorlenshq/errorlens/internal/jsonsafe"
	"github.com/errorlenshq/errorlens/internal/metrics"
)

// Release health. SDKs send two kinds of envelope items:
//
//   - "session": one app run or page load, sent when it starts (init: true) and again when it errors,
//     crashes or ends: {"sid", "did", "init", "started", "status", "errors", "attrs": {"release", "environment"}}
//   - "sessions": pre-counted sessions from servers, one row per started minute:
//     {"aggregates": [{"started", "did", "exited", "errored", "abnormal", "crashed"}], "attrs": {...}}
//
// Both are added to hourly totals per release and environment. Updates of one session are counted once,
// however often the SDK sends them.

const (
	maxSessionItems   = 100 // per envelope
	maxSessionAggRows = 100 // per "sessions" item
	maxSessionAggN    = 1_000_000
	sessionMaxAge     = 30 * 24 * time.Hour
)

type sessionAttrs struct {
	Release     string `json:"release"`
	Environment string `json:"environment"`
}

type sessionUpdate struct {
	SID     string       `json:"sid"`
	DID     string       `json:"did"`
	Init    bool         `json:"init"`
	Started string       `json:"started"`
	Status  string       `json:"status"`
	Errors  int64        `json:"errors"`
	Attrs   sessionAttrs `json:"attrs"`
}

type sessionAggregates struct {
	Aggregates []struct {
		Started  string `json:"started"`
		DID      string `json:"did"`
		Exited   int64  `json:"exited"`
		Errored  int64  `json:"errored"`
		Abnormal int64  `json:"abnormal"`
		Crashed  int64  `json:"crashed"`
	} `json:"aggregates"`
	Attrs sessionAttrs `json:"attrs"`
}

// sessionCounts is what one session item adds to an hour's totals.
type sessionCounts struct {
	release, environment string
	hour                 time.Time
	started, errored     int64
	crashed, abnormal    int64
	did                  string
	userCrashed          bool
	sid                  string // individual sessions only
	init                 bool
	status               string
	hasErrors            bool
}

// cleanAttrs returns the release and environment, or ok=false without a release (sessions are only
// useful per release).
func cleanAttrs(a sessionAttrs) (string, string, bool) {
	release := strings.TrimSpace(a.Release)
	if release == "" || strings.ContainsAny(release, "\n\r\t") || release == "." || release == ".." {
		return "", "", false
	}
	env := strings.TrimSpace(a.Environment)
	if env == "" || strings.ContainsAny(env, "\n\r\t") {
		env = "production"
	}
	return clipRunes(release, 250), clipRunes(env, 64), true
}

// sessionHour parses a start time and returns its hour, or ok=false for times too old or in the future.
func sessionHour(s string, now time.Time) (time.Time, bool) {
	t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(s))
	if err != nil {
		t = now // a missing or unreadable time: count it now rather than lose it
	}
	t = t.UTC()
	if t.Before(now.Add(-sessionMaxAge)) || t.After(now.Add(time.Hour)) {
		return time.Time{}, false
	}
	return t.Truncate(time.Hour), true
}

func parseSession(payload []byte, now time.Time) *sessionCounts {
	var u sessionUpdate
	if len(payload) > 16<<10 || json.Unmarshal(jsonsafe.NoNUL(payload), &u) != nil {
		return nil
	}
	sid := strings.TrimSpace(u.SID)
	if sid == "" || len(sid) > 64 {
		return nil
	}
	release, env, ok := cleanAttrs(u.Attrs)
	if !ok {
		return nil
	}
	hour, ok := sessionHour(u.Started, now)
	if !ok {
		return nil
	}
	switch u.Status {
	case "", "ok", "exited", "errored", "crashed", "abnormal":
	default:
		return nil
	}
	return &sessionCounts{release: release, environment: env, hour: hour, did: clipRunes(u.DID, 128),
		sid: sid, init: u.Init, status: u.Status, hasErrors: u.Errors > 0}
}

func parseSessionAggregates(payload []byte, now time.Time) []sessionCounts {
	var a sessionAggregates
	if len(payload) > 256<<10 || json.Unmarshal(jsonsafe.NoNUL(payload), &a) != nil {
		return nil
	}
	release, env, ok := cleanAttrs(a.Attrs)
	if !ok {
		return nil
	}
	bound := func(n int64) int64 { return min(max(n, 0), maxSessionAggN) }
	var out []sessionCounts
	for i, row := range a.Aggregates {
		if i == maxSessionAggRows {
			break
		}
		hour, ok := sessionHour(row.Started, now)
		if !ok {
			continue
		}
		exited, errored, abnormal, crashed := bound(row.Exited), bound(row.Errored), bound(row.Abnormal), bound(row.Crashed)
		c := sessionCounts{release: release, environment: env, hour: hour, did: clipRunes(row.DID, 128),
			started: exited + errored + abnormal + crashed, errored: errored + abnormal + crashed,
			crashed: crashed, abnormal: abnormal, userCrashed: crashed > 0}
		if c.started > 0 {
			out = append(out, c)
		}
	}
	return out
}

// userHash keeps users apart without storing who they are.
func userHash(project uuid.UUID, did string) []byte {
	h := sha256.New()
	h.Write(project[:])
	h.Write([]byte(did))
	return h.Sum(nil)
}

// saveSessions counts the envelope's sessions in one transaction.
func (h *Handler) saveSessions(ctx context.Context, key *projectKey, items []*sessionCounts) error {
	return h.DB.InScope(ctx, db.Scope{OrgID: key.OrgID}, func(tx pgx.Tx) error {
		releases := map[string]bool{}
		for _, c := range items {
			if c.sid != "" {
				adds, err := applySessionState(ctx, tx, key, c)
				if err != nil {
					return err
				}
				if !adds {
					continue // an update that adds nothing new
				}
			}
			if c.started+c.errored+c.crashed+c.abnormal > 0 {
				if _, err := tx.Exec(ctx, `
					INSERT INTO release_sessions (org_id, project_id, release, environment, hour, started, errored, crashed, abnormal)
					VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
					ON CONFLICT (project_id, release, environment, hour) DO UPDATE SET
						started = release_sessions.started + EXCLUDED.started, errored = release_sessions.errored + EXCLUDED.errored,
						crashed = release_sessions.crashed + EXCLUDED.crashed, abnormal = release_sessions.abnormal + EXCLUDED.abnormal`,
					key.OrgID, key.ProjectID, c.release, c.environment, c.hour, c.started, c.errored, c.crashed, c.abnormal); err != nil {
					return err
				}
			}
			if c.did != "" && (c.started > 0 || c.userCrashed) {
				if _, err := tx.Exec(ctx, `
					INSERT INTO release_users (org_id, project_id, release, environment, user_hash, first_seen, last_seen, crashed)
					VALUES ($1, $2, $3, $4, $5, $6, $6, $7)
					ON CONFLICT (project_id, release, environment, user_hash) DO UPDATE SET
						last_seen = GREATEST(release_users.last_seen, EXCLUDED.last_seen),
						crashed = release_users.crashed OR EXCLUDED.crashed`,
					key.OrgID, key.ProjectID, c.release, c.environment, userHash(key.ProjectID, c.did), c.hour, c.userCrashed); err != nil {
					return err
				}
			}
			if c.started > 0 && !releases[c.release] {
				releases[c.release] = true
				// a release known only from sessions still shows up; its first event is set by events
				if _, err := tx.Exec(ctx, `INSERT INTO releases (org_id, project_id, version) VALUES ($1, $2, $3)
					ON CONFLICT (project_id, version) DO NOTHING`, key.OrgID, key.ProjectID, c.release); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// applySessionState turns one update of an individual session into the counts it adds, using what was
// already counted for that session. It reports false when the update adds nothing.
func applySessionState(ctx context.Context, tx pgx.Tx, key *projectKey, c *sessionCounts) (bool, error) {
	var isNew bool
	if err := tx.QueryRow(ctx, `INSERT INTO release_session_state (org_id, project_id, sid) VALUES ($1, $2, $3)
		ON CONFLICT (project_id, sid) DO NOTHING RETURNING true`, key.OrgID, key.ProjectID, c.sid).Scan(&isNew); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}
	var wasErrored, ended bool
	if err := tx.QueryRow(ctx, `SELECT errored, ended FROM release_session_state WHERE project_id = $1 AND sid = $2 FOR UPDATE`,
		key.ProjectID, c.sid).Scan(&wasErrored, &ended); err != nil {
		return false, err
	}
	if ended {
		return false, nil // a session counts once it has ended; later copies are retries
	}
	errored := c.hasErrors || c.status == "errored" || c.status == "crashed" || c.status == "abnormal"
	nowEnded := c.status == "exited" || c.status == "crashed" || c.status == "abnormal"
	if isNew {
		c.started = 1
	}
	if errored && !wasErrored {
		c.errored = 1
	}
	if nowEnded {
		switch c.status {
		case "crashed":
			c.crashed, c.userCrashed = 1, true
		case "abnormal":
			c.abnormal = 1
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE release_session_state SET errored = errored OR $3, ended = ended OR $4, updated_at = now()
		WHERE project_id = $1 AND sid = $2`, key.ProjectID, c.sid, errored, nowEnded); err != nil {
		return false, err
	}
	return c.started+c.errored+c.crashed+c.abnormal > 0, nil
}

// countSessions records the metric for accepted session items.
func countSessions(n int) {
	if n > 0 {
		metrics.IngestItems.WithLabelValues("session", "accepted").Add(float64(n))
	}
}
