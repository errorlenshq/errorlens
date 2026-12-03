package e2e

import (
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"testing"
	"time"

	"github.com/errorlenshq/errorlens/internal/perf"
)

func TestWebVitals(t *testing.T) {
	a := newApp(t, false)
	a.worker.Handle(perf.JobKind, perf.Store(a.db))
	key, seq := a.bootstrap("javascript")
	viewer := a.join("viewer@example.com", "viewer")
	auth := map[string]string{"X-ErrorLens-Key": key}
	now := float64(time.Now().Unix())

	pageload := func(i int, path string, lcp, cls float64) string {
		return fmt.Sprintf(`{"type":"transaction","event_id":"%032x","transaction":"%s","start_timestamp":%f,"timestamp":%f,
			"release":"web@1","environment":"production",
			"contexts":{"trace":{"trace_id":"%032x","span_id":"a1a1a1a1a1a1a1a1","op":"pageload","data":{"ttfb_ms":120}}},
			"measurements":{"lcp":{"value":%f,"unit":"millisecond"},"fcp":{"value":900,"unit":"millisecond"},"cls":{"value":%f,"unit":""}}}`,
			i, path, now, now+1.5, i, lcp, cls)
	}
	send := func(typ, payload string, header string) {
		t.Helper()
		env := header + "\n" + fmt.Sprintf(`{"type":%q,"length":%d}`, typ, len(payload)) + "\n" + payload + "\n"
		if code, b := a.req("POST", "/api/"+seq+"/envelope/", []byte(env), auth); code != 200 {
			t.Fatalf("envelope = %d %s", code, b)
		}
	}
	// /checkout: 4 page loads (one sent twice), LCP 1.0s, 2.0s, 3.0s, 6.0s; product pages with ids are one page
	lcps := []float64{1000, 2000, 3000, 6000}
	for i, lcp := range lcps {
		send("transaction", pageload(i+1, "/checkout", lcp, 0.02), "{}")
	}
	send("transaction", pageload(4, "/checkout", 6000, 0.02), "{}") // an SDK resend: not counted again
	send("transaction", pageload(10, "/products/1832", 1500, 0.3), "{}")
	send("transaction", pageload(11, "/products/77?ref=mail", 1600, 0.3), "{}")
	// INP arrives later as a standalone span, its page in the envelope's trace header
	inp := fmt.Sprintf(`{"op":"ui.interaction.click","description":"button.pay","start_timestamp":%f,"timestamp":%f,
		"measurements":{"inp":{"value":350,"unit":"millisecond"}}}`, now, now+0.35)
	send("span", inp, `{"trace":{"trace_id":"00000000000000000000000000000001","transaction":"/checkout","release":"web@1","environment":"production"}}`)
	// a span without vitals is not stored anywhere
	send("span", `{"op":"db","description":"SELECT 1","start_timestamp":1,"timestamp":2}`, "{}")
	a.drain()

	type stat struct {
		P75             float64
		Count           int64
		Good, Meh, Poor float64
	}
	type summary struct {
		Vitals    map[string]*stat
		Score     *float64
		Pageloads int64
	}
	var res struct {
		Overall summary
		Pages   []struct {
			Project, Page string
			summary
		}
		Series []struct {
			Day string
			P75 map[string]float64
		}
		Environments []string
	}
	get := func(query string) {
		t.Helper()
		code, b := a.req("GET", "/api/0/organizations/acme/web-vitals?"+query, nil, nil)
		if code != 200 {
			t.Fatalf("web-vitals = %d %s", code, b)
		}
		res.Pages = nil
		json.Unmarshal(b, &res)
	}
	within := func(got, want float64) bool { return math.Abs(got-want)/want < 0.06 }

	get("period=7d")
	if res.Overall.Pageloads != 6 || res.Overall.Vitals["lcp"].Count != 6 || res.Overall.Vitals["inp"].Count != 1 {
		t.Fatalf("overall = %+v", res.Overall)
	}
	if len(res.Pages) != 2 || res.Pages[0].Page != "/checkout" || res.Pages[1].Page != "/products/:id" {
		t.Fatalf("pages = %+v", res.Pages)
	}
	co := res.Pages[0]
	// p75 of 1s, 2s, 3s, 6s is the third value
	if !within(co.Vitals["lcp"].P75, 3000) || !within(co.Vitals["inp"].P75, 350) || !within(co.Vitals["ttfb"].P75, 120) {
		t.Errorf("checkout p75 = lcp %v inp %v ttfb %v", co.Vitals["lcp"].P75, co.Vitals["inp"].P75, co.Vitals["ttfb"].P75)
	}
	if l := co.Vitals["lcp"]; l.Good != 50 || l.Meh != 25 || l.Poor != 25 {
		t.Errorf("checkout lcp ratings = %+v", l)
	}
	if co.Score == nil || *co.Score <= 0 || *co.Score >= 100 {
		t.Errorf("score = %v", co.Score)
	}
	if pr := res.Pages[1]; pr.Pageloads != 2 || pr.Vitals["cls"].Poor != 100 {
		t.Errorf("product page = %+v", pr)
	}
	if len(res.Series) < 8 || len(res.Environments) != 1 || res.Environments[0] != "production" {
		t.Errorf("series %d days, environments %v", len(res.Series), res.Environments)
	}
	// one page; an environment with no data
	get("period=7d&page=" + url.QueryEscape("/checkout"))
	if res.Overall.Pageloads != 4 || len(res.Pages) != 0 {
		t.Errorf("one page = %+v / %+v", res.Overall, res.Pages)
	}
	get("period=7d&environment=staging")
	if res.Overall.Pageloads != 0 || res.Overall.Score != nil || len(res.Pages) != 0 {
		t.Errorf("staging = %+v", res.Overall)
	}

	// the slowest page loads, to open their traces; the transaction name is the grouped page
	code, b := a.req("GET", "/api/0/organizations/acme/web-vitals/pageloads?project=web&page="+url.QueryEscape("/checkout")+"&sort=lcp", nil, nil)
	var loads []struct {
		TraceID      string
		Measurements map[string]float64
	}
	json.Unmarshal(b, &loads)
	if code != 200 || len(loads) != 4 || loads[0].Measurements["lcp"] != 6000 || loads[3].Measurements["lcp"] != 1000 {
		t.Errorf("page loads = %d %s", code, b)
	}
	_, b = a.req("GET", "/api/0/organizations/acme/web-vitals/pageloads?project=web&page="+url.QueryEscape("/products/:id"), nil, nil)
	json.Unmarshal(b, &loads)
	if len(loads) != 2 {
		t.Errorf("product page loads = %s", b)
	}
	if code, _ := a.req("GET", "/api/0/organizations/acme/web-vitals/pageloads?project=web", nil, nil); code != 400 {
		t.Errorf("no page = %d", code)
	}
	// the trace shows the page load's vitals
	_, b = a.req("GET", "/api/0/organizations/acme/traces/"+loads[0].TraceID, nil, nil)
	var trace struct {
		Transactions []struct {
			Name         string
			Measurements map[string]float64
		}
	}
	json.Unmarshal(b, &trace)
	if len(trace.Transactions) != 1 || trace.Transactions[0].Name != "/products/:id" || trace.Transactions[0].Measurements["cls"] != 0.3 {
		t.Errorf("trace = %s", b)
	}
	// the span without vitals and the INP span made no transactions
	_, b = a.req("GET", "/api/0/organizations/acme/performance?period=24h", nil, nil)
	var perfRows []struct {
		Name  string
		Count int
	}
	json.Unmarshal(b, &perfRows)
	if len(perfRows) != 2 {
		t.Errorf("performance = %s", b)
	}

	if code, _ := viewer.req("GET", "/api/0/organizations/acme/web-vitals?period=30d", nil); code != 200 {
		t.Errorf("viewer = %d", code)
	}
	if code, _ := a.req("GET", "/api/0/organizations/acme/web-vitals?environment="+url.QueryEscape(string(make([]byte, 65))), nil, nil); code != 400 {
		t.Errorf("long environment = %d", code)
	}
}
