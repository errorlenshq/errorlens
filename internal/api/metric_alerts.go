package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/errorlenshq/errorlens/internal/audit"
	"github.com/errorlenshq/errorlens/internal/db"
	"github.com/errorlenshq/errorlens/internal/explore"
	"github.com/errorlenshq/errorlens/internal/notify"
	"github.com/errorlenshq/errorlens/internal/queue"
)

// MetricAlertNotifyJob sends a metric alert's change of state to its channels.
const MetricAlertNotifyJob = "metric_alert.notify"

// MetricAlert is a threshold on a value over a time window.
type MetricAlert struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Source      string          `json:"source"` // explore | metric | crash_free
	Query       json.RawMessage `json:"query"`  // explore.Query; {name, agg, project, filter}; {project, environment}
	Comparison  string          `json:"comparison"`
	Warning     *float64        `json:"warning"`
	Critical    float64         `json:"critical"`
	Window      int             `json:"windowMinutes"`
	ChannelIDs  []string        `json:"channelIds"`
	Enabled     bool            `json:"enabled"`
	State       string          `json:"state"`
	LastValue   *float64        `json:"lastValue"`
	LastChecked *time.Time      `json:"lastChecked"`
	ChangedAt   *time.Time      `json:"changedAt"`
}

type metricAlertQuery struct {
	Name, Agg, Project, Filter, Environment string
}

func (a *MetricAlert) validate() error {
	a.Name = strings.TrimSpace(a.Name)
	if a.Name == "" || len(a.Name) > 200 {
		return errors.New("name is required")
	}
	if a.Comparison == "" {
		a.Comparison = "above"
	}
	if a.Comparison != "above" && a.Comparison != "below" {
		return errors.New("comparison must be above or below")
	}
	if a.Window < 1 || a.Window > 10080 {
		return errors.New("window must be between 1 minute and 7 days")
	}
	if math.IsNaN(a.Critical) || math.IsInf(a.Critical, 0) {
		return errors.New("invalid critical threshold")
	}
	if a.Warning != nil {
		w := *a.Warning
		if math.IsNaN(w) || math.IsInf(w, 0) || (a.Comparison == "above" && w >= a.Critical) || (a.Comparison == "below" && w <= a.Critical) {
			return errors.New("the warning threshold must come before the critical one")
		}
	}
	if len(a.ChannelIDs) > 20 {
		return errors.New("at most 20 channels")
	}
	if len(a.Query) > 4000 {
		return errors.New("query too large")
	}
	switch a.Source {
	case "explore":
		var q explore.Query
		if json.Unmarshal(a.Query, &q) != nil {
			return errors.New("invalid query")
		}
		q.GroupBy, q.Period = "", ""
		if err := q.Validate(); err != nil {
			return err
		}
		a.Query, _ = json.Marshal(q)
	case "metric", "crash_free":
		var q metricAlertQuery
		if json.Unmarshal(a.Query, &q) != nil || len(q.Name) > 150 || len(q.Project) > 100 || len(q.Filter) > 200 || len(q.Environment) > 64 {
			return errors.New("invalid query")
		}
		if a.Source == "metric" {
			if q.Name == "" {
				return errors.New("metric name is required")
			}
			if q.Agg == "" {
				q.Agg = "sum"
			}
			if !validMetricAggs[q.Agg] {
				return errors.New("unknown aggregate")
			}
		} else if a.Window < 60 {
			return errors.New("crash-free rate alerts need a window of at least an hour")
		}
		a.Query, _ = json.Marshal(q)
	default:
		return errors.New("source must be explore, metric or crash_free")
	}
	return nil
}

var validMetricAggs = map[string]bool{"sum": true, "count": true, "avg": true, "min": true, "max": true, "last": true,
	"p50": true, "p75": true, "p90": true, "p95": true, "p99": true}

func scanMetricAlert(row pgx.Row) (MetricAlert, error) {
	var a MetricAlert
	var id uuid.UUID
	var ch []uuid.UUID
	err := row.Scan(&id, &a.Name, &a.Source, &a.Query, &a.Comparison, &a.Warning, &a.Critical, &a.Window, &ch, &a.Enabled,
		&a.State, &a.LastValue, &a.LastChecked, &a.ChangedAt)
	a.ID = id.String()
	a.ChannelIDs = []string{}
	for _, c := range ch {
		a.ChannelIDs = append(a.ChannelIDs, c.String())
	}
	return a, err
}

const metricAlertColumns = `id, name, source, query, comparison, warning, critical, window_minutes, channel_ids, enabled, state, last_value, last_checked, changed_at`

func (s *Server) listMetricAlerts(w http.ResponseWriter, r *http.Request) {
	out := []MetricAlert{}
	err := s.db.InScope(r.Context(), scope(r), func(tx pgx.Tx) error {
		rows, err := tx.Query(r.Context(), `SELECT `+metricAlertColumns+` FROM metric_alerts ORDER BY lower(name) LIMIT 500`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			a, err := scanMetricAlert(rows)
			if err != nil {
				return err
			}
			out = append(out, a)
		}
		return rows.Err()
	})
	s.finish(w, r, err, out)
}

func (s *Server) saveMetricAlert(w http.ResponseWriter, r *http.Request) {
	var a MetricAlert
	if !decodeJSON(w, r, &a) {
		return
	}
	if err := a.validate(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	chans := make([]uuid.UUID, 0, len(a.ChannelIDs))
	for _, c := range a.ChannelIDs {
		id, err := uuid.Parse(c)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid channel")
			return
		}
		chans = append(chans, id)
	}
	ctx := r.Context()
	err := s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM alert_channels WHERE id = ANY($1)`, chans).Scan(&n); err != nil {
			return err
		}
		if n != len(chans) {
			return &httpError{http.StatusBadRequest, "unknown channel"}
		}
		if p := chi.URLParam(r, "alertID"); p != "" {
			id, err := uuid.Parse(p)
			if err != nil {
				return pgx.ErrNoRows
			}
			// a changed definition starts from "ok" and is checked again at once
			tag, err := tx.Exec(ctx, `UPDATE metric_alerts SET name = $2, source = $3, query = $4, comparison = $5, warning = $6, critical = $7,
				window_minutes = $8, channel_ids = $9, enabled = $10, state = 'ok', last_checked = NULL WHERE id = $1`,
				id, a.Name, a.Source, a.Query, a.Comparison, a.Warning, a.Critical, a.Window, chans, a.Enabled)
			if err == nil && tag.RowsAffected() == 0 {
				err = pgx.ErrNoRows
			}
			a.ID = id.String()
			if err != nil {
				return err
			}
		} else {
			var count int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM metric_alerts`).Scan(&count); err != nil {
				return err
			}
			if count >= 200 {
				return &httpError{http.StatusBadRequest, "at most 200 metric alerts per organization"}
			}
			id := uuid.New()
			a.ID = id.String()
			if _, err := tx.Exec(ctx, `INSERT INTO metric_alerts (id, org_id, name, source, query, comparison, warning, critical, window_minutes, channel_ids, enabled)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
				id, orgFrom(ctx).ID, a.Name, a.Source, a.Query, a.Comparison, a.Warning, a.Critical, a.Window, chans, a.Enabled); err != nil {
				return err
			}
		}
		a.State = "ok"
		return audit.Record(ctx, tx, audit.Entry{OrgID: orgFrom(ctx).ID, ActorID: userFrom(ctx).ID, Action: "metric_alert.save", Target: a.Name, IP: clientIP(r)})
	})
	s.finish(w, r, err, a)
}

func (s *Server) deleteMetricAlert(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "alertID"))
	if err != nil {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	ctx := r.Context()
	err = s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		var name string
		if err := tx.QueryRow(ctx, `DELETE FROM metric_alerts WHERE id = $1 RETURNING name`, id).Scan(&name); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{OrgID: orgFrom(ctx).ID, ActorID: userFrom(ctx).ID, Action: "metric_alert.delete", Target: name, IP: clientIP(r)})
	})
	s.finish(w, r, err, nil)
}

// --- evaluation ---------------------------------------------------------------------------------------

// MetricAlertValue computes an alert's current value; ok is false when there is nothing to measure.
func MetricAlertValue(ctx context.Context, tx pgx.Tx, source string, query json.RawMessage, window time.Duration, now time.Time) (float64, bool, error) {
	switch source {
	case "explore":
		var q explore.Query
		if err := json.Unmarshal(query, &q); err != nil {
			return 0, false, err
		}
		q.Window, q.GroupBy = window, ""
		res, err := q.Run(ctx, tx, now)
		if err != nil {
			return 0, false, err
		}
		// a percentile or average of nothing is not zero
		if res.Total == 0 && q.Aggregate != "count" && q.Aggregate != "users" && q.Aggregate != "issues" && q.Aggregate != "errors" {
			var n float64
			cq := q
			cq.Aggregate = "count"
			if r2, err := cq.Run(ctx, tx, now); err == nil {
				n = r2.Total
			}
			return 0, n > 0, nil
		}
		return res.Total, true, nil
	case "metric":
		var q metricAlertQuery
		if err := json.Unmarshal(query, &q); err != nil {
			return 0, false, err
		}
		mq := MetricQuery{Name: q.Name, Agg: q.Agg, Project: q.Project, Filters: map[string]string{}, Since: now.Add(-window).Truncate(time.Hour), Until: now, Step: time.Hour}
		if k, v, ok := strings.Cut(q.Filter, ":"); ok && k != "" {
			mq.Filters[k] = v
		}
		_, _, series, _, err := mq.Run(ctx, tx)
		if err != nil || len(series) == 0 || series[0].Value == nil {
			return 0, false, err
		}
		return *series[0].Value, true, nil
	case "crash_free":
		var q metricAlertQuery
		if err := json.Unmarshal(query, &q); err != nil {
			return 0, false, err
		}
		var started, crashed int64
		err := tx.QueryRow(ctx, `SELECT COALESCE(sum(rs.started), 0), COALESCE(sum(rs.crashed), 0) FROM release_sessions rs
			JOIN projects p ON p.id = rs.project_id
			WHERE rs.hour >= $1 AND ($2 = '' OR p.slug = $2) AND ($3 = '' OR rs.environment = $3)`,
			now.Add(-window).Truncate(time.Hour), q.Project, q.Environment).Scan(&started, &crashed)
		if err != nil || started == 0 {
			return 0, false, err
		}
		return 100 * (1 - float64(min(crashed, started))/float64(started)), true, nil
	}
	return 0, false, fmt.Errorf("unknown source %q", source)
}

func alertState(comparison string, v float64, warning *float64, critical float64) string {
	past := func(t float64) bool {
		if comparison == "below" {
			return v < t
		}
		return v > t
	}
	switch {
	case past(critical):
		return "critical"
	case warning != nil && past(*warning):
		return "warning"
	}
	return "ok"
}

type metricAlertNote struct {
	OrgID   uuid.UUID `json:"org"`
	AlertID uuid.UUID `json:"alert"`
	From    string    `json:"from"`
	To      string    `json:"to"`
	Value   float64   `json:"value"`
}

// MetricAlertTick checks the alerts that are due. Safe on several replicas: one runs at a time.
func MetricAlertTick(ctx context.Context, d *db.DB, log *slog.Logger) error {
	type due struct {
		id, org    uuid.UUID
		source     string
		query      json.RawMessage
		comparison string
		warning    *float64
		critical   float64
		window     int
		state      string
	}
	var list []due
	err := d.System(ctx, func(tx pgx.Tx) error {
		var got bool
		if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(7316105121)`).Scan(&got); err != nil || !got {
			return err
		}
		// short windows every minute, longer ones every five
		rows, err := tx.Query(ctx, `UPDATE metric_alerts SET last_checked = now()
			WHERE id IN (SELECT id FROM metric_alerts WHERE enabled AND (last_checked IS NULL
				OR last_checked < now() - CASE WHEN window_minutes > 60 THEN interval '5 minutes' ELSE interval '55 seconds' END)
				ORDER BY last_checked NULLS FIRST LIMIT 500)
			RETURNING id, org_id, source, query, comparison, warning, critical, window_minutes, state`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var x due
			if err := rows.Scan(&x.id, &x.org, &x.source, &x.query, &x.comparison, &x.warning, &x.critical, &x.window, &x.state); err != nil {
				return err
			}
			list = append(list, x)
		}
		return rows.Err()
	})
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	for _, a := range list {
		var note *metricAlertNote
		err := d.InScope(ctx, db.Scope{OrgID: a.org}, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `SET LOCAL statement_timeout = '20s'`); err != nil {
				return err
			}
			v, ok, err := MetricAlertValue(ctx, tx, a.source, a.query, time.Duration(a.window)*time.Minute, now)
			if err != nil {
				return err
			}
			if !ok {
				// nothing to measure: counts are zero, rates and percentiles keep their state
				if a.source != "explore" || !strings.Contains(string(a.query), `"aggregate":"count"`) {
					return nil
				}
			}
			state := alertState(a.comparison, v, a.warning, a.critical)
			if _, err := tx.Exec(ctx, `UPDATE metric_alerts SET last_value = $2, state = $3,
				changed_at = CASE WHEN state <> $3 THEN now() ELSE changed_at END WHERE id = $1`, a.id, v, state); err != nil {
				return err
			}
			if state != a.state {
				note = &metricAlertNote{OrgID: a.org, AlertID: a.id, From: a.state, To: state, Value: v}
			}
			return nil
		})
		if err != nil {
			log.Warn("metric alert: evaluate", "alert", a.id, "err", err)
			continue
		}
		if note != nil {
			if _, err := queue.Enqueue(ctx, d.Pool, MetricAlertNotifyJob, note, time.Time{}); err != nil {
				log.Error("metric alert: enqueue notification", "err", err)
			}
		}
	}
	return nil
}

// RunMetricAlerts checks alerts every 30 seconds until ctx is done.
func RunMetricAlerts(ctx context.Context, d *db.DB, log *slog.Logger) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		if err := MetricAlertTick(ctx, d, log); err != nil && ctx.Err() == nil {
			log.Error("metric alerts: tick", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// MetricAlertNotify is the queue handler that sends a change of state to the alert's channels.
func MetricAlertNotify(d *db.DB, sender *notify.Sender, orgURL func(org, path string) string, log *slog.Logger) queue.Handler {
	return func(ctx context.Context, j queue.Job) error {
		var p metricAlertNote
		if err := json.Unmarshal(j.Payload, &p); err != nil {
			return err
		}
		var name, orgSlug, comparison string
		var critical float64
		var warning *float64
		var channels []uuid.UUID
		err := d.InScope(ctx, db.Scope{OrgID: p.OrgID}, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT a.name, o.slug, a.comparison, a.critical, a.warning, a.channel_ids FROM metric_alerts a
				JOIN organizations o ON o.id = a.org_id WHERE a.id = $1`, p.AlertID).Scan(&name, &orgSlug, &comparison, &critical, &warning, &channels)
		})
		if err != nil || len(channels) == 0 {
			return nil
		}
		reason := map[string]string{"critical": "Metric alert critical", "warning": "Metric alert warning", "ok": "Metric alert resolved"}[p.To]
		threshold := critical
		if p.To == "warning" && warning != nil {
			threshold = *warning
		}
		detail := fmt.Sprintf("Value %s (%s %s)", fmtNum(p.Value), comparison, fmtNum(threshold))
		if p.To == "ok" {
			detail = "Value " + fmtNum(p.Value) + ", back within thresholds"
		}
		msg := notify.Message{
			Subject: fmt.Sprintf("%s: %s", reason, name), Reason: reason, Title: name, Culprit: detail,
			Level: map[string]string{"critical": "error", "warning": "warning", "ok": "info"}[p.To],
			URL:   orgURL(orgSlug, "alerts?tab=metric"), FiredAt: time.Now().UTC(), RuleName: name, Org: orgSlug,
		}
		for _, ch := range channels {
			var c notify.Channel
			err := d.InScope(ctx, db.Scope{OrgID: p.OrgID}, func(tx pgx.Tx) error {
				return tx.QueryRow(ctx, `SELECT kind, config FROM alert_channels WHERE id = $1 AND enabled`, ch).Scan(&c.Kind, &c.Config)
			})
			if err != nil {
				continue
			}
			status, errText := "sent", ""
			if err := sender.Send(ctx, c, msg); err != nil {
				status, errText = "failed", err.Error()
				log.Warn("metric alert: notification failed", "err", err)
			}
			_ = d.InScope(ctx, db.Scope{OrgID: p.OrgID}, func(tx pgx.Tx) error {
				_, err := tx.Exec(ctx, `INSERT INTO alert_history (org_id, channel_id, metric_alert_id, status, error) VALUES ($1, $2, $3, $4, $5)`,
					p.OrgID, ch, p.AlertID, status, errText)
				return err
			})
		}
		return nil
	}
}

func fmtNum(v float64) string {
	if v == math.Trunc(v) && math.Abs(v) < 1e15 {
		return fmt.Sprintf("%d", int64(v))
	}
	return fmt.Sprintf("%.2f", v)
}
