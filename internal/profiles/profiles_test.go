package profiles

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
)

// sample profile: main -> handle -> query (6 samples, 10 ms apart), main -> handle (2), main -> render (2)
func sampleProfile(txID string) string {
	var samples []string
	stacks := []int{0, 0, 0, 0, 0, 0, 1, 1, 2, 2}
	for i, st := range stacks {
		samples = append(samples, fmt.Sprintf(`{"stack_id":%d,"thread_id":"1","elapsed_since_start_ns":"%d"}`, st, i*10_000_000))
	}
	samples = append(samples, `{"stack_id":2,"thread_id":"2","elapsed_since_start_ns":"5000000"}`) // another thread
	return fmt.Sprintf(`{"event_id":"8a5b2c0f9e3d4b7a8c1d2e3f4a5b6c7d","platform":"python","release":"api@1","timestamp":"%s",
		"transaction":{"id":%q,"name":"GET /orders","trace_id":"0123456789abcdef0123456789abcdef","active_thread_id":"1"},
		"profile":{"frames":[{"function":"main","module":"app","in_app":true},{"function":"handle","module":"app.views","in_app":true},
			{"function":"query","module":"psycopg","abs_path":"/usr/lib/python3/site-packages/psycopg/cursor.py"},{"function":"render","module":"app.tpl"}],
		"stacks":[[2,1,0],[1,0],[3,0]],"samples":[%s]}}`, time.Now().UTC().Format(time.RFC3339Nano), txID, strings.Join(samples, ","))
}

func near(a, b float64) bool { return math.Abs(a-b) < 0.01 }

func TestParseTreeFunctions(t *testing.T) {
	p, err := Parse([]byte(sampleProfile("5f2c1d0e9b8a4c7d6e5f4a3b2c1d0e9f")), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if p.TransactionName != "GET /orders" || p.DurationNs != 90_000_000 || len(p.Samples) != 11 || p.ID.String() != "8a5b2c0f-9e3d-4b7a-8c1d-2e3f4a5b6c7d" {
		t.Fatalf("profile = %+v", p)
	}
	tree := p.Tree()
	// 10 samples of thread 1, each 10 ms (the last one the typical interval)
	if !near(tree.TotalMs, 100) || len(tree.Children) != 1 || tree.Children[0].Name != "main" {
		t.Fatalf("root = %+v", tree)
	}
	main := tree.Children[0]
	if len(main.Children) != 2 || main.Children[0].Name != "handle" || !near(main.Children[0].TotalMs, 80) || !near(main.Children[1].TotalMs, 20) {
		t.Fatalf("main = %+v", main.Children)
	}
	handle := main.Children[0]
	if !near(handle.SelfMs, 20) || handle.Children[0].Name != "query" || handle.Children[0].InApp || !handle.InApp {
		t.Errorf("handle = %+v", handle)
	}
	fns := p.Functions()
	if fns[0].Function != "query" || !near(fns[0].SelfMs, 60) || !near(fns[0].TotalMs, 60) {
		t.Errorf("functions = %+v", fns)
	}
	for _, f := range fns {
		if f.Function == "main" && (!near(f.TotalMs, 100) || f.SelfMs != 0) {
			t.Errorf("main = %+v", f)
		}
	}
	// round trip through storage
	data, _ := Encode(p)
	back, err := Decode(data)
	if err != nil || len(back.Samples) != 11 || back.Frames[2].Function != "query" {
		t.Errorf("decode = %v %+v", err, back)
	}
}

func TestParseRejects(t *testing.T) {
	for name, payload := range map[string]string{
		"not json":   `{`,
		"no samples": `{"profile":{"frames":[{"function":"a"}],"stacks":[[0]],"samples":[]}}`,
		"bad stack":  `{"profile":{"frames":[{"function":"a"}],"stacks":[[0]],"samples":[{"stack_id":5,"elapsed_since_start_ns":1},{"stack_id":7,"elapsed_since_start_ns":2}]}}`,
	} {
		if _, err := Parse([]byte(payload), time.Now()); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// frame indexes out of range are dropped, not trusted
	p, err := Parse([]byte(`{"profile":{"frames":[{"function":"a"}],"stacks":[[0,99,-1]],"samples":[{"stack_id":0,"elapsed_since_start_ns":1},{"stack_id":0,"elapsed_since_start_ns":2}]}}`), time.Now())
	if err != nil || len(p.Stacks[0]) != 1 {
		t.Errorf("stacks = %v %v", err, p)
	}
}
