package ingest

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/errorlenshq/errorlens/internal/db"
	"github.com/errorlenshq/errorlens/internal/jsonsafe"
	"github.com/errorlenshq/errorlens/internal/metrics"
	"github.com/errorlenshq/errorlens/internal/scrub"
)

const (
	MaxReplaySegmentSize = 10 << 20 // one recording segment, as sent (usually compressed)
	maxReplaySegments    = 1000     // segments of one replay (a 5-second flush makes over an hour)
	maxReplayDuration    = 24 * time.Hour
	maxReplayListItems   = 50 // urls, error ids, trace ids kept per replay
)

// replayEvent is a "replay_event" item: what a segment covers.
type replayEvent struct {
	id                          uuid.UUID
	segment                     int
	start, end                  time.Time
	urls, errorIDs, traceIDs    []string
	release, environment, rtype string
	userID, userEmail, userIP   string
	browser, os, device         string
}

// replaySegment is a "replay_recording" item: rrweb events, possibly zlib-compressed.
type replaySegment struct {
	segment int
	data    []byte
}

func replayTime(v any) time.Time {
	f, ok := v.(float64)
	if !ok || f <= 0 {
		return time.Time{}
	}
	return time.Unix(0, int64(f*1e9)).UTC()
}

func stringList(v any, max, maxLen int, valid func(string) bool) []string {
	list, _ := v.([]any)
	out := []string{}
	for _, x := range list {
		s, ok := x.(string)
		if !ok || s == "" || len(out) >= max {
			continue
		}
		s = clipRunes(s, maxLen)
		if valid == nil || valid(s) {
			out = append(out, s)
		}
	}
	return out
}

func isHexID(s string) bool {
	s = strings.ReplaceAll(s, "-", "")
	if len(s) != 32 {
		return false
	}
	for _, c := range s {
		if !strings.ContainsRune("0123456789abcdefABCDEF", c) {
			return false
		}
	}
	return true
}

func nested(m map[string]any, keys ...string) string {
	var cur any = m
	for _, k := range keys {
		mm, ok := cur.(map[string]any)
		if !ok {
			return ""
		}
		cur = mm[k]
	}
	s, _ := cur.(string)
	return clipRunes(s, 200)
}

func parseReplayEvent(payload []byte, now time.Time) *replayEvent {
	var m map[string]any
	if len(payload) > 1<<20 || json.Unmarshal(jsonsafe.NoNUL(payload), &m) != nil {
		return nil
	}
	id, err := uuid.Parse(nested(m, "replay_id"))
	if err != nil {
		return nil
	}
	ev := &replayEvent{id: id, rtype: "session"}
	if seg, ok := m["segment_id"].(float64); ok && seg >= 0 && seg < maxReplaySegments {
		ev.segment = int(seg)
	}
	ev.end = replayTime(m["timestamp"])
	ev.start = replayTime(m["replay_start_timestamp"])
	if ev.end.IsZero() || ev.end.After(now.Add(time.Hour)) || ev.end.Before(now.Add(-maxReplayDuration)) {
		ev.end = now
	}
	if ev.start.IsZero() || ev.start.After(ev.end) || ev.end.Sub(ev.start) > maxReplayDuration {
		ev.start = ev.end
	}
	ev.urls = stringList(m["urls"], maxReplayListItems, 2000, nil)
	ev.errorIDs = stringList(m["error_ids"], maxReplayListItems, 36, isHexID)
	for i, e := range ev.errorIDs {
		ev.errorIDs[i] = strings.ToLower(strings.ReplaceAll(e, "-", ""))
	}
	ev.traceIDs = stringList(m["trace_ids"], maxReplayListItems, 32, isHexID)
	ev.release, ev.environment = nested(m, "release"), nested(m, "environment")
	if ev.environment == "" {
		ev.environment = "production"
	}
	if t := nested(m, "replay_type"); t == "buffer" {
		ev.rtype = t
	}
	ev.userID, ev.userEmail = nested(m, "user", "id"), nested(m, "user", "email")
	if ip := nested(m, "user", "ip_address"); net.ParseIP(ip) != nil {
		ev.userIP = ip
	}
	ev.browser = strings.TrimSpace(nested(m, "contexts", "browser", "name") + " " + nested(m, "contexts", "browser", "version"))
	ev.os = strings.TrimSpace(nested(m, "contexts", "os", "name") + " " + nested(m, "contexts", "os", "version"))
	ev.device = nested(m, "contexts", "device", "model")
	return ev
}

// parseReplayRecording reads `{"segment_id":N}\n<data>`.
func parseReplayRecording(payload []byte) *replaySegment {
	if len(payload) == 0 || len(payload) > MaxReplaySegmentSize {
		return nil
	}
	nl := bytes.IndexByte(payload, '\n')
	if nl < 0 || nl > 200 {
		return nil
	}
	var h struct {
		SegmentID *int `json:"segment_id"`
	}
	if json.Unmarshal(payload[:nl], &h) != nil || h.SegmentID == nil || *h.SegmentID < 0 || *h.SegmentID >= maxReplaySegments {
		return nil
	}
	data := payload[nl+1:]
	if len(data) == 0 {
		return nil
	}
	return &replaySegment{segment: *h.SegmentID, data: append([]byte(nil), data...)}
}

// saveReplay stores a replay's metadata and recording segments. A recording needs its replay_event
// (in the same envelope) to know which replay it belongs to.
func (h *Handler) saveReplay(ctx context.Context, key *projectKey, ev *replayEvent, segs []*replaySegment) error {
	if ev == nil {
		return nil
	}
	sc := scrub.New(key.Scrub)
	if key.Scrub.IP == scrub.IPDrop {
		ev.userIP = ""
	} else if key.Scrub.IP == scrub.IPTruncate && ev.userIP != "" {
		ev.userIP = scrub.TruncateIP(ev.userIP)
	}
	for i, u := range ev.urls {
		ev.urls[i] = sc.String(u)
	}
	ev.userEmail = sc.String(ev.userEmail)
	return h.DB.InScope(ctx, db.Scope{OrgID: key.OrgID}, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			INSERT INTO replays AS r (id, org_id, project_id, started_at, finished_at, segments, bytes, urls, error_ids, trace_ids,
				release, environment, user_id, user_email, user_ip, browser, os, device, replay_type)
			VALUES ($1, $2, $3, $4, $5, 0, 0, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17)
			ON CONFLICT (project_id, id) DO UPDATE SET
				started_at = LEAST(r.started_at, EXCLUDED.started_at),
				finished_at = GREATEST(r.finished_at, EXCLUDED.finished_at),
				urls = (SELECT coalesce(array_agg(u), '{}') FROM (SELECT DISTINCT u FROM unnest(r.urls || EXCLUDED.urls) u LIMIT 50) x),
				error_ids = (SELECT coalesce(array_agg(u), '{}') FROM (SELECT DISTINCT u FROM unnest(r.error_ids || EXCLUDED.error_ids) u LIMIT 200) x),
				trace_ids = (SELECT coalesce(array_agg(u), '{}') FROM (SELECT DISTINCT u FROM unnest(r.trace_ids || EXCLUDED.trace_ids) u LIMIT 200) x),
				release = CASE WHEN EXCLUDED.release <> '' THEN EXCLUDED.release ELSE r.release END,
				user_id = CASE WHEN EXCLUDED.user_id <> '' THEN EXCLUDED.user_id ELSE r.user_id END,
				user_email = CASE WHEN EXCLUDED.user_email <> '' THEN EXCLUDED.user_email ELSE r.user_email END,
				replay_type = CASE WHEN EXCLUDED.replay_type = 'session' THEN 'session' ELSE r.replay_type END
			WHERE r.finished_at - r.started_at < interval '24 hours'`,
			ev.id, key.OrgID, key.ProjectID, ev.start, ev.end, ev.urls, ev.errorIDs, ev.traceIDs, ev.release, ev.environment,
			ev.userID, ev.userEmail, ev.userIP, ev.browser, ev.os, ev.device, ev.rtype); err != nil {
			return err
		}
		for _, s := range segs {
			data, sealed := s.data, false
			if h.Keyring != nil {
				aad := append(ev.id[:], byte(s.segment>>8), byte(s.segment))
				var err error
				if data, err = h.Keyring.Seal(ctx, key.OrgID, s.data, aad); err != nil {
					return err
				}
				sealed = true
			}
			tag, err := tx.Exec(ctx, `INSERT INTO replay_segments (org_id, project_id, replay_id, segment_id, sealed, data, size)
				VALUES ($1, $2, $3, $4, $5, $6, $7) ON CONFLICT DO NOTHING`, key.OrgID, key.ProjectID, ev.id, s.segment, sealed, data, len(s.data))
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 1 {
				if _, err := tx.Exec(ctx, `UPDATE replays SET segments = segments + 1, bytes = bytes + $3 WHERE project_id = $1 AND id = $2`,
					key.ProjectID, ev.id, len(s.data)); err != nil {
					return err
				}
				metrics.IngestItems.WithLabelValues("replay", "accepted").Inc()
			}
		}
		return nil
	})
}
