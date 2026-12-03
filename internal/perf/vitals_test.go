package perf

import (
	"math"
	"testing"
)

func TestVitalScore(t *testing.T) {
	lcp := VitalByKey("lcp")
	// the curve's control points: p10 scores 90, the median 50
	if s := lcp.Score(2500); math.Abs(s-90) > 0.01 {
		t.Errorf("score(p10) = %v", s)
	}
	if s := lcp.Score(4000); math.Abs(s-50) > 0.01 {
		t.Errorf("score(median) = %v", s)
	}
	if lcp.Score(500) < 99 || lcp.Score(20000) > 2 || lcp.Score(0) != 100 {
		t.Errorf("scores: %v %v %v", lcp.Score(500), lcp.Score(20000), lcp.Score(0))
	}
	if lcp.Rating(2500) != "good" || lcp.Rating(3000) != "meh" || lcp.Rating(4001) != "poor" {
		t.Error("ratings")
	}
	var weights float64
	for _, v := range Vitals {
		weights += v.Weight
	}
	if weights != 100 {
		t.Errorf("weights add up to %v", weights)
	}
	// missing vitals are left out and the rest re-weighted
	all := PerformanceScore(map[string]float64{"lcp": 2500, "fcp": 1800, "cls": 0.1, "ttfb": 800, "inp": 200})
	noINP := PerformanceScore(map[string]float64{"lcp": 2500, "fcp": 1800, "cls": 0.1, "ttfb": 800})
	if all == nil || noINP == nil || math.Abs(*all-90) > 0.01 || math.Abs(*noINP-90) > 0.01 {
		t.Errorf("score = %v / %v", all, noINP)
	}
	if PerformanceScore(nil) != nil {
		t.Error("score of nothing")
	}
}

func TestVitalBuckets(t *testing.T) {
	for _, c := range []struct {
		key string
		x   float64
	}{{"lcp", 2500}, {"lcp", 2}, {"lcp", 59000}, {"cls", 0.12}, {"cls", 0.004}, {"ttfb", 333}} {
		got := BucketValue(c.key, Bucket(c.key, c.x))
		if math.Abs(got-c.x)/c.x > 0.06 {
			t.Errorf("%s %v -> bucket value %v", c.key, c.x, got)
		}
	}
	if Bucket("cls", 0) != 0 || BucketValue("cls", 0) != 0 || Bucket("lcp", 0.4) != 0 {
		t.Error("zero bucket")
	}
}

func TestMeasurementsFromEvent(t *testing.T) {
	ev := map[string]any{"measurements": map[string]any{
		"lcp":  map[string]any{"value": 1830.5, "unit": "millisecond"},
		"fcp":  map[string]any{"value": 0.9, "unit": "second"},
		"cls":  map[string]any{"value": 0.03},
		"fp":   map[string]any{"value": 100.0}, // not a vital we keep
		"ttfb": map[string]any{"value": -5.0},  // impossible
		"inp":  "bad",
	}}
	m := measurementsFromEvent(ev, map[string]any{"web_vital.lcp": 9999.0, "ttfb_ms": 210.0})
	if m["lcp"] != 1830.5 || m["fcp"] != 900 || m["cls"] != 0.03 || m["ttfb"] != 210 || len(m) != 4 {
		t.Errorf("measurements = %v", m)
	}
	// our SDK's earlier form
	m = measurementsFromEvent(map[string]any{}, map[string]any{"web_vital.lcp": 1200.0, "web_vital.cls": 0.2, "web_vital.fcp": 800.0, "ttfb_ms": 90.0})
	if m["lcp"] != 1200 || m["cls"] != 0.2 || m["ttfb"] != 90 {
		t.Errorf("sdk measurements = %v", m)
	}
}

func TestFromSpanItem(t *testing.T) {
	header := map[string]any{"trace": map[string]any{"release": "web@3", "environment": "staging", "trace_id": "abc", "transaction": "/orders/1832"}}
	tx := FromSpanItem([]byte(`{"op":"ui.interaction.click","description":"button.pay","start_timestamp":1714560000.5,
		"measurements":{"inp":{"value":312,"unit":"millisecond"}},"data":{}}`), header)
	if tx == nil || !tx.VitalsOnly || tx.Name != "/orders/:id" || tx.Release != "web@3" || tx.Environment != "staging" || tx.Measurements["inp"] != 312 {
		t.Fatalf("span = %+v", tx)
	}
	if FromSpanItem([]byte(`{"op":"db","measurements":{}}`), header) != nil {
		t.Error("span without vitals kept")
	}
	if FromSpanItem([]byte(`{"measurements":{"inp":{"value":10}}}`), nil) != nil {
		t.Error("span without a page kept")
	}
}

func TestPageName(t *testing.T) {
	for in, want := range map[string]string{
		"/orders/1832":                                 "/orders/:id",
		"/orders/1832/items?tab=2#x":                   "/orders/:id/items",
		"/u/6f1c2a6e-3b7d-4c51-9a55-0c2f5e8a9b11/edit": "/u/:id/edit",
		"/files/a3f09c21d4e5":                          "/files/:id",
		"/share/k8Qz2mP0aLx91bNe":                      "/share/:id",
		"/blog/how-to-set-up-alerts":                   "/blog/how-to-set-up-alerts",
		"/cafe/deadbeef":                               "/cafe/deadbeef",
		"/v2/products":                                 "/v2/products",
		"/":                                            "/",
		"orders.show":                                  "orders.show",
		"/docs/release-health/":                        "/docs/release-health/",
		"/users/ann@example.com":                       "/users/ann@example.com",
	} {
		if got := PageName(in); got != want {
			t.Errorf("PageName(%q) = %q, want %q", in, got, want)
		}
	}
}
