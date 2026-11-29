package process

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/errorlenshq/errorlens/internal/crypto"
	"github.com/errorlenshq/errorlens/internal/db"
	"github.com/errorlenshq/errorlens/internal/queue"
	"github.com/errorlenshq/errorlens/internal/sourcemap"
)

const processSQL = `
	WITH dup AS (
		SELECT 1 FROM events
		WHERE project_id = $2 AND id = $3 AND received_at > $4::timestamptz - interval '24 hours'
		LIMIT 1
	), ins AS (
		INSERT INTO issues (org_id, project_id, hash, title, culprit, level, platform,
		                    first_seen, last_seen, first_release, last_release)
		SELECT $1, $2, $5, $6, $7, $8, $9, $10, $10, $11, $11
		WHERE NOT EXISTS (SELECT 1 FROM dup)
		ON CONFLICT (project_id, hash) DO NOTHING
		RETURNING id, true AS inserted, false AS regressed
	), reg AS (
		UPDATE issues SET
			status       = 'unresolved',
			regressed_at = now(),
			resolved_at  = NULL,
			times_seen   = times_seen + 1,
			last_seen    = GREATEST(last_seen, $10),
			first_seen   = LEAST(first_seen, $10),
			title        = $6,
			culprit      = $7,
			level        = $8,
			last_release = CASE WHEN $11 <> '' THEN $11 ELSE last_release END
		WHERE project_id = $2 AND hash = $5 AND status = 'resolved'
		  AND NOT EXISTS (SELECT 1 FROM dup) AND NOT EXISTS (SELECT 1 FROM ins)
		RETURNING id, false AS inserted, true AS regressed
	), cur AS (
		SELECT id, false AS inserted, false AS regressed FROM issues
		WHERE project_id = $2 AND hash = $5
		  AND NOT EXISTS (SELECT 1 FROM dup) AND NOT EXISTS (SELECT 1 FROM ins) AND NOT EXISTS (SELECT 1 FROM reg)
	), up AS (
		SELECT * FROM ins UNION ALL SELECT * FROM reg UNION ALL SELECT * FROM cur
	), ev AS (
		INSERT INTO events (id, org_id, project_id, issue_id, received_at, timestamp, level, title,
		                    release, environment, platform, tags, scrubbed, payload, payload_ct)
		SELECT $3, $1, $2, up.id, $4, $10, $8, $6, $11, $12, $9, $13, $14, $15, $16 FROM up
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
	), pend AS (
		INSERT INTO issue_pending (issue_id, org_id, seen_at, title, culprit, level, release)
		SELECT up.id, $1, $10, $6, $7, $8, $11 FROM up WHERE NOT up.inserted AND NOT up.regressed
	)
	SELECT id, inserted, regressed, false FROM up
	UNION ALL
	SELECT 0, false, false, true FROM dup`

// FlushPending folds the buffered per-issue counters (issue_pending) into issues and reports how many
// issues it updated. Several workers may run it at once: each buffered row is deleted, and so counted,
// by exactly one of them.
func FlushPending(ctx context.Context, d *db.DB) (int64, error) {
	var n int64
	err := d.System(ctx, func(tx pgx.Tx) error {
		// Only committed rows are visible, so the flush never waits on an event still being processed: its
		// row is folded in by the next flush.
		tag, err := tx.Exec(ctx, `
			WITH f AS (DELETE FROM issue_pending RETURNING *),
			agg AS (
				SELECT issue_id, count(*) AS n, min(seen_at) AS first_seen, max(seen_at) AS last_seen
				FROM f GROUP BY issue_id
			), latest AS (
				SELECT DISTINCT ON (issue_id) issue_id, title, culprit, level FROM f ORDER BY issue_id, seen_at DESC
			), rel AS (
				SELECT DISTINCT ON (issue_id) issue_id, release FROM f WHERE release <> '' ORDER BY issue_id, seen_at DESC
			)
			UPDATE issues i SET
				times_seen   = i.times_seen + agg.n,
				first_seen   = LEAST(i.first_seen, agg.first_seen),
				last_seen    = GREATEST(i.last_seen, agg.last_seen),
				title        = latest.title,
				culprit      = latest.culprit,
				level        = latest.level,
				last_release = COALESCE(rel.release, i.last_release)
			FROM agg JOIN latest USING (issue_id) LEFT JOIN rel USING (issue_id)
			WHERE i.id = agg.issue_id`)
		n = tag.RowsAffected()
		return err
	})
	return n, err
}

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
			).Scan(&out.IssueID, &out.New, &out.Regressed, &dup)
			if errors.Is(err, pgx.ErrNoRows) && attempt < 3 {
				continue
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
