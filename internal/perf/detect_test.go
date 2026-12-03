package perf

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func kinds(ps []Problem) string {
	var k []string
	for _, p := range ps {
		k = append(k, p.Kind)
	}
	return strings.Join(k, ",")
}

func TestNormalizeQuery(t *testing.T) {
	for in, want := range map[string]string{
		"SELECT * FROM items WHERE order_id = 42":            "SELECT * FROM items WHERE order_id = %s",
		"SELECT * FROM items WHERE id IN (1, 2, 3)":          "SELECT * FROM items WHERE id IN (%s)",
		"SELECT * FROM t WHERE name = 'O''Brien' AND x = $1": "SELECT * FROM t WHERE name = %s AND x = %s",
		"select  *\n from t2 where a = ? and b in (?, ?)":    "select * from t2 where a = ? and b IN (%s)",
		"UPDATE users SET seen = 1.5 WHERE id = $12":         "UPDATE users SET seen = %s WHERE id = %s",
	} {
		if got := NormalizeQuery(in); got != want {
			t.Errorf("NormalizeQuery(%q) = %q, want %q", in, got, want)
		}
	}
}

func tx(op string, spans ...Span) *Transaction {
	return &Transaction{ID: uuid.New(), TraceID: "t1", SpanID: "root", Name: "GET /orders", Op: op, DurationMs: 3000, Spans: spans}
}

func TestDetectNPlusOne(t *testing.T) {
	var spans []Span
	for i := 0; i < 8; i++ {
		spans = append(spans, Span{SpanID: fmt.Sprint(i), ParentID: "root", Op: "db", StartMs: float64(i * 12), DurationMs: 10,
			Description: fmt.Sprintf("SELECT * FROM items WHERE order_id = %d", i)})
	}
	ps := Detect(tx("http.server", spans...))
	if kinds(ps) != NPlusOneDB || ps[0].Subject != "SELECT * FROM items WHERE order_id = %s" || ps[0].TotalMs != 80 || len(ps[0].Spans) != 8 {
		t.Fatalf("problems = %+v", ps)
	}
	if fp := ps[0].Fingerprint; len(fp) != 4 || fp[2] != "GET /orders" {
		t.Errorf("fingerprint = %v", fp)
	}
	// not a problem: too few, too fast, or run in parallel
	if ps := Detect(tx("http.server", spans[:4]...)); len(ps) != 0 {
		t.Errorf("4 queries = %v", kinds(ps))
	}
	fast := append([]Span(nil), spans...)
	for i := range fast {
		fast[i].DurationMs = 2
	}
	if ps := Detect(tx("http.server", fast...)); len(ps) != 0 {
		t.Errorf("fast queries = %v", kinds(ps))
	}
	parallel := append([]Span(nil), spans...)
	for i := range parallel {
		parallel[i].StartMs = 5
	}
	if ps := Detect(tx("http.server", parallel...)); len(ps) != 0 {
		t.Errorf("parallel queries = %v", kinds(ps))
	}
	// transaction statements don't count
	var begins []Span
	for i := 0; i < 8; i++ {
		begins = append(begins, Span{ParentID: "root", Op: "db", StartMs: float64(i * 12), DurationMs: 10, Description: "BEGIN"})
	}
	if ps := Detect(tx("http.server", begins...)); len(ps) != 0 {
		t.Errorf("BEGINs = %v", kinds(ps))
	}
}

func TestDetectSlowQueryAndHTTP(t *testing.T) {
	ps := Detect(tx("http.server",
		Span{Op: "db.sql.query", Description: "SELECT * FROM orders WHERE created_at > '2024-01-01'", StartMs: 0, DurationMs: 1500},
		Span{Op: "db", Description: "SELECT 1", StartMs: 1600, DurationMs: 900},
		// three slow calls in a row, then one that overlaps (parallel), then a fast one
		Span{Op: "http.client", Description: "GET https://api.example.com/users/12?x=1", StartMs: 2600, DurationMs: 700},
		Span{Op: "http.client", Description: "GET https://api.example.com/orders/12", StartMs: 3310, DurationMs: 800},
		Span{Op: "http.client", Description: "GET https://pay.example.com/v1/charges", StartMs: 4120, DurationMs: 900},
	))
	if kinds(ps) != SlowDBQuery+","+ConsecutiveHTTP {
		t.Fatalf("problems = %v", kinds(ps))
	}
	if ps[0].Subject != "SELECT * FROM orders WHERE created_at > %s" {
		t.Errorf("slow query subject = %q", ps[0].Subject)
	}
	if ps[1].Subject != "GET https://api.example.com/users/:id, GET https://api.example.com/orders/:id, GET https://pay.example.com/v1/charges" || ps[1].TotalMs != 2400 {
		t.Errorf("consecutive = %q %v", ps[1].Subject, ps[1].TotalMs)
	}
	// the same calls made at once are fine
	ps = Detect(tx("http.server",
		Span{Op: "http.client", Description: "GET https://a.example.com/", StartMs: 0, DurationMs: 900},
		Span{Op: "http.client", Description: "GET https://b.example.com/", StartMs: 10, DurationMs: 900},
		Span{Op: "http.client", Description: "GET https://c.example.com/", StartMs: 20, DurationMs: 900},
	))
	if len(ps) != 0 {
		t.Errorf("parallel calls = %v", kinds(ps))
	}
}

func TestDetectPayloadAndRenderBlocking(t *testing.T) {
	pl := tx("pageload",
		Span{Op: "http.client", Description: "GET https://api.example.com/export", DurationMs: 400, Data: map[string]string{"http.response_content_length": "3145728"}},
		Span{Op: "resource.link", Description: "https://cdn.example.com/app.4f2a9c1e.css", StartMs: 50, DurationMs: 1600},
		Span{Op: "resource.script", Description: "https://cdn.example.com/late.js", StartMs: 2600, DurationMs: 900}, // after the first paint
		Span{Op: "resource.script", Description: "https://cdn.example.com/async.js", StartMs: 40, DurationMs: 1500,
			Data: map[string]string{"resource.render_blocking_status": "non-blocking"}},
	)
	pl.Measurements = map[string]float64{"fcp": 2500}
	ps := Detect(pl)
	if kinds(ps) != LargePayload+","+RenderBlocking {
		t.Fatalf("problems = %v", kinds(ps))
	}
	if ps[1].Subject != "https://cdn.example.com/app.*.css" {
		t.Errorf("asset = %q", ps[1].Subject)
	}
	// a fast first paint has nothing worth fixing
	pl.Measurements["fcp"] = 1200
	if k := kinds(Detect(pl)); k != LargePayload {
		t.Errorf("fast page = %v", k)
	}
}

func TestProblemEvent(t *testing.T) {
	var spans []Span
	for i := 0; i < 6; i++ {
		spans = append(spans, Span{SpanID: fmt.Sprint(i), ParentID: "root", Op: "db", StartMs: float64(i * 20), DurationMs: 15,
			Description: fmt.Sprintf("SELECT name FROM users WHERE id = %d", i)})
	}
	tr := tx("http.server", spans...)
	tr.Release, tr.Environment = "api@1", "production"
	p := Detect(tr)[0]
	ev := p.Event(tr)
	if ev["message"] != "N+1 Query: SELECT name FROM users WHERE id = %s" || ev["transaction"] != "GET /orders" || ev["level"] != "warning" {
		t.Errorf("event = %v", ev)
	}
	// the same transaction and problem always give the same event id
	if p.Event(tr)["event_id"] != ev["event_id"] || Detect(tx("http.server", spans...))[0].Event(tx("x"))["event_id"] == ev["event_id"] {
		t.Error("event ids")
	}
	perfCtx := ev["contexts"].(map[string]any)["performance"].(map[string]any)
	if perfCtx["span_count"] != 6 || perfCtx["problem_ms"] != 90.0 {
		t.Errorf("context = %v", perfCtx)
	}
}

func TestProblemLimiter(t *testing.T) {
	l := &problemLimiter{last: map[string]time.Time{}}
	p := uuid.New()
	now := time.Now()
	if !l.allow(p, []string{"a"}, now) || l.allow(p, []string{"a"}, now.Add(time.Second)) || !l.allow(p, []string{"b"}, now) {
		t.Error("limiter within 10s")
	}
	if !l.allow(p, []string{"a"}, now.Add(11*time.Second)) || !l.allow(uuid.New(), []string{"a"}, now) {
		t.Error("limiter after 10s / other project")
	}
}
