package perf

import (
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Insights modules: kinds of spans rolled up for the Insights pages.
const (
	ModuleDB    = "db"
	ModuleHTTP  = "http"
	ModuleCache = "cache"
	ModuleQueue = "queue"
	ModuleAI    = "ai"
)

// SpanStat is one span's contribution to the insights rollup.
type SpanStat struct {
	Module, Group, System string
	DurationMs            float64
	Error, ClientError    bool
	Hit, Read             bool
	Bytes                 int64
	WaitMs                float64
	TokensIn, TokensOut   int64
	Cost                  float64
}

var (
	cacheKeyID = regexp.MustCompile(`(?i)[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}|[0-9a-f]{16,}|\d+`)
)

// normalizeCacheKey replaces ids in a cache key so keys of the same shape group together.
func normalizeCacheKey(k string) string {
	return clip(cacheKeyID.ReplaceAllString(k, "*"), 300)
}

func truthy(v string) bool {
	switch strings.ToLower(v) {
	case "true", "1", "yes":
		return true
	}
	return false
}

func httpStatus(s Span) int {
	return int(dataNumber(s, "http.response.status_code", "http.status_code", "status_code"))
}

// ClassifySpan says which insights module a span belongs to and what it measured; ok is false for spans no
// module covers.
func ClassifySpan(s Span) (SpanStat, bool) {
	st := SpanStat{DurationMs: s.DurationMs}
	failed := s.Status != "" && s.Status != "ok" && s.Status != "cancelled" && s.Status != "unknown"
	op := strings.ToLower(s.Op)
	switch {
	case strings.HasPrefix(op, "cache."):
		st.Module = ModuleCache
		key := first(s.Data["cache.key"], s.Description)
		if key == "" {
			return st, false
		}
		st.Group = normalizeCacheKey(key)
		st.System = clip(first(s.Data["cache.system"], s.Data["db.system"]), 64)
		if op == "cache.get" || op == "cache.get_item" {
			st.Read = true
			st.Hit = truthy(s.Data["cache.hit"])
		}
		st.Bytes = int64(dataNumber(s, "cache.item_size"))
	case strings.HasPrefix(op, "queue.") || strings.HasPrefix(op, "messaging."):
		st.Module = ModuleQueue
		st.Group = clip(first(s.Data["messaging.destination.name"], s.Data["messaging.destination"], s.Description), 200)
		if st.Group == "" {
			return st, false
		}
		st.System = clip(s.Data["messaging.system"], 64)
		if strings.Contains(op, "process") || strings.Contains(op, "receive") || strings.Contains(op, "task") {
			st.Read = true // processed (as opposed to published)
			st.WaitMs = dataNumber(s, "messaging.message.receive.latency")
		}
	case strings.HasPrefix(op, "gen_ai.") || strings.HasPrefix(op, "ai."):
		st.Module = ModuleAI
		st.Group = clip(first(s.Data["gen_ai.response.model"], s.Data["gen_ai.request.model"], s.Data["ai.model_id"], s.Data["ai.model.id"]), 120)
		if st.Group == "" {
			return st, false // pipelines and tool calls without a model are not model calls
		}
		st.System = clip(first(s.Data["gen_ai.system"], s.Data["gen_ai.provider.name"], s.Data["ai.model.provider"]), 64)
		st.TokensIn = int64(dataNumber(s, "gen_ai.usage.input_tokens", "gen_ai.usage.prompt_tokens", "ai.prompt_tokens.used"))
		st.TokensOut = int64(dataNumber(s, "gen_ai.usage.output_tokens", "gen_ai.usage.completion_tokens", "ai.completion_tokens.used"))
		st.Cost = dataNumber(s, "gen_ai.usage.cost", "gen_ai.cost", "ai.total_cost")
		if st.Cost < 0 || st.Cost > 1e6 {
			st.Cost = 0
		}
	case isDB(s):
		if !isQuery(s.Description) {
			return st, false
		}
		st.Module = ModuleDB
		st.Group = clip(NormalizeQuery(s.Description), 400)
		st.System = clip(s.Data["db.system"], 64)
	case isHTTPClient(s):
		st.Module = ModuleHTTP
		st.Group = clip(normalizeURL(s.Description), 400)
		if st.Group == "" {
			return st, false
		}
		raw := s.Description
		if i := strings.IndexByte(raw, ' '); i > 0 && i < 8 {
			raw = raw[i+1:]
		}
		if u, err := url.Parse(raw); err == nil {
			st.System = clip(u.Host, 200)
		}
		code := httpStatus(s)
		st.Error = code >= 500
		st.ClientError = code >= 400 && code < 500
		st.Bytes = int64(dataNumber(s, "http.response_content_length", "http.decoded_response_content_length", "http.response.body.size"))
	default:
		return st, false
	}
	if st.Module != ModuleHTTP && failed {
		st.Error = true
	}
	if st.Module == ModuleHTTP && failed && httpStatus(s) == 0 {
		st.Error = true // no response at all
	}
	if st.Bytes < 0 {
		st.Bytes = 0
	}
	return st, true
}

// spanRows are a batch's insights rollup rows, as columns.
type spanRows struct {
	ids                                   []uuid.UUID
	modules, groups, txs, systems, traces []string
	hours                                 []time.Time
	durations, waits, costs               []float64
	errors, clientErrors, hits, reads     []int16
	bytes, tokensIn, tokensOut            []int64
}

func b2i(b bool) int16 {
	if b {
		return 1
	}
	return 0
}

// add rolls a transaction's spans (and the transaction itself, when it is a queue consumer) into rows.
func (r *spanRows) add(t Transaction) {
	spans := t.Spans
	if strings.HasPrefix(t.Op, "queue.") {
		spans = append([]Span{{Op: t.Op, Description: t.Name, Status: t.Status, DurationMs: t.DurationMs, Data: t.Tags}}, spans...)
	}
	hour := t.Start.UTC().Truncate(time.Hour)
	for _, s := range spans {
		st, ok := ClassifySpan(s)
		if !ok {
			continue
		}
		r.ids = append(r.ids, t.ID)
		r.modules = append(r.modules, st.Module)
		r.groups = append(r.groups, st.Group)
		r.txs = append(r.txs, t.Name)
		r.systems = append(r.systems, st.System)
		r.traces = append(r.traces, t.TraceID)
		r.hours = append(r.hours, hour)
		r.durations = append(r.durations, st.DurationMs)
		r.waits = append(r.waits, st.WaitMs)
		r.costs = append(r.costs, st.Cost)
		r.errors = append(r.errors, b2i(st.Error))
		r.clientErrors = append(r.clientErrors, b2i(st.ClientError))
		r.hits = append(r.hits, b2i(st.Hit))
		r.reads = append(r.reads, b2i(st.Read))
		r.bytes = append(r.bytes, st.Bytes)
		r.tokensIn = append(r.tokensIn, st.TokensIn)
		r.tokensOut = append(r.tokensOut, st.TokensOut)
	}
}

// spanRollupSQL folds the rows of newly inserted transactions (the ins CTE) into span_hourly and
// span_daily_hist. Parameters start at $22.
const spanRollupSQL = `, sp AS (
	SELECT s.* FROM unnest($22::uuid[], $23::text[], $24::text[], $25::text[], $26::text[], $27::text[], $28::timestamptz[],
		$29::float8[], $30::float8[], $31::float8[], $32::int2[], $33::int2[], $34::int2[], $35::int2[], $36::int8[], $37::int8[], $38::int8[])
		AS s(id, module, grp, tx, system, trace, hour, ms, wait, cost, err, cerr, hit, rd, bytes, tin, tout)
	JOIN ins ON ins.id = s.id
), sph AS (
	INSERT INTO span_hourly AS h (org_id, project_id, module, grp, transaction, hour, system, count, errors, client_errors, sum_ms,
		hits, reads, bytes, wait_ms, tokens_in, tokens_out, cost, sample_trace, sample_ms)
	SELECT $1, $2, module, grp, tx, hour, max(system), count(*), sum(err), sum(cerr), sum(ms), sum(hit), sum(rd), sum(bytes),
		sum(wait), sum(tin), sum(tout), sum(cost), (array_agg(trace ORDER BY ms DESC))[1], max(ms)
	FROM sp GROUP BY module, grp, tx, hour ORDER BY module, grp, tx, hour
	ON CONFLICT (project_id, module, grp, transaction, hour) DO UPDATE SET
		count = h.count + EXCLUDED.count, errors = h.errors + EXCLUDED.errors,
		client_errors = h.client_errors + EXCLUDED.client_errors, sum_ms = h.sum_ms + EXCLUDED.sum_ms,
		hits = h.hits + EXCLUDED.hits, reads = h.reads + EXCLUDED.reads, bytes = h.bytes + EXCLUDED.bytes,
		wait_ms = h.wait_ms + EXCLUDED.wait_ms, tokens_in = h.tokens_in + EXCLUDED.tokens_in,
		tokens_out = h.tokens_out + EXCLUDED.tokens_out, cost = h.cost + EXCLUDED.cost,
		sample_trace = CASE WHEN EXCLUDED.sample_ms > h.sample_ms THEN EXCLUDED.sample_trace ELSE h.sample_trace END,
		sample_ms = GREATEST(h.sample_ms, EXCLUDED.sample_ms)
), spd AS (
	INSERT INTO span_daily_hist AS d (org_id, project_id, module, grp, day, bucket, count)
	SELECT $1, $2, module, grp, (hour AT TIME ZONE 'UTC')::date, perf_bucket(ms), count(*)
	FROM sp GROUP BY 3, 4, 5, 6 ORDER BY 3, 4, 5, 6
	ON CONFLICT (project_id, module, grp, day, bucket) DO UPDATE SET count = d.count + EXCLUDED.count
)`

func (r *spanRows) args() []any {
	return []any{r.ids, r.modules, r.groups, r.txs, r.systems, r.traces, r.hours, r.durations, r.waits, r.costs,
		r.errors, r.clientErrors, r.hits, r.reads, r.bytes, r.tokensIn, r.tokensOut}
}
