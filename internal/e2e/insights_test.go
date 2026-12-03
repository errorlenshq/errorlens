package e2e

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/errorlenshq/errorlens/internal/perf"
)

func TestInsights(t *testing.T) {
	a := newApp(t, false)
	a.worker.Handle(perf.JobKind, perf.Store(a.db))
	key, seq := a.bootstrap("python")
	auth := map[string]string{"X-ErrorLens-Key": key}
	now := float64(time.Now().Unix())

	span := func(id, op, desc string, start, dur float64, data string) string {
		return fmt.Sprintf(`{"span_id":"%s","parent_span_id":"a1a1a1a1a1a1a1a1","op":"%s","description":%q,"start_timestamp":%f,"timestamp":%f,"data":{%s}}`,
			id, op, desc, now+start, now+start+dur, data)
	}
	send := func(eventID int, name string, spans ...string) {
		t.Helper()
		payload := fmt.Sprintf(`{"type":"transaction","event_id":"%032x","transaction":"%s","start_timestamp":%f,"timestamp":%f,
			"contexts":{"trace":{"trace_id":"%032x","span_id":"a1a1a1a1a1a1a1a1","op":"http.server"}},"spans":[%s]}`,
			eventID, name, now, now+2, eventID, strings.Join(spans, ","))
		env := fmt.Sprintf("{}\n{\"type\":\"transaction\",\"length\":%d}\n%s\n", len(payload), payload)
		if code, b := a.req("POST", "/api/"+seq+"/envelope/", []byte(env), auth); code != 200 {
			t.Fatalf("envelope = %d %s", code, b)
		}
	}
	send(1, "GET /orders",
		span("s1", "db", "SELECT * FROM orders WHERE id = 7", 0, 0.1, `"db.system":"postgresql"`),
		span("s2", "db", "SELECT * FROM orders WHERE id = 8", 0.1, 0.3, `"db.system":"postgresql"`),
		span("s3", "db", "BEGIN", 0.4, 0.01, ""),
		span("s4", "http.client", "GET https://api.stripe.test/v1/charges/123?x=1", 0.5, 0.2, `"http.response.status_code":502`),
		span("s5", "cache.get", "user:42", 0.7, 0.001, `"cache.hit":true,"cache.item_size":100`),
		span("s6", "cache.get", "user:43", 0.71, 0.001, `"cache.hit":false`),
		span("s7", "queue.publish", "emails", 0.72, 0.005, `"messaging.destination.name":"emails","messaging.system":"redis"`),
		span("s8", "gen_ai.chat", "chat", 0.8, 1.0, `"gen_ai.request.model":"model-a","gen_ai.system":"acme","gen_ai.usage.input_tokens":120,"gen_ai.usage.output_tokens":30,"gen_ai.usage.cost":0.002`),
	)
	send(1, "GET /orders") // a resend counts nothing
	send(2, "GET /invoices", span("s1", "db", "SELECT * FROM orders WHERE id = 9", 0, 0.2, `"db.system":"postgresql"`))
	a.drain()

	type totals struct {
		Count, Errors, Hits, Reads, Bytes, TokensIn, TokensOut int64
		SumMs, AvgMs, P95, Cost                                float64
	}
	type resp struct {
		Totals  totals
		Systems []string
		Groups  []struct {
			Group, System string
			totals
		}
		Transactions []struct {
			Transaction, SampleTrace string
			Count                    int64
		}
	}
	get := func(module, extra string) resp {
		t.Helper()
		code, b := a.req("GET", "/api/0/organizations/acme/insights/"+module+"?period=24h"+extra, nil, nil)
		if code != 200 {
			t.Fatalf("%s = %d %s", module, code, b)
		}
		var r resp
		json.Unmarshal(b, &r)
		return r
	}
	db := get("db", "")
	if db.Totals.Count != 3 || len(db.Groups) != 1 || db.Groups[0].Group != "SELECT * FROM orders WHERE id = %s" ||
		db.Groups[0].System != "postgresql" || db.Totals.P95 < 250 || len(db.Systems) != 1 {
		t.Errorf("db = %+v", db)
	}
	detail := get("db", "&group="+url.QueryEscape(db.Groups[0].Group))
	if len(detail.Transactions) != 2 || detail.Transactions[0].Transaction != "GET /orders" || detail.Transactions[0].Count != 2 ||
		detail.Transactions[0].SampleTrace != fmt.Sprintf("%032x", 1) {
		t.Errorf("db detail = %+v", detail.Transactions)
	}
	if h := get("http", ""); h.Totals.Count != 1 || h.Totals.Errors != 1 || h.Groups[0].Group != "GET https://api.stripe.test/v1/charges/:id" ||
		h.Groups[0].System != "api.stripe.test" {
		t.Errorf("http = %+v", h)
	}
	if c := get("cache", ""); c.Totals.Reads != 2 || c.Totals.Hits != 1 || c.Totals.Bytes != 100 || c.Groups[0].Group != "user:*" {
		t.Errorf("cache = %+v", c)
	}
	if q := get("queue", ""); q.Totals.Count != 1 || q.Totals.Reads != 0 || q.Groups[0].Group != "emails" {
		t.Errorf("queue = %+v", q)
	}
	if ai := get("ai", ""); ai.Totals.TokensIn != 120 || ai.Totals.TokensOut != 30 || ai.Totals.Cost != 0.002 || ai.Groups[0].Group != "model-a" ||
		ai.Groups[0].System != "acme" {
		t.Errorf("ai = %+v", ai)
	}
	if code, _ := a.req("GET", "/api/0/organizations/acme/insights/nope", nil, nil); code != 404 {
		t.Errorf("unknown module = %d", code)
	}
}
