package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
)

// demoCmd sends realistic sample data (errors, logs, transactions, cron
// check-ins) to a project through the public ingestion endpoints:
//
//	errorlens demo --dsn https://<key>@errors.example.com/1
func demoCmd(args []string) error {
	fs := flag.NewFlagSet("demo", flag.ContinueOnError)
	dsn := fs.String("dsn", "", "project DSN to send demo data to")
	platform := fs.String("platform", "python", "python | javascript")
	if err := fs.Parse(args); err != nil {
		return err
	}
	u, err := url.Parse(*dsn)
	if err != nil || u.User == nil || u.Host == "" {
		return errors.New("--dsn is required (copy it from the project page)")
	}
	key := u.User.Username()
	project := u.Path[strings.LastIndex(u.Path, "/")+1:]
	base := u.Scheme + "://" + u.Host + strings.TrimSuffix(u.Path[:strings.LastIndex(u.Path, "/")], "/")
	endpoint := fmt.Sprintf("%s/api/%s/envelope/", base, project)
	client := &http.Client{Timeout: 15 * time.Second}

	send := func(items ...any) error {
		var b bytes.Buffer
		b.WriteString("{}\n")
		for _, it := range items {
			payload, _ := json.Marshal(it)
			typ := "event"
			if m, ok := it.(map[string]any); ok {
				if t, ok := m["__type"].(string); ok {
					typ = t
					delete(m, "__type")
					payload, _ = json.Marshal(m)
				}
			}
			fmt.Fprintf(&b, "{\"type\":%q,\"length\":%d}\n", typ, len(payload))
			b.Write(payload)
			b.WriteString("\n")
		}
		req, _ := http.NewRequest(http.MethodPost, endpoint, &b)
		req.Header.Set("X-Sentry-Auth", "Sentry sentry_version=7, sentry_client=errorlens-demo/1.0, sentry_key="+key)
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		resp.Body.Close()
		if resp.StatusCode != 200 {
			return fmt.Errorf("server responded %d", resp.StatusCode)
		}
		return nil
	}

	now := time.Now()
	releases := []string{"shop@2.3.0", "shop@2.4.0", "shop@2.4.1"}
	users := []string{"u-1001", "u-1002", "u-1003", "u-1004", "u-1005", "u-1006"}
	envs := []string{"production", "production", "production", "staging"}
	pick := func(xs []string) string { return xs[rand.IntN(len(xs))] }
	sent := 0

	frames := func(inApp ...[4]string) []any {
		out := []any{}
		if *platform == "python" {
			out = append(out, map[string]any{"filename": "flask/app.py", "module": "flask.app", "function": "full_dispatch_request", "lineno": 867, "in_app": false})
		} else {
			out = append(out, map[string]any{"filename": "node_modules/react-dom/cjs/react-dom.production.js", "function": "commitRoot", "lineno": 1, "colno": 120554, "in_app": false})
		}
		for _, f := range inApp {
			out = append(out, map[string]any{"filename": f[0], "module": strings.TrimSuffix(strings.ReplaceAll(f[0], "/", "."), ".py"),
				"function": f[1], "lineno": 40 + rand.IntN(60), "in_app": true,
				"pre_context": []string{"    order = load_order(order_id)", "    items = order.items"}, "context_line": f[2],
				"post_context": []string{"    return render(total)", ""}, "vars": map[string]any{"order_id": 4000 + rand.IntN(999), "currency": "EUR", "api_key": "sk_live_51HxDemoKeyShouldBeFiltered"}})
		}
		return out
	}
	type errSpec struct {
		typ, value string
		frames     []any
		level      string
		weight     int
	}
	var specs []errSpec
	if *platform == "python" {
		specs = []errSpec{
			{"ZeroDivisionError", "division by zero", frames([4]string{"shop/pricing.py", "average_price", "    return total / len(items)"}), "error", 14},
			{"KeyError", "'shipping_address'", frames([4]string{"shop/checkout.py", "build_shipment", "    addr = payload['shipping_address']"}), "error", 9},
			{"psycopg.OperationalError", "connection to server at \"db.internal\" (10.0.0.5), port 5432 failed: timeout expired", frames([4]string{"shop/db.py", "connect", "    conn = psycopg.connect(DATABASE_URL)"}), "fatal", 4},
			{"PaymentDeclined", "card declined: insufficient_funds (order 4471)", frames([4]string{"shop/payments.py", "charge", "    raise PaymentDeclined(resp.code)"}), "warning", 6},
		}
	} else {
		specs = []errSpec{
			{"TypeError", "Cannot read properties of undefined (reading 'map')", frames([4]string{"src/components/Cart.tsx", "CartItems", "  return cart.items.map((i) => <Item key={i.id} {...i} />);"}), "error", 12},
			{"ChunkLoadError", "Loading chunk 742 failed.", frames([4]string{"src/routes/lazy.ts", "loadRoute", "  const mod = await import(`./pages/${name}`);"}), "error", 5},
			{"Error", "Request failed with status code 502", frames([4]string{"src/api/client.ts", "request", "  throw new Error(`Request failed with status code ${res.status}`);"}), "error", 7},
		}
	}

	for _, sp := range specs {
		for i := 0; i < sp.weight; i++ {
			traceID := strings.ReplaceAll(uuid.NewString(), "-", "")
			ev := map[string]any{
				"event_id":    strings.ReplaceAll(uuid.NewString(), "-", ""),
				"timestamp":   float64(now.Add(-time.Duration(rand.IntN(20*60)) * time.Minute).Unix()),
				"platform":    *platform,
				"level":       sp.level,
				"release":     pick(releases),
				"environment": pick(envs),
				"server_name": fmt.Sprintf("web-%d", 1+rand.IntN(3)),
				"user":        map[string]any{"id": pick(users), "ip_address": fmt.Sprintf("203.0.113.%d", rand.IntN(250))},
				"tags":        map[string]any{"region": pick([]string{"eu-west-1", "us-east-1"}), "feature": pick([]string{"checkout", "cart", "search"})},
				"exception":   map[string]any{"values": []any{map[string]any{"type": sp.typ, "value": sp.value, "stacktrace": map[string]any{"frames": sp.frames}, "mechanism": map[string]any{"type": "generic", "handled": rand.IntN(3) > 0}}}},
				"request":     map[string]any{"method": "POST", "url": "https://shop.example.com/api/checkout", "headers": map[string]any{"Authorization": "Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJkZW1vIn0.c2lnbmF0dXJl", "User-Agent": "Mozilla/5.0"}, "data": map[string]any{"card_number": "4242 4242 4242 4242", "quantity": 2}},
				"contexts":    map[string]any{"trace": map[string]any{"trace_id": traceID, "span_id": "a1b2c3d4e5f60718"}, "runtime": map[string]any{"name": map[bool]string{true: "CPython", false: "Chrome"}[*platform == "python"], "version": "3.12.4"}, "os": map[string]any{"name": "Linux", "version": "6.8"}},
				"breadcrumbs": map[string]any{"values": []any{
					map[string]any{"timestamp": float64(now.Unix() - 3), "category": "http", "type": "http", "data": map[string]any{"method": "GET", "url": "/api/cart", "status_code": 200}},
					map[string]any{"timestamp": float64(now.Unix() - 2), "category": "query", "message": "SELECT * FROM orders WHERE id = %s"},
					map[string]any{"timestamp": float64(now.Unix() - 1), "category": "auth", "message": "user signed in", "level": "info"},
				}},
			}
			start := ev["timestamp"].(float64) - 0.3 // the request began just before the error
			tx := map[string]any{"__type": "transaction", "type": "transaction", "event_id": strings.ReplaceAll(uuid.NewString(), "-", ""),
				"transaction": "POST /api/checkout", "start_timestamp": start, "timestamp": start + 0.3 + rand.Float64()*1.5,
				"release": ev["release"], "environment": ev["environment"],
				"contexts": map[string]any{"trace": map[string]any{"trace_id": traceID, "span_id": "a1b2c3d4e5f60718", "op": "http.server", "status": "internal_error"}},
				"spans": []any{
					map[string]any{"span_id": "b1", "parent_span_id": "a1b2c3d4e5f60718", "op": "db.query", "description": "SELECT * FROM orders WHERE id = $1", "start_timestamp": start + 0.01, "timestamp": start + 0.09},
					map[string]any{"span_id": "b2", "parent_span_id": "a1b2c3d4e5f60718", "op": "http.client", "description": "POST https://api.payments.example/charge", "start_timestamp": start + 0.1, "timestamp": start + 0.28},
				}}
			logItem := map[string]any{"__type": "log", "items": []any{
				map[string]any{"timestamp": start, "level": "info", "body": "checkout started", "trace_id": traceID, "attributes": map[string]any{"order_id": map[string]any{"value": 4000 + i, "type": "integer"}}},
				map[string]any{"timestamp": start + 0.2, "level": "error", "body": sp.typ + ": " + sp.value, "trace_id": traceID, "attributes": map[string]any{"service": map[string]any{"value": "shop-api", "type": "string"}}},
			}}
			if err := send(ev, tx, logItem); err != nil {
				return err
			}
			sent++
		}
	}

	// Healthy traffic for the performance page.
	routes := []struct {
		name string
		base float64
	}{{"GET /api/products", 0.04}, {"GET /api/cart", 0.07}, {"POST /api/cart/items", 0.12}, {"GET /api/search", 0.25}, {"POST /api/checkout", 0.6}}
	for i := 0; i < 120; i++ {
		r := routes[rand.IntN(len(routes))]
		start := float64(now.Add(-time.Duration(rand.IntN(3600))*time.Second).UnixMilli()) / 1000
		dur := r.base * (0.6 + rand.ExpFloat64())
		status := "ok"
		if rand.IntN(40) == 0 {
			status = "internal_error"
		}
		tx := map[string]any{"__type": "transaction", "type": "transaction", "event_id": strings.ReplaceAll(uuid.NewString(), "-", ""),
			"transaction": r.name, "start_timestamp": start, "timestamp": start + dur, "release": pick(releases), "environment": "production",
			"contexts": map[string]any{"trace": map[string]any{"trace_id": strings.ReplaceAll(uuid.NewString(), "-", ""), "span_id": "c0ffee0000000001", "op": "http.server", "status": status}},
			"spans":    []any{map[string]any{"span_id": "d1", "parent_span_id": "c0ffee0000000001", "op": "db.query", "description": "SELECT id, name, price FROM products WHERE active", "start_timestamp": start + dur*0.1, "timestamp": start + dur*0.6}}}
		if err := send(tx); err != nil {
			return err
		}
	}

	// Slow patterns for performance issues: an order list that loads each order's items one query at a
	// time, and a report with a slow query.
	for i := 0; i < 3; i++ {
		start := float64(now.Add(-time.Duration(rand.IntN(3000))*time.Second).UnixMilli()) / 1000
		var spans []any
		at := start + 0.005
		for j := 0; j < 12; j++ {
			d := 0.008 + rand.Float64()*0.006
			spans = append(spans, map[string]any{"span_id": fmt.Sprintf("e%02d", j), "parent_span_id": "c0ffee0000000002", "op": "db.query",
				"description":     fmt.Sprintf("SELECT id, sku, qty, price FROM order_items WHERE order_id = %d", 5000+rand.IntN(4000)),
				"start_timestamp": at, "timestamp": at + d})
			at += d + 0.001
		}
		spans = append(spans, map[string]any{"span_id": "f01", "parent_span_id": "c0ffee0000000002", "op": "db.query",
			"description":     "SELECT date_trunc('day', created_at), sum(total) FROM orders WHERE created_at > '2026-01-01' GROUP BY 1",
			"start_timestamp": at, "timestamp": at + 1.4})
		tx := map[string]any{"__type": "transaction", "type": "transaction", "event_id": strings.ReplaceAll(uuid.NewString(), "-", ""),
			"transaction": "GET /api/orders", "start_timestamp": start, "timestamp": at + 1.45, "release": pick(releases), "environment": "production",
			"contexts": map[string]any{"trace": map[string]any{"trace_id": strings.ReplaceAll(uuid.NewString(), "-", ""), "span_id": "c0ffee0000000002", "op": "http.server", "status": "ok"}},
			"spans":    spans}
		if err := send(tx); err != nil {
			return err
		}
	}

	// Backend requests over the last day using a cache, a payment API, a queue and a language model (Insights).
	for i := 0; i < 60; i++ {
		start := float64(now.Add(-time.Duration(rand.IntN(24*3600))*time.Second).UnixMilli()) / 1000
		at := start + 0.005
		var spans []any
		span := func(op, desc string, dur float64, data map[string]any) {
			spans = append(spans, map[string]any{"span_id": fmt.Sprintf("e%03d", len(spans)), "parent_span_id": "c0ffee0000000003", "op": op,
				"description": desc, "start_timestamp": at, "timestamp": at + dur, "data": data})
			at += dur + 0.002
		}
		user := 1000 + rand.IntN(50)
		span("cache.get", fmt.Sprintf("session:%d", user), 0.001+rand.Float64()*0.002,
			map[string]any{"cache.key": fmt.Sprintf("session:%d", user), "cache.hit": rand.IntN(5) > 0, "cache.item_size": 300 + rand.IntN(500), "cache.system": "redis"})
		span("db", fmt.Sprintf("SELECT id, email FROM users WHERE id = %d", user), 0.002+rand.Float64()*0.01, map[string]any{"db.system": "postgresql"})
		code := 200
		if rand.IntN(12) == 0 {
			code = 502
		}
		span("http.client", fmt.Sprintf("POST https://api.payments.example/v1/charges/%d", rand.IntN(99999)), 0.15+rand.ExpFloat64()*0.2,
			map[string]any{"http.response.status_code": code, "http.response_content_length": 800 + rand.IntN(400)})
		span("queue.publish", "emails", 0.003, map[string]any{"messaging.destination.name": "emails", "messaging.system": "redis"})
		model := pick([]string{"small-chat-1", "large-chat-2"})
		in, out := 300+rand.IntN(900), 50+rand.IntN(300)
		span("gen_ai.chat", "chat "+model, 0.4+rand.ExpFloat64()*0.8, map[string]any{"gen_ai.request.model": model, "gen_ai.system": "example-ai",
			"gen_ai.usage.input_tokens": in, "gen_ai.usage.output_tokens": out, "gen_ai.usage.cost": float64(in)*0.000001 + float64(out)*0.000004})
		tx := map[string]any{"__type": "transaction", "type": "transaction", "event_id": strings.ReplaceAll(uuid.NewString(), "-", ""),
			"transaction": "POST /api/checkout", "start_timestamp": start, "timestamp": at + 0.01, "release": pick(releases), "environment": "production",
			"contexts": map[string]any{"trace": map[string]any{"trace_id": strings.ReplaceAll(uuid.NewString(), "-", ""), "span_id": "c0ffee0000000003", "op": "http.server", "status": "ok"}},
			"spans":    spans}
		if err := send(tx); err != nil {
			return err
		}
	}

	// Browser page loads with web vitals over the last two weeks; checkout is slow and product pages shift.
	pages := []struct {
		path          string
		lcp, cls, inp float64
	}{{"/", 1400, 0.02, 120}, {"/products/%d", 2300, 0.18, 160}, {"/cart", 1900, 0.04, 210}, {"/checkout", 3600, 0.05, 420}}
	pageloads := 0
	for i := 0; i < 400; i++ {
		pg := pages[rand.IntN(len(pages))]
		path := pg.path
		if strings.Contains(path, "%d") {
			path = fmt.Sprintf(path, 1000+rand.IntN(9000))
		}
		start := float64(now.Add(-time.Duration(rand.IntN(14*24*3600))*time.Second).UnixMilli()) / 1000
		spread := func(base float64) float64 { return base * (0.45 + rand.ExpFloat64()*0.6) }
		lcp, fcp, ttfb := spread(pg.lcp), spread(pg.lcp*0.55), spread(pg.lcp*0.15)
		trace := strings.ReplaceAll(uuid.NewString(), "-", "")
		tx := map[string]any{"__type": "transaction", "type": "transaction", "event_id": strings.ReplaceAll(uuid.NewString(), "-", ""),
			"transaction": path, "start_timestamp": start, "timestamp": start + lcp/1000 + 0.4, "release": pick(releases), "environment": "production",
			"contexts": map[string]any{"trace": map[string]any{"trace_id": trace, "span_id": "a0a0a0a0a0a0a0a0", "op": "pageload", "status": "ok"}},
			"measurements": map[string]any{
				"lcp": map[string]any{"value": lcp, "unit": "millisecond"}, "fcp": map[string]any{"value": fcp, "unit": "millisecond"},
				"ttfb": map[string]any{"value": ttfb, "unit": "millisecond"}, "cls": map[string]any{"value": spread(pg.cls), "unit": ""},
			},
			"spans": []any{map[string]any{"span_id": "b1", "parent_span_id": "a0a0a0a0a0a0a0a0", "op": "browser", "description": "request", "start_timestamp": start + 0.01, "timestamp": start + ttfb/1000}}}
		items := []any{tx}
		if rand.IntN(3) > 0 { // INP, when the visitor interacted
			items = append(items, map[string]any{"__type": "span", "op": "ui.interaction.click", "description": "button", "start_timestamp": start + 3, "timestamp": start + 3.2,
				"release": tx["release"], "environment": "production", "data": map[string]any{"transaction": path},
				"measurements": map[string]any{"inp": map[string]any{"value": spread(pg.inp), "unit": "millisecond"}}})
		}
		if err := send(items...); err != nil {
			return err
		}
		pageloads++
	}

	// Cron monitors via check-ins with config (creates the monitors).
	for _, c := range []struct {
		slug, sched string
		status      string
	}{{"nightly-invoices", "0 2 * * *", "ok"}, {"sync-inventory", "*/15 * * * *", "error"}} {
		ci := map[string]any{"__type": "check_in", "check_in_id": uuid.NewString(), "monitor_slug": c.slug, "status": c.status, "duration": 4.2,
			"monitor_config": map[string]any{"schedule": map[string]any{"type": "crontab", "value": c.sched}, "checkin_margin": 5, "max_runtime": 30, "timezone": "UTC"}}
		if err := send(ci); err != nil {
			return err
		}
	}

	// Release health: server-style session counts per hour for the last two weeks. The newest release is
	// taking over, and the middle one crashes more often.
	crashRate := map[string]float64{"shop@2.3.0": 0.004, "shop@2.4.0": 0.021, "shop@2.4.1": 0.002}
	sessions := 0
	for h := 14 * 24; h >= 0; h-- {
		started := now.Add(-time.Duration(h) * time.Hour).UTC().Truncate(time.Hour)
		age := float64(h) / 24 // days ago
		share := map[string]float64{
			"shop@2.3.0": max(0.05, min(1, (age-6)/4)),
			"shop@2.4.0": max(0, min(1, (10-age)/4)) * max(0.1, min(1, (age-1)/2)),
			"shop@2.4.1": max(0, min(1, (3-age)/2)),
		}
		var aggs []any
		for _, rel := range releases {
			n := int(share[rel] * float64(20+rand.IntN(25)))
			if n == 0 {
				continue
			}
			crashed := 0
			for i := 0; i < n; i++ {
				if rand.Float64() < crashRate[rel] {
					crashed++
				}
			}
			errored := n / 25
			sessions += n
			at := started.Format(time.RFC3339)
			user := func() string { return fmt.Sprintf("user-%d", rand.IntN(5000)) }
			rows := []any{}
			for i := 0; i < crashed; i++ {
				rows = append(rows, map[string]any{"started": at, "did": user(), "crashed": 1})
			}
			rest := n - crashed - errored
			for i := 0; i < 8 && rest > 1; i++ { // some sessions from known users
				rows = append(rows, map[string]any{"started": at, "did": user(), "exited": 1})
				rest--
			}
			rows = append(rows, map[string]any{"started": at, "exited": rest, "errored": errored})
			aggs = append(aggs, map[string]any{"__type": "sessions", "attrs": map[string]any{"release": rel, "environment": "production"},
				"aggregates": rows})
		}
		if len(aggs) > 0 {
			if err := send(aggs...); err != nil {
				return err
			}
		}
	}

	fmt.Printf("Sent %d errors with traces and logs, %d transactions, %d page loads with web vitals, %d sessions and 2 cron check-ins to project %s.\n",
		sent, 120, pageloads, sessions, project)
	return nil
}
