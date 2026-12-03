package perf

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

// Performance issues: problems found in a transaction's spans that make it slow even though nothing
// failed. Each becomes a warning event grouped like an error, so it shows up as an issue with its own
// count, trend, assignee and alerts.

// Problem kinds.
const (
	NPlusOneDB      = "n_plus_one_db"
	SlowDBQuery     = "slow_db_query"
	ConsecutiveHTTP = "consecutive_http"
	LargePayload    = "large_http_payload"
	RenderBlocking  = "render_blocking_asset"
)

// Thresholds. They follow common practice: enough repetitions or time that fixing it is worth it.
const (
	nPlusOneMinCount      = 5
	nPlusOneMinTotalMs    = 50
	slowDBMinMs           = 1000
	consecutiveMinCount   = 3
	consecutiveMinEachMs  = 300
	consecutiveMinTotalMs = 2000
	largePayloadBytes     = 1 << 20
	renderBlockMinFCPMs   = 2000
	renderBlockMinMs      = 500
	renderBlockShareOfFCP = 0.33
	maxProblemSpans       = 20
)

// ProblemTitles names each kind as the issue title starts.
var ProblemTitles = map[string]string{
	NPlusOneDB:      "N+1 Query",
	SlowDBQuery:     "Slow DB Query",
	ConsecutiveHTTP: "Consecutive HTTP",
	LargePayload:    "Large HTTP payload",
	RenderBlocking:  "Render-blocking asset",
}

// Problem is one performance problem in a transaction.
type Problem struct {
	Kind        string
	Subject     string // what is slow: the query, the URLs, the asset
	Fingerprint []string
	Spans       []Span
	TotalMs     float64 // time spent in the problem spans
	Detail      string  // one sentence for the issue page
}

var (
	sqlString  = regexp.MustCompile(`'(?:[^']|'')*'`)
	sqlParam   = regexp.MustCompile(`\$\d+`)
	sqlNumber  = regexp.MustCompile(`\b\d+(?:\.\d+)?\b`)
	sqlInList  = regexp.MustCompile(`(?i)\bIN\s*\(\s*(?:%s|\?|:\w+)(?:\s*,\s*(?:%s|\?|:\w+))*\s*\)`)
	sqlSpace   = regexp.MustCompile(`\s+`)
	assetHash  = regexp.MustCompile(`([.-])[0-9a-f]{6,}(\.)`)
	pathNumber = regexp.MustCompile(`/\d+(/|$)`)
)

// NormalizeQuery turns literal values into placeholders, so repeated queries with different ids match.
func NormalizeQuery(q string) string {
	q = sqlString.ReplaceAllString(q, "%s")
	q = sqlParam.ReplaceAllString(q, "%s")
	q = sqlNumber.ReplaceAllString(q, "%s")
	q = sqlInList.ReplaceAllString(q, "IN (%s)")
	return strings.TrimSpace(sqlSpace.ReplaceAllString(q, " "))
}

// normalizeURL keeps scheme, host and path with ids replaced, for grouping.
func normalizeURL(raw string) string {
	method := ""
	if i := strings.IndexByte(raw, ' '); i > 0 && i < 8 { // "GET https://…"
		method, raw = raw[:i+1], raw[i+1:]
	}
	u, err := url.Parse(raw)
	if err != nil {
		return method + raw
	}
	p := PageName(u.Path)
	p = assetHash.ReplaceAllString(p, "$1*$2")
	for pathNumber.MatchString(p) {
		p = pathNumber.ReplaceAllString(p, "/:id$1")
	}
	if u.Host == "" {
		return method + p
	}
	return method + u.Scheme + "://" + u.Host + p // without query, fragment or credentials
}

func isDB(s Span) bool {
	return s.Op == "db" || strings.HasPrefix(s.Op, "db.") || s.Op == "sql.query"
}

func isHTTPClient(s Span) bool {
	return s.Op == "http.client" || s.Op == "http"
}

func isQuery(desc string) bool {
	d := strings.ToUpper(strings.TrimSpace(desc))
	for _, skip := range []string{"BEGIN", "COMMIT", "ROLLBACK", "SAVEPOINT", "RELEASE", "SET ", "SHOW ", "START TRANSACTION"} {
		if strings.HasPrefix(d, skip) {
			return false
		}
	}
	return d != ""
}

// sequential reports whether spans (sorted by start) mostly run one after another rather than at once.
func sequential(spans []Span) bool {
	overlaps := 0
	for i := 1; i < len(spans); i++ {
		if spans[i].StartMs < spans[i-1].StartMs+spans[i-1].DurationMs-1 {
			overlaps++
		}
	}
	return overlaps*4 <= len(spans) // at most a quarter run alongside the previous one
}

func total(spans []Span) float64 {
	var t float64
	for _, s := range spans {
		t += s.DurationMs
	}
	return t
}

func clipSpans(spans []Span) []Span {
	if len(spans) > maxProblemSpans {
		return spans[:maxProblemSpans]
	}
	return spans
}

func dataNumber(s Span, keys ...string) float64 {
	for _, k := range keys {
		if v, ok := s.Data[k]; ok {
			if f, err := strconv.ParseFloat(v, 64); err == nil {
				return f
			}
		}
	}
	return 0
}

// Detect finds performance problems in a stored transaction.
func Detect(t *Transaction) []Problem {
	var out []Problem
	spans := append([]Span(nil), t.Spans...)
	sort.SliceStable(spans, func(i, j int) bool { return spans[i].StartMs < spans[j].StartMs })

	// N+1: the same query run again and again, one after another, under one parent
	type group struct {
		parent, query string
	}
	groups := map[group][]Span{}
	var order []group
	for _, s := range spans {
		if !isDB(s) || !isQuery(s.Description) {
			continue
		}
		g := group{s.ParentID, NormalizeQuery(s.Description)}
		if _, seen := groups[g]; !seen {
			order = append(order, g)
		}
		groups[g] = append(groups[g], s)
	}
	reported := map[string]bool{}
	for _, g := range order {
		ss := groups[g]
		if len(ss) >= nPlusOneMinCount && total(ss) >= nPlusOneMinTotalMs && sequential(ss) && !reported[g.query] {
			reported[g.query] = true
			out = append(out, Problem{Kind: NPlusOneDB, Subject: g.query, Fingerprint: []string{"perf", NPlusOneDB, t.Name, g.query},
				Spans: clipSpans(ss), TotalMs: total(ss),
				Detail: fmt.Sprintf("The same query ran %d times one after another, taking %.0f ms in total. Load the rows in one query instead (a join, or WHERE … IN).", len(ss), total(ss))})
		}
	}

	// slow queries
	slow := map[string][]Span{}
	var slowOrder []string
	for _, s := range spans {
		if isDB(s) && isQuery(s.Description) && s.DurationMs >= slowDBMinMs {
			q := NormalizeQuery(s.Description)
			if _, seen := slow[q]; !seen {
				slowOrder = append(slowOrder, q)
			}
			slow[q] = append(slow[q], s)
		}
	}
	for _, q := range slowOrder {
		ss := slow[q]
		out = append(out, Problem{Kind: SlowDBQuery, Subject: q, Fingerprint: []string{"perf", SlowDBQuery, t.Name, q},
			Spans: clipSpans(ss), TotalMs: total(ss),
			Detail: fmt.Sprintf("This query took %.0f ms. Check its plan (EXPLAIN): a missing index is the usual cause.", ss[0].DurationMs)})
	}

	// consecutive HTTP: slow outgoing calls made one after another that could run in parallel
	var run []Span
	flush := func() {
		if len(run) >= consecutiveMinCount && total(run) >= consecutiveMinTotalMs {
			urls := make([]string, 0, len(run))
			seen := map[string]bool{}
			for _, s := range run {
				if u := normalizeURL(s.Description); !seen[u] {
					seen[u] = true
					urls = append(urls, u)
				}
			}
			fp := append([]string{"perf", ConsecutiveHTTP, t.Name}, urls...)
			out = append(out, Problem{Kind: ConsecutiveHTTP, Subject: strings.Join(urls, ", "), Fingerprint: fp, Spans: clipSpans(run), TotalMs: total(run),
				Detail: fmt.Sprintf("%d slow HTTP calls ran one after another, taking %.0f ms. If they don't depend on each other, make them at the same time.", len(run), total(run))})
		}
		run = nil
	}
	for _, s := range spans {
		if !isHTTPClient(s) {
			continue
		}
		if s.DurationMs < consecutiveMinEachMs {
			flush()
			continue
		}
		if len(run) > 0 {
			prev := run[len(run)-1]
			if s.StartMs < prev.StartMs+prev.DurationMs-1 { // overlaps: already parallel
				flush()
			}
		}
		run = append(run, s)
	}
	flush()

	// large payloads
	for _, s := range spans {
		if !isHTTPClient(s) && !strings.HasPrefix(s.Op, "resource.") {
			continue
		}
		size := dataNumber(s, "http.response_content_length", "http.decoded_response_content_length", "http.response_transfer_size", "http.response.body.size")
		if size >= largePayloadBytes {
			u := normalizeURL(s.Description)
			out = append(out, Problem{Kind: LargePayload, Subject: u, Fingerprint: []string{"perf", LargePayload, t.Name, u},
				Spans: []Span{s}, TotalMs: s.DurationMs,
				Detail: fmt.Sprintf("The response was %.1f MB. Compress it, paginate it, or send only the fields you need.", size/(1<<20))})
		}
	}

	// render-blocking assets: a stylesheet or script that held up the first paint
	if fcp, ok := t.Measurements["fcp"]; ok && fcp >= renderBlockMinFCPMs && t.Op == "pageload" {
		for _, s := range spans {
			if !strings.HasPrefix(s.Op, "resource.") {
				continue
			}
			status := s.Data["resource.render_blocking_status"]
			blocking := status == "blocking" || (status == "" && (s.Op == "resource.link" || s.Op == "resource.css"))
			end := s.StartMs + s.DurationMs
			if blocking && end <= fcp && s.DurationMs >= renderBlockMinMs && s.DurationMs >= fcp*renderBlockShareOfFCP {
				u := normalizeURL(s.Description)
				out = append(out, Problem{Kind: RenderBlocking, Subject: u, Fingerprint: []string{"perf", RenderBlocking, t.Name, u},
					Spans: []Span{s}, TotalMs: s.DurationMs,
					Detail: fmt.Sprintf("The page couldn't show anything until this file loaded (%.0f ms of a %.0f ms first paint). Load it with defer or async, inline what's critical, or make it smaller.", s.DurationMs, fcp)})
			}
		}
	}
	return out
}

// Event turns a problem into an event for the issue pipeline. Its id is derived from the transaction and
// the problem, so a resent transaction doesn't count twice.
func (p *Problem) Event(t *Transaction) map[string]any {
	title := ProblemTitles[p.Kind]
	h := sha1.Sum([]byte(t.ID.String() + "\x00" + strings.Join(p.Fingerprint, "\x00")))
	id := uuid.NewSHA1(uuid.NameSpaceOID, h[:])
	spans := make([]any, 0, len(p.Spans))
	for _, s := range p.Spans {
		spans = append(spans, map[string]any{"span_id": s.SpanID, "op": s.Op, "description": s.Description,
			"start_ms": s.StartMs, "duration_ms": s.DurationMs})
	}
	subject := p.Subject
	if len(subject) > 400 {
		subject = subject[:400] + "…"
	}
	ts := t.Start.Add(time.Duration(t.DurationMs * float64(time.Millisecond)))
	return map[string]any{
		"event_id":    hex.EncodeToString(id[:]),
		"level":       "warning",
		"logger":      "performance",
		"platform":    "other",
		"message":     title + ": " + subject,
		"transaction": t.Name,
		"release":     t.Release,
		"environment": t.Environment,
		"timestamp":   float64(ts.UnixMicro()) / 1e6,
		"fingerprint": anySlice(p.Fingerprint),
		"tags":        map[string]any{"performance.type": p.Kind, "transaction": t.Name},
		"contexts": map[string]any{
			"trace": map[string]any{"trace_id": t.TraceID, "span_id": t.SpanID, "op": t.Op},
			"performance": map[string]any{
				"type": p.Kind, "title": title, "subject": subject, "detail": p.Detail, "transaction": t.Name,
				"transaction_ms": t.DurationMs, "problem_ms": p.TotalMs, "span_count": len(p.Spans), "spans": spans,
			},
		},
	}
}

func anySlice(ss []string) []any {
	out := make([]any, len(ss))
	for i, s := range ss {
		out[i] = s
	}
	return out
}

// problemLimiter lets through at most one event per problem fingerprint and project every 10 seconds, so
// an N+1 on a busy endpoint becomes a counted issue without an event for every request.
type problemLimiter struct {
	mu   sync.Mutex
	last map[string]time.Time
}

var problemLimit = &problemLimiter{last: map[string]time.Time{}}

func (l *problemLimiter) allow(project uuid.UUID, fp []string, now time.Time) bool {
	key := project.String() + "\x00" + strings.Join(fp, "\x00")
	l.mu.Lock()
	defer l.mu.Unlock()
	if t, ok := l.last[key]; ok && now.Sub(t) < 10*time.Second {
		return false
	}
	if len(l.last) > 50_000 { // forget everything rather than grow without bound
		l.last = map[string]time.Time{}
	}
	l.last[key] = now
	return true
}
