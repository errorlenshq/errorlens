// Package usage meters accepted/dropped events per organization and
// enforces monthly event quotas at ingestion.
package usage

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/errorlenshq/errorlens/internal/db"
)

// Meter batches counters in memory and flushes them to usage_daily.
// Quota checks use a cached view of month-to-date usage that is at most a
// few seconds stale, which is fine for billing-grade soft limits.
type Meter struct {
	DB  *db.DB
	Log *slog.Logger

	mu      sync.Mutex
	pending map[key]*counts
	state   map[uuid.UUID]*orgState
	hourly  map[uuid.UUID]*hourCount

	statsMu sync.Mutex
	stats   map[statKey]int64
}

type key struct {
	org uuid.UUID
	day string
}

type counts struct{ accepted, dropped, filtered, logs int64 }

type orgState struct {
	quota     *int64
	used      int64   // month-to-date accepted, including unflushed
	spike     bool    // spike protection on
	hourlyAvg float64 // accepted events per hour over the last 7 full days
	refreshed time.Time
}

// hourCount counts an organization's accepted events in the current UTC hour (this process only).
type hourCount struct {
	hour time.Time
	n    int64
}

// Decision is what Check decided about a batch of events.
type Decision struct {
	OK         bool
	Reason     string // "quota" or "spike" when not OK
	RetryAfter int    // seconds the SDK should wait
}

// SpikeCap is the most events an organization may send in one hour with spike protection on: ten times its
// usual hourly volume, but never below 2% of its monthly quota or 50 events, so a small or new organization
// isn't throttled by its own quiet history.
func SpikeCap(hourlyAvg float64, quota int64) int64 {
	c := int64(10 * hourlyAvg)
	if q := quota / 50; q > c {
		c = q
	}
	if c < 50 {
		c = 50
	}
	return c
}

// NewMeter returns a meter; call Run to flush periodically.
func NewMeter(d *db.DB, log *slog.Logger) *Meter {
	return &Meter{DB: d, Log: log, pending: map[key]*counts{}, state: map[uuid.UUID]*orgState{}, hourly: map[uuid.UUID]*hourCount{}}
}

func today() string { return time.Now().UTC().Format(time.DateOnly) }

// Check decides whether org may ingest n more events now, and records them as accepted or dropped. It
// refuses when the monthly quota is used up, or, with spike protection, when this hour's volume is far
// above the organization's usual rate.
func (m *Meter) Check(ctx context.Context, org uuid.UUID, n int) Decision {
	st := m.orgState(ctx, org)
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.counter(org)
	if st.quota != nil && st.used+int64(n) > *st.quota {
		c.dropped += int64(n)
		return Decision{Reason: "quota", RetryAfter: 3600}
	}
	now := time.Now().UTC()
	hour := now.Truncate(time.Hour)
	h := m.hourly[org]
	if h == nil || !h.hour.Equal(hour) {
		h = &hourCount{hour: hour}
		m.hourly[org] = h
	}
	if st.quota != nil && st.spike && h.n+int64(n) > SpikeCap(st.hourlyAvg, *st.quota) {
		c.dropped += int64(n)
		return Decision{Reason: "spike", RetryAfter: int(hour.Add(time.Hour).Sub(now).Seconds()) + 1}
	}
	h.n += int64(n)
	st.used += int64(n)
	c.accepted += int64(n)
	return Decision{OK: true}
}

// Allow is Check without the reason.
func (m *Meter) Allow(ctx context.Context, org uuid.UUID, n int) bool { return m.Check(ctx, org, n).OK }

// Filtered records events dropped by the project's inbound filters (not counted against the quota).
func (m *Meter) Filtered(org uuid.UUID, n int) {
	m.mu.Lock()
	m.counter(org).filtered += int64(n)
	m.mu.Unlock()
}

// Dropped records events rejected for other reasons (e.g. rate limits).
func (m *Meter) Dropped(org uuid.UUID, n int) {
	m.mu.Lock()
	m.counter(org).dropped += int64(n)
	m.mu.Unlock()
}

// Logs records accepted log lines.
func (m *Meter) Logs(org uuid.UUID, n int) {
	m.mu.Lock()
	m.counter(org).logs += int64(n)
	m.mu.Unlock()
}

func (m *Meter) counter(org uuid.UUID) *counts {
	k := key{org, today()}
	c := m.pending[k]
	if c == nil {
		c = &counts{}
		m.pending[k] = c
	}
	return c
}

func (m *Meter) orgState(ctx context.Context, org uuid.UUID) *orgState {
	m.mu.Lock()
	st := m.state[org]
	fresh := st != nil && time.Since(st.refreshed) < 15*time.Second
	m.mu.Unlock()
	if fresh {
		return st
	}
	var quota *int64
	var used, week int64
	var spike bool
	err := m.DB.System(ctx, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT monthly_event_quota, spike_protection FROM organizations WHERE id = $1`, org).Scan(&quota, &spike); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT
			COALESCE(sum(events_accepted) FILTER (WHERE day >= date_trunc('month', now() AT TIME ZONE 'UTC')::date), 0),
			COALESCE(sum(events_accepted) FILTER (WHERE day >= (now() AT TIME ZONE 'UTC')::date - 7 AND day < (now() AT TIME ZONE 'UTC')::date), 0)
			FROM usage_daily WHERE org_id = $1 AND day >= LEAST(date_trunc('month', now() AT TIME ZONE 'UTC')::date, (now() AT TIME ZONE 'UTC')::date - 7)`,
			org).Scan(&used, &week)
	})
	m.mu.Lock()
	defer m.mu.Unlock()
	if err != nil {
		m.Log.Warn("usage: refresh failed", "err", err)
		if st != nil {
			return st
		}
		return &orgState{} // fail open: never lose data because metering is down
	}
	// Add events counted in memory but not yet flushed.
	if c := m.pending[key{org, today()}]; c != nil {
		used += c.accepted
	}
	st = &orgState{quota: quota, used: used, spike: spike, hourlyAvg: float64(week) / (7 * 24), refreshed: time.Now()}
	m.state[org] = st
	return st
}

// Flush writes pending counters.
func (m *Meter) Flush(ctx context.Context) error {
	if err := m.flushStats(ctx); err != nil {
		return err
	}
	m.mu.Lock()
	batch := m.pending
	m.pending = map[key]*counts{}
	m.mu.Unlock()
	if len(batch) == 0 {
		return nil
	}
	err := m.DB.System(ctx, func(tx pgx.Tx) error {
		for k, c := range batch {
			if _, err := tx.Exec(ctx, `
				INSERT INTO usage_daily (org_id, day, events_accepted, events_dropped, events_filtered, logs_accepted)
				VALUES ($1, $2, $3, $4, $5, $6)
				ON CONFLICT (org_id, day) DO UPDATE SET
					events_accepted = usage_daily.events_accepted + EXCLUDED.events_accepted,
					events_dropped  = usage_daily.events_dropped + EXCLUDED.events_dropped,
					events_filtered = usage_daily.events_filtered + EXCLUDED.events_filtered,
					logs_accepted   = usage_daily.logs_accepted + EXCLUDED.logs_accepted`,
				k.org, k.day, c.accepted, c.dropped, c.filtered, c.logs); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		// Put counts back so they are retried.
		m.mu.Lock()
		for k, c := range batch {
			p := m.pending[k]
			if p == nil {
				p = &counts{}
				m.pending[k] = p
			}
			p.accepted += c.accepted
			p.dropped += c.dropped
			p.filtered += c.filtered
			p.logs += c.logs
		}
		m.mu.Unlock()
	}
	return err
}

// Run flushes every few seconds until ctx is done, then flushes once more.
func (m *Meter) Run(ctx context.Context) {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			_ = m.Flush(context.Background())
			return
		case <-t.C:
			if err := m.Flush(ctx); err != nil && ctx.Err() == nil {
				m.Log.Error("usage: flush failed", "err", err)
			}
		}
	}
}
