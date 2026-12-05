// Package explore runs ad-hoc queries over errors, transactions, spans and logs: an aggregate over time,
// optionally grouped by a field, with filters. Every field, aggregate and dataset comes from a fixed list,
// and every value is a query parameter, so a query can never become arbitrary SQL. Queries run in the
// caller's row-level-security scope, so they only ever see the caller's organization.
package explore

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Filter narrows a query: field op value, op being "=", "!=" or "~" (contains).
type Filter struct {
	Field string `json:"field"`
	Op    string `json:"op"`
	Value string `json:"value"`
}

// Query is what Explore and dashboard widgets ask for.
type Query struct {
	Dataset   string   `json:"dataset"`   // errors | transactions | spans | logs
	Aggregate string   `json:"aggregate"` // see Datasets
	GroupBy   string   `json:"groupBy"`   // a field, "" for none
	Filters   []Filter `json:"filters"`
	Period    string   `json:"period"` // 1h 24h 7d 14d 30d 90d
	Limit     int      `json:"limit"`  // top groups charted (default 5, at most 10)

	Window time.Duration `json:"-"` // overrides Period (metric alerts)
}

// Point is one bucket of one group.
type Point struct {
	T     time.Time `json:"t"`
	Group string    `json:"group"`
	Value float64   `json:"value"`
}

// Row is one group's value over the whole period.
type Row struct {
	Group string  `json:"group"`
	Value float64 `json:"value"`
}

// Result of a query.
type Result struct {
	Interval string  `json:"interval"` // hour | day
	Series   []Point `json:"series"`   // the top groups, per bucket
	Table    []Row   `json:"table"`    // up to 100 groups
	Total    float64 `json:"total"`
}

type dataset struct {
	from       string // FROM ... (with joins), aliased
	time       string // timestamp column
	fields     map[string]string
	tags       string // jsonb column with tags, "" if none
	aggregates map[string]string
	timeIsHour bool // rows are hourly rollups
}

// Datasets lists what can be queried.
var Datasets = map[string]dataset{
	"errors": {
		from: `events e JOIN projects p ON p.id = e.project_id`, time: "e.received_at", tags: "e.tags",
		fields: map[string]string{"project": "p.slug", "level": "e.level", "release": "e.release", "environment": "e.environment",
			"platform": "e.platform", "title": "e.title", "issue": "e.issue_id::text"},
		aggregates: map[string]string{"count": "count(*)", "users": "count(DISTINCT e.user_key)", "issues": "count(DISTINCT e.issue_id)"},
	},
	"transactions": {
		from: `transactions t JOIN projects p ON p.id = t.project_id`, time: "t.start_ts", tags: "t.tags",
		fields: map[string]string{"project": "p.slug", "transaction": "t.name", "op": "t.op", "status": "t.status",
			"release": "t.release", "environment": "t.environment"},
		aggregates: map[string]string{"count": "count(*)", "avg": "avg(t.duration_ms)", "max": "max(t.duration_ms)",
			"p50": "percentile_cont(0.5) WITHIN GROUP (ORDER BY t.duration_ms)", "p75": "percentile_cont(0.75) WITHIN GROUP (ORDER BY t.duration_ms)",
			"p95": "percentile_cont(0.95) WITHIN GROUP (ORDER BY t.duration_ms)", "p99": "percentile_cont(0.99) WITHIN GROUP (ORDER BY t.duration_ms)",
			"failure_rate": "100 * avg(CASE WHEN t.status NOT IN ('ok', 'cancelled', 'unknown') THEN 1.0 ELSE 0.0 END)"},
	},
	"spans": {
		from: `span_hourly s JOIN projects p ON p.id = s.project_id`, time: "s.hour", timeIsHour: true,
		fields: map[string]string{"project": "p.slug", "module": "s.module", "group": "s.grp", "system": "s.system", "transaction": "s.transaction"},
		aggregates: map[string]string{"count": "sum(s.count)", "avg": "sum(s.sum_ms) / NULLIF(sum(s.count), 0)", "errors": "sum(s.errors)",
			"total_time": "sum(s.sum_ms)"},
	},
	"logs": {
		from: `logs l JOIN projects p ON p.id = l.project_id`, time: "l.timestamp", tags: "l.attributes",
		fields:     map[string]string{"project": "p.slug", "severity": "l.severity", "release": "l.release", "environment": "l.environment", "body": "l.body"},
		aggregates: map[string]string{"count": "count(*)"},
	},
}

var (
	periods    = map[string]time.Duration{"1h": time.Hour, "24h": 24 * time.Hour, "7d": 7 * 24 * time.Hour, "14d": 14 * 24 * time.Hour, "30d": 30 * 24 * time.Hour, "90d": 90 * 24 * time.Hour}
	tagPattern = regexp.MustCompile(`^tag:[A-Za-z0-9_.:-]{1,64}$`)
)

// ErrInvalid wraps validation errors, which callers show to the user.
var ErrInvalid = errors.New("invalid query")

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

// Validate checks a query and fills defaults.
func (q *Query) Validate() error {
	ds, ok := Datasets[q.Dataset]
	if !ok {
		return invalid("unknown dataset %q", q.Dataset)
	}
	if q.Aggregate == "" {
		q.Aggregate = "count"
	}
	if _, ok := ds.aggregates[q.Aggregate]; !ok {
		return invalid("unknown aggregate %q for %s", q.Aggregate, q.Dataset)
	}
	if q.Period == "" {
		q.Period = "24h"
	}
	if _, ok := periods[q.Period]; !ok {
		return invalid("unknown period %q", q.Period)
	}
	if q.Limit <= 0 {
		q.Limit = 5
	}
	if q.Limit > 10 {
		q.Limit = 10
	}
	if q.GroupBy != "" {
		if _, err := ds.field(q.GroupBy, nil); err != nil {
			return err
		}
	}
	if len(q.Filters) > 10 {
		return invalid("at most 10 filters")
	}
	for _, f := range q.Filters {
		if _, err := ds.field(f.Field, nil); err != nil {
			return err
		}
		if f.Op != "=" && f.Op != "!=" && f.Op != "~" {
			return invalid("filter operator must be =, != or ~")
		}
		if len(f.Value) > 200 {
			return invalid("filter value too long")
		}
	}
	return nil
}

// field returns the SQL for a field; tag fields add their key as a parameter.
func (ds dataset) field(name string, args *[]any) (string, error) {
	if e, ok := ds.fields[name]; ok {
		return e, nil
	}
	if ds.tags != "" && tagPattern.MatchString(name) {
		if args == nil {
			return "", nil
		}
		*args = append(*args, strings.TrimPrefix(name, "tag:"))
		return fmt.Sprintf("COALESCE(%s->>$%d::text, '')", ds.tags, len(*args)), nil
	}
	return "", invalid("unknown field %q", name)
}

func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// Run executes a validated query.
func (q Query) Run(ctx context.Context, tx pgx.Tx, now time.Time) (Result, error) {
	if err := q.Validate(); err != nil {
		return Result{}, err
	}
	ds := Datasets[q.Dataset]
	span := periods[q.Period]
	if q.Window > 0 {
		span = q.Window
	}
	interval := "hour"
	if span > 48*time.Hour {
		interval = "day"
	}
	since := now.Add(-span)
	if ds.timeIsHour {
		since = since.Truncate(time.Hour)
	}
	args := []any{since}
	where := []string{ds.time + " >= $1"}
	for _, f := range q.Filters {
		expr, _ := ds.field(f.Field, &args)
		switch f.Op {
		case "=":
			args = append(args, f.Value)
			where = append(where, fmt.Sprintf("%s = $%d", expr, len(args)))
		case "!=":
			args = append(args, f.Value)
			where = append(where, fmt.Sprintf("%s <> $%d", expr, len(args)))
		case "~":
			args = append(args, "%"+escapeLike(f.Value)+"%")
			where = append(where, fmt.Sprintf("%s ILIKE $%d", expr, len(args)))
		}
	}
	whereArgs := len(args) // the total uses no group parameter
	group := "''"
	if q.GroupBy != "" {
		group, _ = ds.field(q.GroupBy, &args)
	}
	agg := ds.aggregates[q.Aggregate]
	base := " FROM " + ds.from + " WHERE " + strings.Join(where, " AND ")

	res := Result{Interval: interval, Series: []Point{}, Table: []Row{}}
	// the table: every group's value over the period
	rows, err := tx.Query(ctx, `SELECT left(`+group+`, 200) AS g, COALESCE(`+agg+`, 0)::float8 AS v`+base+
		` GROUP BY 1 ORDER BY 2 DESC NULLS LAST LIMIT 100`, args...)
	if err != nil {
		return res, err
	}
	for rows.Next() {
		var r Row
		if err := rows.Scan(&r.Group, &r.Value); err != nil {
			rows.Close()
			return res, err
		}
		res.Table = append(res.Table, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return res, err
	}
	if err := tx.QueryRow(ctx, `SELECT COALESCE(`+agg+`, 0)::float8`+base, args[:whereArgs]...).Scan(&res.Total); err != nil {
		return res, err
	}
	top := make([]string, 0, q.Limit)
	for i, r := range res.Table {
		if i >= q.Limit {
			break
		}
		top = append(top, r.Group)
	}
	if len(top) == 0 {
		return res, nil
	}
	args = append(args, top)
	rows, err = tx.Query(ctx, `SELECT date_trunc('`+interval+`', `+ds.time+`) AS t, left(`+group+`, 200) AS g, COALESCE(`+agg+`, 0)::float8`+base+
		` AND left(`+group+`, 200) = ANY($`+strconv.Itoa(len(args))+`) GROUP BY 1, 2 ORDER BY 1`, args...)
	if err != nil {
		return res, err
	}
	defer rows.Close()
	for rows.Next() {
		var p Point
		if err := rows.Scan(&p.T, &p.Group, &p.Value); err != nil {
			return res, err
		}
		res.Series = append(res.Series, p)
	}
	return res, rows.Err()
}
