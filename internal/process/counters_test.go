package process_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/errorlenshq/errorlens/internal/db"
	"github.com/errorlenshq/errorlens/internal/process"
	"github.com/errorlenshq/errorlens/internal/testutil"
)

func seedProject(t *testing.T, d *db.DB) (org, project uuid.UUID) {
	t.Helper()
	org, project = uuid.New(), uuid.New()
	err := d.InScope(context.Background(), db.Scope{OrgID: org}, func(tx pgx.Tx) error {
		if _, err := tx.Exec(context.Background(), `INSERT INTO organizations (id, name, slug) VALUES ($1, 'Acme', $2)`, org, testutil.Slug("acme")); err != nil {
			return err
		}
		_, err := tx.Exec(context.Background(), `INSERT INTO projects (id, org_id, name, slug) VALUES ($1, $2, 'API', 'api')`, project, org)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return org, project
}

type issueRow struct {
	timesSeen int64
	status    string
	level     string
	release   string
	pending   int64
}

func readIssue(t *testing.T, d *db.DB, id int64) issueRow {
	t.Helper()
	var r issueRow
	err := d.System(context.Background(), func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `
			SELECT i.times_seen, i.status, i.level, i.last_release,
			       (SELECT count(*) FROM issue_pending q WHERE q.issue_id = i.id)
			FROM issues i WHERE i.id = $1`, id,
		).Scan(&r.timesSeen, &r.status, &r.level, &r.release, &r.pending)
	})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// Events for an existing issue go to the counter buffer, not the issue row; a flush folds them in.
func TestIssueCountersAreBufferedAndFlushed(t *testing.T) {
	d := testutil.NewDB(t)
	ctx := context.Background()
	org, project := seedProject(t, d)
	p := &process.Processor{DB: d}
	send := func(level, release string) process.Outcome {
		out, err := p.Process(ctx, &process.Job{OrgID: org, ProjectID: project, ReceivedAt: time.Now(),
			Event: map[string]any{"message": "disk full on /var", "level": level, "release": release}})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}

	first := send("error", "1.0")
	if !first.New {
		t.Fatal("first event should create the issue")
	}
	for i := 0; i < 4; i++ {
		if out := send("error", "1.0"); out.New || out.IssueID != first.IssueID {
			t.Fatalf("event %d: %+v", i, out)
		}
	}
	send("warning", "1.1")
	if r := readIssue(t, d, first.IssueID); r.timesSeen != 1 || r.pending != 5 {
		t.Fatalf("before flush: %+v", r)
	}
	if n, err := process.FlushPending(ctx, d); err != nil || n != 1 {
		t.Fatalf("flush = %d, %v", n, err)
	}
	r := readIssue(t, d, first.IssueID)
	if r.timesSeen != 6 || r.pending != 0 || r.level != "warning" || r.release != "1.1" {
		t.Fatalf("after flush: %+v", r)
	}

	// Reopening a resolved issue updates it directly (and alerts as a regression).
	if err := d.System(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE issues SET status = 'resolved', resolved_at = now() WHERE id = $1`, first.IssueID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if out := send("error", ""); !out.Regressed {
		t.Fatalf("expected a regression: %+v", out)
	}
	if r := readIssue(t, d, first.IssueID); r.status != "unresolved" || r.timesSeen != 7 || r.pending != 0 || r.release != "1.1" {
		t.Fatalf("after regression: %+v", r)
	}
	// A duplicate (SDK retry of the same event id) is still detected.
	id := uuid.NewString()
	job := func() *process.Job {
		return &process.Job{OrgID: org, ProjectID: project, ReceivedAt: time.Now(),
			Event: map[string]any{"event_id": id, "message": "disk full on /var"}}
	}
	if out, err := p.Process(ctx, job()); err != nil || out.Duplicate {
		t.Fatalf("first copy: %+v %v", out, err)
	}
	if out, err := p.Process(ctx, job()); err != nil || !out.Duplicate {
		t.Fatalf("second copy: %+v %v", out, err)
	}
}

// Many workers hitting a brand-new issue at once, while a flusher runs: one issue, and every event counted.
func TestConcurrentEventsAndFlushLoseNothing(t *testing.T) {
	d := testutil.NewDB(t)
	ctx := context.Background()
	org, project := seedProject(t, d)
	p := &process.Processor{DB: d}

	const workers, each = 12, 25
	stop := make(chan struct{})
	var flushes sync.WaitGroup
	flushes.Add(1)
	go func() {
		defer flushes.Done()
		for {
			select {
			case <-stop:
				return
			default:
				if _, err := process.FlushPending(ctx, d); err != nil {
					t.Error(err)
					return
				}
				time.Sleep(2 * time.Millisecond)
			}
		}
	}()
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < each; i++ {
				_, err := p.Process(ctx, &process.Job{OrgID: org, ProjectID: project, ReceivedAt: time.Now(),
					Event: map[string]any{"message": "connection refused", "event_id": fmt.Sprintf("%08x%024x", w, i)}})
				if err != nil {
					t.Error(err)
					return
				}
			}
		}(w)
	}
	wg.Wait()
	close(stop)
	flushes.Wait()
	if _, err := process.FlushPending(ctx, d); err != nil {
		t.Fatal(err)
	}

	var issues, events, seen int64
	err := d.System(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			SELECT (SELECT count(*) FROM issues WHERE project_id = $1),
			       (SELECT count(*) FROM events WHERE project_id = $1),
			       (SELECT COALESCE(sum(times_seen), 0) FROM issues WHERE project_id = $1)`, project,
		).Scan(&issues, &events, &seen)
	})
	if err != nil {
		t.Fatal(err)
	}
	if issues != 1 || events != workers*each || seen != workers*each {
		t.Fatalf("issues=%d events=%d times_seen=%d, want 1, %d, %d", issues, events, seen, workers*each, workers*each)
	}
}
