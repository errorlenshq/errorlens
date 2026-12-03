package process

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/errorlenshq/errorlens/internal/crypto"
	"github.com/errorlenshq/errorlens/internal/db"
	"github.com/errorlenshq/errorlens/internal/queue"
	"github.com/errorlenshq/errorlens/internal/rules"
	"github.com/errorlenshq/errorlens/internal/sourcemap"
)

const processSQL = `
	WITH dup AS (
		SELECT 1 FROM events
		WHERE project_id = $2 AND id = $3 AND received_at > $4::timestamptz - interval '24 hours'
		LIMIT 1
	), ins AS (
		INSERT INTO issues (org_id, project_id, hash, title, culprit, level, platform,
		                    first_seen, last_seen, first_release, last_release, priority, user_count, stack_shape, category)
		SELECT $1, $2, $5, $6, $7, $8, $9, $10, $10, $11, $11, $17, (COALESCE($18::text, '') <> '')::int, $19, $20
		WHERE NOT EXISTS (SELECT 1 FROM dup)
		ON CONFLICT (project_id, hash) DO NOTHING
		RETURNING id, true AS inserted, false AS regressed
	), tgt AS (
		-- the issue this fingerprint belongs to: itself, or the issue it was merged into
		-- routed: arrived through a merged fingerprint, so it doesn't rename the issue
		SELECT COALESCE(merged_into, id) AS id, merged_into IS NOT NULL AS routed FROM issues WHERE project_id = $2 AND hash = $5
	), reg AS (
		UPDATE issues SET
			status       = 'unresolved',
			regressed_at = now(),
			resolved_at  = NULL,
			times_seen   = times_seen + 1,
			last_seen    = GREATEST(last_seen, $10),
			first_seen   = LEAST(first_seen, $10),
			title        = CASE WHEN (SELECT routed FROM tgt) THEN title ELSE $6 END,
			culprit      = CASE WHEN (SELECT routed FROM tgt) THEN culprit ELSE $7 END,
			level        = CASE WHEN (SELECT routed FROM tgt) THEN level ELSE $8 END,
			last_release = CASE WHEN $11 <> '' THEN $11 ELSE last_release END,
			user_count   = user_count + (COALESCE($18::text, '') <> '' AND NOT EXISTS (
				SELECT 1 FROM issue_users u WHERE u.issue_id = issues.id AND u.user_key = $18::text))::int
		WHERE id = (SELECT id FROM tgt) AND status = 'resolved'
		  AND NOT EXISTS (SELECT 1 FROM dup) AND NOT EXISTS (SELECT 1 FROM ins)
		  -- resolved "in the next release": only an event from a newer release reopens it
		  AND (resolved_in_release IS NULL OR ($11 <> '' AND $11 <> resolved_in_release AND
		       COALESCE((SELECT r.first_event FROM releases r WHERE r.project_id = $2 AND r.version = $11), $4::timestamptz)
		         > (SELECT r.first_event FROM releases r WHERE r.project_id = $2 AND r.version = issues.resolved_in_release)))
		RETURNING id, false AS inserted, true AS regressed
	), regact AS (
		INSERT INTO issue_activity (org_id, issue_id, kind, data)
		SELECT $1, reg.id, 'regression', jsonb_build_object('release', $11::text) FROM reg
	), cur AS (
		SELECT id, false AS inserted, false AS regressed FROM tgt
		WHERE NOT EXISTS (SELECT 1 FROM dup) AND NOT EXISTS (SELECT 1 FROM ins) AND NOT EXISTS (SELECT 1 FROM reg)
	), up AS (
		SELECT * FROM ins UNION ALL SELECT * FROM reg UNION ALL SELECT * FROM cur
	), ev AS (
		INSERT INTO events (id, org_id, project_id, issue_id, received_at, timestamp, level, title,
		                    release, environment, platform, tags, scrubbed, payload, payload_ct, fingerprint, user_key)
		SELECT $3, $1, $2, up.id, $4, $10, $8, $6, $11, $12, $9, $13, $14, $15, $16, $5, $18 FROM up
	), rel AS (
		-- Every event of a release would update the same row and queue behind its lock: skip the
		-- write while the row is already current to the minute.
		INSERT INTO releases (org_id, project_id, version, first_event, last_event)
		SELECT $1, $2, $11, $4, $4 FROM up WHERE $11 <> '' AND NOT EXISTS (
			SELECT 1 FROM releases r WHERE r.project_id = $2 AND r.version = $11
			  AND r.first_event <= $4 AND r.last_event >= $4::timestamptz - interval '1 minute')
		ON CONFLICT (project_id, version) DO UPDATE SET
			first_event = LEAST(COALESCE(releases.first_event, EXCLUDED.first_event), EXCLUDED.first_event),
			last_event  = GREATEST(COALESCE(releases.last_event, EXCLUDED.last_event), EXCLUDED.last_event)
	), cnt AS (
		INSERT INTO issue_counts (org_id, project_id, issue_id, bucket, count)
		SELECT $1, $2, up.id, date_trunc('hour', $4::timestamptz), 1 FROM up
		ON CONFLICT (issue_id, bucket) DO UPDATE SET count = issue_counts.count + 1
	), ienv AS (
		INSERT INTO issue_environments (org_id, issue_id, environment)
		SELECT $1, up.id, $12 FROM up WHERE $12 <> ''
		ON CONFLICT DO NOTHING
	), irel AS (
		INSERT INTO issue_releases (org_id, issue_id, release)
		SELECT $1, up.id, $11 FROM up WHERE $11 <> ''
		ON CONFLICT DO NOTHING
	), iusr AS (
		-- returns a row only when this user is new to the issue
		INSERT INTO issue_users (org_id, issue_id, user_key)
		SELECT $1, up.id, $18 FROM up WHERE COALESCE($18::text, '') <> ''
		ON CONFLICT DO NOTHING
		RETURNING issue_id
	), pend AS (
		INSERT INTO issue_pending (issue_id, org_id, seen_at, title, culprit, level, release, new_user)
		SELECT up.id, $1, $10, COALESCE(m.title, $6), COALESCE(m.culprit, $7), COALESCE(m.level, $8), $11, EXISTS (SELECT 1 FROM iusr)
		FROM up LEFT JOIN issues m ON m.id = up.id AND (SELECT routed FROM tgt)
		WHERE NOT up.inserted AND NOT up.regressed
	)
	SELECT id, inserted, regressed, false FROM up
	UNION ALL
	SELECT 0, false, false, true FROM dup`

// InitialPriority is a new issue's priority: crashes and unhandled errors are high, handled errors medium,
// warnings and below low. People can change it.
func InitialPriority(level string, unhandled bool) string {
	switch {
	case level == "fatal" || (level == "error" && unhandled):
		return "high"
	case level == "error" || level == "":
		return "medium"
	}
	return "low"
}

// Unhandled reports whether any exception in the event says it wasn't handled by the application.
func Unhandled(ev map[string]any) bool {
	exc, _ := ev["exception"].(map[string]any)
	vals, _ := exc["values"].([]any)
	for _, v := range vals {
		e, _ := v.(map[string]any)
		if m, ok := e["mechanism"].(map[string]any); ok {
			if h, ok := m["handled"].(bool); ok && !h {
				return true
			}
		}
	}
	return false
}

// UserKey identifies the user an event affected, for "users affected" counts: a hash of their id, email,
// username or IP address (whichever comes first), never the value itself. nil when there's no user.
func UserKey(ev map[string]any) *string {
	u, _ := ev["user"].(map[string]any)
	for _, k := range []string{"id", "email", "username", "ip_address"} {
		v := u[k]
		var s string
		switch t := v.(type) {
		case string:
			s = t
		case float64:
			s = strconv.FormatFloat(t, 'f', -1, 64)
		}
		if s != "" && s != "[Filtered]" {
			h := sha256.Sum256([]byte(k + ":" + s))
			key := hex.EncodeToString(h[:12])
			return &key
		}
	}
	return nil
}

// FlushPending folds the buffered per-issue counters (issue_pending) into issues and reports how many
// issues it updated. Several workers may run it at once: each buffered row is deleted, and so counted,
// by exactly one of them.
func FlushPending(ctx context.Context, d *db.DB) (int64, error) {
	var n int64
	err := d.System(ctx, func(tx pgx.Tx) error {
		// Only committed rows are visible, so the flush never waits on an event still being processed: its
		// row is folded in by the next flush.
		rows, err := tx.Query(ctx, `
			WITH f AS (DELETE FROM issue_pending RETURNING *),
			agg AS (
				SELECT issue_id, count(*) AS n, count(*) FILTER (WHERE new_user) AS users,
					min(seen_at) AS first_seen, max(seen_at) AS last_seen
				FROM f GROUP BY issue_id
			), latest AS (
				SELECT DISTINCT ON (issue_id) issue_id, title, culprit, level FROM f ORDER BY issue_id, seen_at DESC
			), rel AS (
				SELECT DISTINCT ON (issue_id) issue_id, release FROM f WHERE release <> '' ORDER BY issue_id, seen_at DESC
			)
			UPDATE issues i SET
				times_seen   = i.times_seen + agg.n,
				user_count   = i.user_count + agg.users,
				first_seen   = LEAST(i.first_seen, agg.first_seen),
				last_seen    = GREATEST(i.last_seen, agg.last_seen),
				title        = latest.title,
				culprit      = latest.culprit,
				level        = latest.level,
				last_release = COALESCE(rel.release, i.last_release)
			FROM agg JOIN latest USING (issue_id) LEFT JOIN rel USING (issue_id)
			WHERE i.id = agg.issue_id
			RETURNING i.id`)
		if err != nil {
			return err
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return err
		}
		n = int64(len(ids))
		// Archived issues come back when their condition is met: their time is up (any issue), or, for
		// issues that just got events, they reached their event count or are escalating.
		_, err = tx.Exec(ctx, unarchiveSQL, ids)
		return err
	})
	return n, err
}

const unarchiveSQL = `
	WITH cand AS (
		SELECT i.id, i.org_id, CASE
			WHEN i.ignore_until IS NOT NULL AND i.ignore_until <= now() THEN 'time'
			WHEN i.ignore_until_times_seen IS NOT NULL AND i.times_seen >= i.ignore_until_times_seen THEN 'count'
			ELSE 'escalating' END AS reason
		FROM issues i
		WHERE i.status = 'ignored' AND (
			(i.ignore_until IS NOT NULL AND i.ignore_until <= now())
			OR (i.id = ANY($1) AND i.ignore_until_times_seen IS NOT NULL AND i.times_seen >= i.ignore_until_times_seen)
			-- escalating: events since archiving outpace five times the usual rate (and at least 10)
			OR (i.id = ANY($1) AND i.ignore_until_escalating AND
			    i.times_seen - COALESCE(i.ignored_times_seen, 0) > GREATEST(10,
			      5 * COALESCE(i.ignore_baseline_hourly, 0) * GREATEST(1, extract(epoch FROM now() - i.ignored_at) / 3600))))
		FOR UPDATE
	), back AS (
		UPDATE issues i SET status = 'unresolved', ignore_until = NULL, ignore_until_times_seen = NULL,
			ignore_until_escalating = false, ignore_baseline_hourly = NULL
		FROM cand WHERE i.id = cand.id
		RETURNING cand.id, cand.org_id, cand.reason
	)
	INSERT INTO issue_activity (org_id, issue_id, kind, data)
	SELECT org_id, id, 'unarchived', jsonb_build_object('reason', reason) FROM back`

// RunFlusher calls FlushPending every interval until ctx ends.
func RunFlusher(ctx context.Context, d *db.DB, log *slog.Logger, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if _, err := FlushPending(ctx, d); err != nil && ctx.Err() == nil {
				log.Error("process: flush issue counters", "err", err)
			}
		}
	}
}

// JobKind is the queue job kind for event processing.
const JobKind = "event.process"

// Job is the queue payload produced by ingest. Event is already scrubbed.
type Job struct {
	OrgID      uuid.UUID      `json:"org_id"`
	ProjectID  uuid.UUID      `json:"project_id"`
	ReceivedAt time.Time      `json:"received_at"`
	Scrubbed   int            `json:"scrubbed"`
	Event      map[string]any `json:"event"`
	// Category is "performance" for problems found in transactions; errors leave it empty.
	Category string `json:"category,omitempty"`
}

func (j *Job) category() string {
	if j.Category == "performance" {
		return "performance"
	}
	return "error"
}

// Outcome describes what happened to an event's issue.
type Outcome struct {
	IssueID   int64
	EventID   uuid.UUID
	New       bool // first event of a new issue
	Regressed bool // a resolved issue received a new event
	Duplicate bool // the event id was already stored
}

// Processor stores events and maintains issues.
type Processor struct {
	rules rulesCache // per-project grouping and ownership rules

	DB *db.DB
	// Keyring, when set, encrypts stored event payloads.
	Keyring *crypto.Keyring
	// SourceMaps, when set, maps minified JavaScript frames to original sources.
	SourceMaps *sourcemap.Resolver
	// OnOutcome is called after an event commits (e.g. to trigger alerts).
	OnOutcome func(ctx context.Context, job *Job, ev *Event, out Outcome)
}

// Handle implements queue.Handler.
func (p *Processor) Handle(ctx context.Context, qj queue.Job) error {
	var job Job
	if err := json.Unmarshal(qj.Payload, &job); err != nil {
		return fmt.Errorf("decode job: %w", err) // retried, then parked with last_error
	}
	_, err := p.Process(ctx, &job)
	return err
}

// Process normalizes, groups and stores one event.
func (p *Processor) Process(ctx context.Context, job *Job) (Outcome, error) {
	if p.SourceMaps != nil {
		p.SourceMaps.Apply(ctx, job.OrgID, job.ProjectID, job.Event)
	}
	ev := Normalize(job.Event, job.ReceivedAt)
	pr := p.rulesFor(ctx, job.OrgID, job.ProjectID)
	var rev *rules.Event
	if len(pr.grouping) > 0 || len(pr.ownership) > 0 {
		rev = RulesEvent(ev)
	}
	// the project's grouping rules decide the fingerprint, unless the SDK set its own
	if len(ev.Fingerprint) == 0 && len(pr.grouping) > 0 {
		if fp := pr.grouping.Fingerprint(rev); fp != nil {
			ev.Fingerprint = fp
		}
	}
	hash, _ := Fingerprint(ev)
	out := Outcome{EventID: ev.ID}

	payload, err := json.Marshal(ev.Payload)
	if err != nil {
		return out, err
	}
	var sealed []byte
	if p.Keyring != nil {
		if sealed, err = p.Keyring.Seal(ctx, job.OrgID, payload, ev.ID[:]); err != nil {
			return out, err
		}
		payload = []byte("{}")
	}
	tags, _ := json.Marshal(ev.Tags)

	// One statement per event: skip recent duplicates (SDKs retry), find or create the issue, store the
	// event, and bump the release, the hourly count and the issue's buffered counters (issue_pending, folded
	// into issues by FlushPending). An existing issue's row is not written per event: it has nine indexes,
	// so every write left a dead version behind. Only reopening a resolved issue (rare) updates it directly,
	// counting that event itself.
	//
	// The statement returns one row: the issue, or dup = true. No row means another worker created this
	// issue after our snapshot was taken (ON CONFLICT DO NOTHING skipped it, and the snapshot can't see it
	// yet): run it again, with a new snapshot.
	var dup bool
	err = p.DB.InScope(ctx, db.Scope{OrgID: job.OrgID, AsyncCommit: true}, func(tx pgx.Tx) error {
		for attempt := 0; ; attempt++ {
			err := tx.QueryRow(ctx, processSQL,
				job.OrgID, job.ProjectID, ev.ID, job.ReceivedAt, hash, ev.Title, ev.Culprit, ev.Level, ev.Platform,
				ev.Timestamp, ev.Release, ev.Environment, tags, job.Scrubbed, payload, sealed,
				InitialPriority(ev.Level, Unhandled(job.Event)), UserKey(job.Event), StackShape(ev), job.category(),
			).Scan(&out.IssueID, &out.New, &out.Regressed, &dup)
			if errors.Is(err, pgx.ErrNoRows) && attempt < 3 {
				continue
			}
			if err == nil && out.New && !dup && len(pr.ownership) > 0 {
				if owners, line := pr.ownership.Owners(rev); owners != nil {
					err = assignOwner(ctx, tx, job.OrgID, out.IssueID, owners, line)
				}
			}
			return err
		}
	})
	if err != nil {
		return out, err
	}
	if dup {
		out.Duplicate = true // the duplicate check stopped the insert
		return out, nil
	}
	if p.OnOutcome != nil && !out.Duplicate {
		p.OnOutcome(ctx, job, ev, out)
	}
	return out, nil
}
