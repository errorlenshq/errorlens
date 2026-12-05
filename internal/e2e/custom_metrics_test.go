package e2e

import (
	"encoding/json"
	"fmt"
	"net/url"
	"testing"
	"time"

	"github.com/errorlenshq/errorlens/internal/custommetrics"
)

func TestCustomMetrics(t *testing.T) {
	a := newApp(t, false)
	a.worker.Handle(custommetrics.JobKind, custommetrics.Store(a.db))
	key, seq := a.bootstrap("python")
	auth := map[string]string{"X-ErrorLens-Key": key}
	ts := time.Now().Unix()
	send := func(lines string) {
		t.Helper()
		env := fmt.Sprintf("{}\n{\"type\":\"statsd\",\"length\":%d}\n%s\n", len(lines), lines)
		if code, b := a.req("POST", "/api/"+seq+"/envelope/", []byte(env), auth); code != 200 {
			t.Fatalf("envelope = %d %s", code, b)
		}
	}
	send(fmt.Sprintf("orders.placed@none:1:1:1|c|#region:eu|T%d\norders.placed@none:2|c|#region:us|T%d\ncheckout.latency@millisecond:100:200:300:400|d|#region:eu|T%d", ts, ts, ts))
	send(fmt.Sprintf("orders.placed@none:4|c|#region:eu|T%d\nqueue.depth:5|g|T%d\nqueue.depth:9|g|T%d", ts, ts, ts+1))
	a.drain()

	code, b := a.req("GET", "/api/0/organizations/acme/metrics", nil, nil)
	var names []struct{ Name, Type, Unit string }
	json.Unmarshal(b, &names)
	if code != 200 || len(names) != 3 || names[0].Name != "checkout.latency" || names[0].Type != "d" || names[2].Unit != "" {
		t.Fatalf("metrics = %d %s", code, b)
	}
	type series struct {
		Group  string
		Value  *float64
		Points []struct{ Value *float64 }
	}
	query := func(q string) (int, []series, []string) {
		code, b := a.req("GET", "/api/0/organizations/acme/metrics/query?"+q, nil, nil)
		var out struct {
			Series  []series
			TagKeys []string
		}
		json.Unmarshal(b, &out)
		return code, out.Series, out.TagKeys
	}
	val := func(s series) float64 {
		if s.Value == nil {
			return -1
		}
		return *s.Value
	}
	if _, s, keys := query("name=orders.placed&agg=sum"); len(s) != 1 || val(s[0]) != 9 || len(keys) != 1 || keys[0] != "region" {
		t.Errorf("sum = %+v %v", s, keys)
	}
	if _, s, _ := query("name=orders.placed&agg=sum&groupBy=region"); len(s) != 2 || s[0].Group != "eu" || val(s[0]) != 7 || val(s[1]) != 2 {
		t.Errorf("grouped = %+v", s)
	}
	if _, s, _ := query("name=orders.placed&agg=count&filter=" + url.QueryEscape("region:us")); len(s) != 1 || val(s[0]) != 1 {
		t.Errorf("filtered = %+v", s)
	}
	if _, s, _ := query("name=queue.depth&agg=last"); len(s) != 1 || val(s[0]) != 9 {
		t.Errorf("gauge last = %+v", s)
	}
	if _, s, _ := query("name=checkout.latency&agg=p50&period=7d"); len(s) != 1 || val(s[0]) < 190 || val(s[0]) > 210 {
		t.Errorf("p50 = %+v", s)
	}
	if _, s, _ := query("name=checkout.latency&agg=avg"); len(s) != 1 || val(s[0]) != 250 {
		t.Errorf("avg = %+v", s)
	}
	for _, bad := range []string{"", "name=x&agg=median", "name=x&groupBy=a%20b", "name=x&filter=nocolon"} {
		if code, _, _ := query(bad); code != 400 {
			t.Errorf("%q = %d", bad, code)
		}
	}
	if code, s, _ := query("name=unknown"); code != 200 || len(s) != 0 {
		t.Errorf("unknown = %d %+v", code, s)
	}
}
