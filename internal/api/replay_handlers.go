package api

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/errorlenshq/errorlens/internal/audit"
)

// Session replays: the list, one replay's details, and its recording (rrweb events) for the player.

// Replay is one recorded session.
type Replay struct {
	ID          string    `json:"id"`
	Project     string    `json:"project"`
	StartedAt   time.Time `json:"startedAt"`
	FinishedAt  time.Time `json:"finishedAt"`
	DurationMs  int64     `json:"durationMs"`
	Segments    int       `json:"segments"`
	Bytes       int64     `json:"bytes"`
	URLs        []string  `json:"urls"`
	ErrorIDs    []string  `json:"errorIds"`
	TraceIDs    []string  `json:"traceIds"`
	Release     string    `json:"release"`
	Environment string    `json:"environment"`
	UserID      string    `json:"userId"`
	UserEmail   string    `json:"userEmail"`
	UserIP      string    `json:"userIp"`
	Browser     string    `json:"browser"`
	OS          string    `json:"os"`
	Device      string    `json:"device"`
	Type        string    `json:"type"`
}

const replayColumns = `r.id, p.slug, r.started_at, r.finished_at, r.segments, r.bytes, r.urls, r.error_ids, r.trace_ids, r.release,
	r.environment, r.user_id, r.user_email, r.user_ip, r.browser, r.os, r.device, r.replay_type`

func scanReplay(row pgx.Row) (Replay, error) {
	var x Replay
	var id uuid.UUID
	err := row.Scan(&id, &x.Project, &x.StartedAt, &x.FinishedAt, &x.Segments, &x.Bytes, &x.URLs, &x.ErrorIDs, &x.TraceIDs, &x.Release,
		&x.Environment, &x.UserID, &x.UserEmail, &x.UserIP, &x.Browser, &x.OS, &x.Device, &x.Type)
	x.ID = strings.ReplaceAll(id.String(), "-", "")
	x.DurationMs = x.FinishedAt.Sub(x.StartedAt).Milliseconds()
	return x, err
}

// listReplays: GET /organizations/{org}/replays?project=slug &query=text (url, user) &errors=1 &period=7d &offset=N
func (s *Server) listReplays(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	days := map[string]int{"24h": 1, "7d": 7, "14d": 14, "30d": 30, "90d": 90}[q.Get("period")]
	if days == 0 {
		days = 7
	}
	query := strings.TrimSpace(q.Get("query"))
	offset, _ := strconv.Atoi(q.Get("offset"))
	if len(query) > 200 || offset < 0 || offset > 10000 {
		writeError(w, http.StatusBadRequest, "invalid filter")
		return
	}
	like := "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(query) + "%"
	out := []Replay{}
	err := s.db.InScope(r.Context(), scope(r), func(tx pgx.Tx) error {
		rows, err := tx.Query(r.Context(), `SELECT `+replayColumns+` FROM replays r JOIN projects p ON p.id = r.project_id
			WHERE r.started_at >= now() - make_interval(days => $1) AND ($2 = '' OR p.slug = $2)
			  AND ($3 = '' OR r.user_email ILIKE $4 OR r.user_id ILIKE $4 OR array_to_string(r.urls, ' ') ILIKE $4)
			  AND (NOT $5 OR cardinality(r.error_ids) > 0) AND r.segments > 0
			ORDER BY r.started_at DESC LIMIT 50 OFFSET $6`, days, q.Get("project"), query, like, q.Get("errors") == "1", offset)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			x, err := scanReplay(rows)
			if err != nil {
				return err
			}
			out = append(out, x)
		}
		return rows.Err()
	})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// getReplay: GET /organizations/{org}/replays/{replayID}
func (s *Server) getReplay(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "replayID"))
	if err != nil {
		writeError(w, http.StatusNotFound, "replay not found")
		return
	}
	var x Replay
	err = s.db.InScope(r.Context(), scope(r), func(tx pgx.Tx) error {
		x, err = scanReplay(tx.QueryRow(r.Context(), `SELECT `+replayColumns+` FROM replays r JOIN projects p ON p.id = r.project_id WHERE r.id = $1`, id))
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "replay not found")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, x)
}

const maxRecordingBytes = 200 << 20 // decompressed, for one replay

// replayRecording: GET /organizations/{org}/replays/{replayID}/recording — every segment's rrweb events in
// order, as one JSON array. Viewing a recording is audited.
func (s *Server) replayRecording(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "replayID"))
	if err != nil {
		writeError(w, http.StatusNotFound, "replay not found")
		return
	}
	ctx := r.Context()
	var out bytes.Buffer
	out.WriteByte('[')
	first := true
	err = s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT segment_id, sealed, data FROM replay_segments WHERE replay_id = $1 ORDER BY segment_id`, id)
		if err != nil {
			return err
		}
		defer rows.Close()
		found := false
		budget := int64(maxRecordingBytes)
		for rows.Next() {
			found = true
			var seg int
			var sealed bool
			var data []byte
			if err := rows.Scan(&seg, &sealed, &data); err != nil {
				return err
			}
			if sealed {
				if s.keyring == nil {
					return errors.New("replay is encrypted but ERRORLENS_ENCRYPTION_KEY is not set")
				}
				aad := append(id[:], byte(seg>>8), byte(seg))
				if data, err = s.keyring.Open(ctx, orgFrom(ctx).ID, data, aad); err != nil {
					return err
				}
			}
			events, n, ok := decodeSegment(data, budget)
			if !ok {
				continue // a corrupt or oversized segment is skipped, the rest still plays
			}
			budget -= n
			for _, ev := range events {
				if !first {
					out.WriteByte(',')
				}
				first = false
				out.Write(ev)
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if !found {
			return pgx.ErrNoRows
		}
		rows.Close()
		return audit.Record(ctx, tx, audit.Entry{OrgID: orgFrom(ctx).ID, ActorID: userFrom(ctx).ID, Action: "replay.view",
			Target: id.String(), IP: clientIP(r)})
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "replay not found")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out.WriteByte(']')
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", "private, no-store")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	_, _ = w.Write(out.Bytes())
}

// decodeSegment reads a segment (zlib, gzip or plain JSON) into its events, reading at most budget bytes.
func decodeSegment(data []byte, budget int64) ([]json.RawMessage, int64, bool) {
	var rd io.Reader = bytes.NewReader(data)
	switch {
	case len(data) > 2 && data[0] == 0x1f && data[1] == 0x8b:
		g, err := gzip.NewReader(rd)
		if err != nil {
			return nil, 0, false
		}
		rd = g
	case len(data) > 2 && data[0] == 0x78:
		z, err := zlib.NewReader(rd)
		if err != nil {
			return nil, 0, false
		}
		rd = z
	}
	raw, err := io.ReadAll(io.LimitReader(rd, budget+1))
	if err != nil || int64(len(raw)) > budget {
		return nil, 0, false
	}
	var events []json.RawMessage
	if json.Unmarshal(raw, &events) != nil {
		return nil, 0, false
	}
	return events, int64(len(raw)), true
}

// ReplayError is an error that happened during a replay.
type ReplayError struct {
	EventID   string    `json:"eventId"`
	IssueID   int64     `json:"issueId"`
	Title     string    `json:"title"`
	Level     string    `json:"level"`
	Timestamp time.Time `json:"timestamp"`
}

// replayErrors: GET /organizations/{org}/replays/{replayID}/errors — the replay's errors with their issues.
func (s *Server) replayErrors(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "replayID"))
	if err != nil {
		writeError(w, http.StatusNotFound, "replay not found")
		return
	}
	out := []ReplayError{}
	err = s.db.InScope(r.Context(), scope(r), func(tx pgx.Tx) error {
		rows, err := tx.Query(r.Context(), `
			SELECT e.id, e.issue_id, e.title, e.level, e.timestamp
			FROM replays x JOIN events e ON e.project_id = x.project_id
			  AND e.id = ANY (SELECT u::uuid FROM unnest(x.error_ids) u)
			  AND e.received_at >= x.started_at - interval '1 hour'
			WHERE x.id = $1 ORDER BY e.timestamp LIMIT 200`, id)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var e ReplayError
			var eid uuid.UUID
			if err := rows.Scan(&eid, &e.IssueID, &e.Title, &e.Level, &e.Timestamp); err != nil {
				return err
			}
			e.EventID = strings.ReplaceAll(eid.String(), "-", "")
			out = append(out, e)
		}
		return rows.Err()
	})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}
