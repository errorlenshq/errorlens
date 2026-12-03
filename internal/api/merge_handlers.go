package api

import (
	"context"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Merging folds several issues of one project into the one with the most events. The others stay as
// "merged" rows: their fingerprint keeps routing new events to the merged issue (see process.processSQL),
// and they can be split out again (unmerge) because every event records its fingerprint.

const maxMerge = 100

type mergedIssue struct {
	ID        int64     `json:"id"`
	Title     string    `json:"title"`
	Culprit   string    `json:"culprit"`
	TimesSeen int64     `json:"count"` // its events when it was merged
	LastSeen  time.Time `json:"lastSeen"`
}

// mergeIssues: POST /issues/merge {"ids": [...]}.
func (s *Server) mergeIssues(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs []int64 `json:"ids"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	ids := uniqueIDs(req.IDs)
	if len(ids) < 2 || len(ids) > maxMerge {
		writeError(w, http.StatusBadRequest, "ids: 2 to 100 issues to merge")
		return
	}
	ctx := r.Context()
	org, me := orgFrom(ctx).ID, userFrom(ctx).ID
	var target int64
	err := s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		var err error
		target, err = mergeInto(ctx, tx, org, me, ids)
		return err
	})
	if err != nil {
		s.finish(w, r, err, nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": target, "merged": len(ids) - 1})
}

func uniqueIDs(ids []int64) []int64 {
	seen := map[int64]bool{}
	var out []int64
	for _, id := range ids {
		if id > 0 && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

func mergeInto(ctx context.Context, tx pgx.Tx, org, me uuid.UUID, ids []int64) (int64, error) {
	// lock them all, busiest first: that one is kept
	rows, err := tx.Query(ctx, `SELECT id, project_id, title FROM issues
		WHERE id = ANY($1) AND status <> 'merged' ORDER BY times_seen DESC, id FOR UPDATE`, ids)
	if err != nil {
		return 0, err
	}
	type row struct {
		ID      int64
		Project uuid.UUID
		Title   string
	}
	found, err := pgx.CollectRows(rows, pgx.RowToStructByPos[row])
	if err != nil {
		return 0, err
	}
	if len(found) != len(ids) {
		return 0, &httpError{http.StatusNotFound, "some of these issues don't exist or are already merged"}
	}
	target := found[0].ID
	var sources []int64
	var merged []map[string]any
	for _, f := range found[1:] {
		if f.Project != found[0].Project {
			return 0, &httpError{http.StatusBadRequest, "only issues of the same project can be merged"}
		}
		sources = append(sources, f.ID)
		merged = append(merged, map[string]any{"id": f.ID, "title": f.Title})
	}

	for _, q := range []string{
		// buffered counters and events follow the issue they now belong to
		`UPDATE issue_pending SET issue_id = $1 WHERE issue_id = ANY($2)`,
		`UPDATE events SET issue_id = $1 WHERE issue_id = ANY($2)`,
		`INSERT INTO issue_counts (org_id, project_id, issue_id, bucket, count)
			SELECT org_id, project_id, $1, bucket, sum(count) FROM issue_counts WHERE issue_id = ANY($2) GROUP BY org_id, project_id, bucket
			ON CONFLICT (issue_id, bucket) DO UPDATE SET count = issue_counts.count + EXCLUDED.count`,
		`DELETE FROM issue_counts WHERE issue_id = ANY($2) AND issue_id <> $1`,
		`INSERT INTO issue_environments (org_id, issue_id, environment)
			SELECT org_id, $1, environment FROM issue_environments WHERE issue_id = ANY($2) ON CONFLICT DO NOTHING`,
		`INSERT INTO issue_releases (org_id, issue_id, release)
			SELECT org_id, $1, release FROM issue_releases WHERE issue_id = ANY($2) ON CONFLICT DO NOTHING`,
		`INSERT INTO issue_users (org_id, issue_id, user_key)
			SELECT org_id, $1, user_key FROM issue_users WHERE issue_id = ANY($2) ON CONFLICT DO NOTHING`,
		// totals; the first release is the one of whichever issue started first
		`UPDATE issues t SET
			times_seen    = t.times_seen + s.n,
			first_seen    = LEAST(t.first_seen, s.first_seen),
			last_seen     = GREATEST(t.last_seen, s.last_seen),
			first_release = CASE WHEN s.first_seen < t.first_seen AND s.first_release <> '' THEN s.first_release ELSE t.first_release END,
			user_count    = (SELECT count(*) FROM issue_users u WHERE u.issue_id = t.id)
		FROM (SELECT sum(times_seen) AS n, min(first_seen) AS first_seen, max(last_seen) AS last_seen,
		             (array_agg(first_release ORDER BY first_seen))[1] AS first_release
		      FROM issues WHERE id = ANY($2)) s
		WHERE t.id = $1`,
		// issues merged into these earlier now point at the target directly: routing follows one hop
		`UPDATE issues SET merged_into = $1 WHERE merged_into = ANY($2)`,
		`UPDATE issues SET status = 'merged', merged_into = $1, ignore_until = NULL, ignore_until_times_seen = NULL,
			ignore_until_escalating = false WHERE id = ANY($2)`,
		// their comments and history come along
		`UPDATE issue_activity SET issue_id = $1 WHERE issue_id = ANY($2)`,
	} {
		if _, err := tx.Exec(ctx, q, target, sources); err != nil {
			return 0, err
		}
	}
	return target, recordActivity(ctx, tx, org, target, "merged", &me, map[string]any{"count": len(sources), "issues": merged})
}

// listMergedIssues: GET /issues/{id}/merged, the issues merged into this one.
func (s *Server) listMergedIssues(w http.ResponseWriter, r *http.Request) {
	id, ok := issueID(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	out := []mergedIssue{}
	err := s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, title, culprit, times_seen, last_seen FROM issues
			WHERE merged_into = $1 ORDER BY times_seen DESC, id LIMIT 200`, id)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, pgx.RowToStructByPos[mergedIssue])
		return err
	})
	s.finish(w, r, err, out)
}

// unmergeIssue: POST /issues/{id}/unmerge {"issue": mergedID} splits a merged issue back out, with the
// events that carry its fingerprint.
func (s *Server) unmergeIssue(w http.ResponseWriter, r *http.Request) {
	id, ok := issueID(w, r)
	if !ok {
		return
	}
	var req struct {
		Issue int64 `json:"issue"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	ctx := r.Context()
	org, me := orgFrom(ctx).ID, userFrom(ctx).ID
	var moved int64
	err := s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		var hash, title string
		var project uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT m.hash, m.title, m.project_id FROM issues t JOIN issues m ON m.merged_into = t.id
			WHERE t.id = $1 AND m.id = $2 ORDER BY t.id FOR UPDATE`, id, req.Issue).Scan(&hash, &title, &project); err != nil {
			return err
		}
		var first, last *time.Time
		var users int64
		if err := tx.QueryRow(ctx, `
			WITH moved AS (
				UPDATE events SET issue_id = $2 WHERE issue_id = $1 AND fingerprint = $3
				RETURNING received_at, timestamp, environment, release, user_key
			), cnt AS (
				SELECT date_trunc('hour', received_at) AS bucket, count(*) AS n FROM moved GROUP BY 1
			), sub AS (
				UPDATE issue_counts c SET count = c.count - cnt.n FROM cnt WHERE c.issue_id = $1 AND c.bucket = cnt.bucket
			), add AS (
				INSERT INTO issue_counts (org_id, project_id, issue_id, bucket, count)
				SELECT $4, $5, $2, bucket, n FROM cnt
				ON CONFLICT (issue_id, bucket) DO UPDATE SET count = issue_counts.count + EXCLUDED.count
			), env AS (
				INSERT INTO issue_environments (org_id, issue_id, environment)
				SELECT DISTINCT $4::uuid, $2::bigint, environment FROM moved WHERE environment <> '' ON CONFLICT DO NOTHING
			), rel AS (
				INSERT INTO issue_releases (org_id, issue_id, release)
				SELECT DISTINCT $4::uuid, $2::bigint, release FROM moved WHERE release <> '' ON CONFLICT DO NOTHING
			), usr AS (
				INSERT INTO issue_users (org_id, issue_id, user_key)
				SELECT DISTINCT $4::uuid, $2::bigint, user_key FROM moved WHERE COALESCE(user_key, '') <> '' ON CONFLICT DO NOTHING
			)
			SELECT count(*), min(timestamp), max(timestamp), count(DISTINCT user_key) FROM moved`,
			id, req.Issue, hash, org, project).Scan(&moved, &first, &last, &users); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE issues SET status = 'unresolved', merged_into = NULL, times_seen = $2,
			first_seen = COALESCE($3, first_seen), last_seen = COALESCE($4, last_seen), user_count = $5 WHERE id = $1`,
			req.Issue, moved, first, last, users); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE issues SET times_seen = GREATEST(times_seen - $2, 0) WHERE id = $1`, id, moved); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM issue_counts WHERE issue_id = $1 AND count <= 0`, id); err != nil {
			return err
		}
		if err := recordActivity(ctx, tx, org, id, "unmerged", &me, map[string]any{"issue": req.Issue, "title": title, "events": moved}); err != nil {
			return err
		}
		return recordActivity(ctx, tx, org, req.Issue, "unmerged", &me, map[string]any{"from": id, "events": moved})
	})
	if err != nil {
		s.finish(w, r, err, nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": req.Issue, "events": moved})
}

type similarIssue struct {
	ID        int64     `json:"id"`
	Title     string    `json:"title"`
	Culprit   string    `json:"culprit"`
	Status    string    `json:"status"`
	TimesSeen int64     `json:"count"`
	LastSeen  time.Time `json:"lastSeen"`
	Reasons   []string  `json:"reasons"` // "stack", "location", "type"
}

// listSimilarIssues: GET /issues/{id}/similar, other issues of the project that went through the same code
// (stack shape), were raised in the same place (culprit) or have the same error type, best matches first.
// Candidates to merge.
func (s *Server) listSimilarIssues(w http.ResponseWriter, r *http.Request) {
	id, ok := issueID(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	out := []similarIssue{}
	err := s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			WITH me AS (
				SELECT id, project_id, stack_shape, culprit, split_part(title, ':', 1) AS type, category FROM issues WHERE id = $1
			), cand AS (
				SELECT i.id, i.title, i.culprit, i.status, i.times_seen, i.last_seen, me.category,
					(me.stack_shape <> '' AND i.stack_shape = me.stack_shape) AS stack,
					(me.culprit <> '' AND i.culprit = me.culprit) AS location,
					(me.type <> '' AND strpos(i.title, ':') > 0 AND split_part(i.title, ':', 1) = me.type) AS type
				FROM me JOIN LATERAL (
					-- the project's most recent issues: bounded work on projects with very many issues
					SELECT * FROM issues i WHERE i.project_id = me.project_id AND i.id <> me.id AND i.status <> 'merged'
					  AND i.category = me.category -- an error is never "like" a slow query
					ORDER BY i.last_seen DESC LIMIT 5000
				) i ON true
			)
			SELECT id, title, culprit, status, times_seen, last_seen,
				array_remove(ARRAY[CASE WHEN stack THEN 'stack' END, CASE WHEN location THEN 'location' END,
				                   CASE WHEN type THEN 'type' END], NULL)
			-- performance problems are alike only when they're the same kind in the same transaction
			FROM cand WHERE (category = 'error' AND (stack OR location OR type)) OR (category = 'performance' AND location AND type)
			ORDER BY stack::int * 4 + location::int * 2 + type::int DESC, last_seen DESC
			LIMIT 10`, id)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, pgx.RowToStructByPos[similarIssue])
		return err
	})
	s.finish(w, r, err, out)
}
