package usage

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Categories and outcomes counted by Outcome; anything else is ignored so the table stays small.
var (
	Categories = map[string]bool{"error": true, "transaction": true, "span": true, "log": true, "session": true, "replay": true,
		"profile": true, "attachment": true, "metric": true, "feedback": true, "check_in": true}
	Outcomes = map[string]bool{"accepted": true, "filtered": true, "rate_limited": true, "over_quota": true, "client_discarded": true, "invalid": true}
)

type statKey struct {
	org, project uuid.UUID
	hour         int64
	category     string
	outcome      string
}

const maxPendingStats = 200_000

// Outcome counts n items of a category from a project with what happened to them.
func (m *Meter) Outcome(org, project uuid.UUID, category, outcome string, n int) {
	if m == nil || n <= 0 || !Categories[category] || !Outcomes[outcome] {
		return
	}
	k := statKey{org, project, time.Now().UTC().Truncate(time.Hour).Unix(), category, outcome}
	m.statsMu.Lock()
	if m.stats == nil {
		m.stats = map[statKey]int64{}
	}
	if _, ok := m.stats[k]; ok || len(m.stats) < maxPendingStats {
		m.stats[k] += int64(n)
	}
	m.statsMu.Unlock()
}

func (m *Meter) flushStats(ctx context.Context) error {
	m.statsMu.Lock()
	batch := m.stats
	m.stats = nil
	m.statsMu.Unlock()
	if len(batch) == 0 {
		return nil
	}
	err := m.DB.System(ctx, func(tx pgx.Tx) error {
		b := &pgx.Batch{}
		for k, n := range batch {
			// the project may have been deleted meanwhile: then nothing is inserted
			b.Queue(`INSERT INTO stats_hourly (org_id, project_id, hour, category, outcome, count)
				SELECT $1, $2, to_timestamp($3), $4, $5, $6 WHERE EXISTS (SELECT 1 FROM projects WHERE id = $2)
				ON CONFLICT (project_id, hour, category, outcome) DO UPDATE SET count = stats_hourly.count + EXCLUDED.count`,
				k.org, k.project, k.hour, k.category, k.outcome, n)
		}
		return tx.SendBatch(ctx, b).Close()
	})
	if err != nil {
		m.statsMu.Lock()
		if m.stats == nil {
			m.stats = map[statKey]int64{}
		}
		for k, n := range batch {
			if len(m.stats) < maxPendingStats {
				m.stats[k] += n
			}
		}
		m.statsMu.Unlock()
	}
	return err
}
