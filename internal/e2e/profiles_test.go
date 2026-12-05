package e2e

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/errorlenshq/errorlens/internal/perf"
	"github.com/errorlenshq/errorlens/internal/profiles"
)

func TestProfiles(t *testing.T) {
	a := newApp(t, false)
	a.worker.Handle(perf.JobKind, perf.Store(a.db))
	a.worker.Handle(profiles.JobKind, profiles.Store(a.db, nil))
	key, seq := a.bootstrap("python")
	auth := map[string]string{"X-ErrorLens-Key": key}
	now := time.Now()
	txID := "5f2c1d0e9b8a4c7d6e5f4a3b2c1d0e9f"
	trace := "0123456789abcdef0123456789abcdef"

	var samples []string
	for i := 0; i < 20; i++ {
		st := 0
		if i >= 15 {
			st = 1
		}
		samples = append(samples, fmt.Sprintf(`{"stack_id":%d,"thread_id":"1","elapsed_since_start_ns":"%d"}`, st, i*10_000_000))
	}
	profile := fmt.Sprintf(`{"event_id":"8a5b2c0f9e3d4b7a8c1d2e3f4a5b6c7d","platform":"python","release":"api@1","environment":"production","timestamp":"%s",
		"transaction":{"id":%q,"name":"GET /orders","trace_id":%q,"active_thread_id":"1"},
		"profile":{"frames":[{"function":"main","module":"app","in_app":true},{"function":"slow_query","module":"app.db","in_app":true},{"function":"render","module":"app.tpl","in_app":true}],
		"stacks":[[1,0],[2,0]],"samples":[%s]}}`, now.UTC().Format(time.RFC3339Nano), txID, trace, strings.Join(samples, ","))
	tx := fmt.Sprintf(`{"type":"transaction","event_id":%q,"transaction":"GET /orders","start_timestamp":%f,"timestamp":%f,
		"contexts":{"trace":{"trace_id":%q,"span_id":"a1a1a1a1a1a1a1a1","op":"http.server"}},"spans":[]}`,
		txID, float64(now.Unix()), float64(now.Unix())+0.2, trace)
	env := fmt.Sprintf("{}\n{\"type\":\"transaction\",\"length\":%d}\n%s\n{\"type\":\"profile\",\"length\":%d}\n%s\n", len(tx), tx, len(profile), profile)
	for i := 0; i < 2; i++ { // sent twice: counted once
		if code, b := a.req("POST", "/api/"+seq+"/envelope/", []byte(env), auth); code != 200 {
			t.Fatalf("envelope = %d %s", code, b)
		}
	}
	a.drain()

	code, b := a.req("GET", "/api/0/organizations/acme/profiles?transaction="+strings.ReplaceAll("GET /orders", " ", "%20"), nil, nil)
	var list []struct {
		ID, TransactionID, Transaction string
		DurationMs                     float64
		Samples                        int
	}
	json.Unmarshal(b, &list)
	if code != 200 || len(list) != 1 || list[0].ID != "8a5b2c0f9e3d4b7a8c1d2e3f4a5b6c7d" || list[0].TransactionID != txID || list[0].Samples != 20 {
		t.Fatalf("profiles = %d %s", code, b)
	}
	_, b = a.req("GET", "/api/0/organizations/acme/profiles/"+list[0].ID, nil, nil)
	var detail struct {
		Tree struct {
			TotalMs  float64
			Children []struct {
				Name     string
				Children []struct {
					Name    string
					TotalMs float64
				}
			}
		}
	}
	json.Unmarshal(b, &detail)
	if detail.Tree.TotalMs < 199 || detail.Tree.Children[0].Name != "main" || detail.Tree.Children[0].Children[0].Name != "slow_query" ||
		detail.Tree.Children[0].Children[0].TotalMs < 149 {
		t.Errorf("tree = %s", b)
	}
	_, b = a.req("GET", "/api/0/organizations/acme/profiles/functions?inApp=1", nil, nil)
	var fns []struct {
		Function     string
		SelfMs       float64
		Profiles     int
		WorstProfile string
	}
	json.Unmarshal(b, &fns)
	if len(fns) != 3 || fns[0].Function != "slow_query" || fns[0].SelfMs < 149 || fns[0].Profiles != 1 || fns[0].WorstProfile != list[0].ID {
		t.Errorf("functions = %s", b)
	}
	// the trace links its transaction's profile
	_, b = a.req("GET", "/api/0/organizations/acme/traces/"+trace, nil, nil)
	if !strings.Contains(string(b), `"profileId":"`+list[0].ID+`"`) {
		t.Errorf("trace = %s", b)
	}
	if code, _ := a.req("GET", "/api/0/organizations/acme/profiles/"+strings.Repeat("0", 32), nil, nil); code != 404 {
		t.Errorf("unknown profile = %d", code)
	}
}
