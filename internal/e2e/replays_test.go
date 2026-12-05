package e2e

import (
	"bytes"
	"compress/zlib"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestReplays(t *testing.T) {
	a := newApp(t, false)
	key, seq := a.bootstrap("javascript")
	auth := map[string]string{"X-ErrorLens-Key": key}
	replayID := "a1b2c3d4e5f60718293a4b5c6d7e8f90"
	errorID := "0123456789abcdef0123456789abcdef"
	now := float64(time.Now().Unix())

	send := func(segment int, events string, compress bool, extra string) {
		t.Helper()
		meta := fmt.Sprintf(`{"type":"replay_event","replay_id":%q,"segment_id":%d,"timestamp":%f,"replay_start_timestamp":%f,
			"urls":["https://shop.test/cart?token=abc123secret"],"error_ids":[%s],"trace_ids":[],"release":"web@1","environment":"production",
			"user":{"id":"42","email":"ann@example.test","ip_address":"203.0.113.77"},"contexts":{"browser":{"name":"Chrome","version":"130"},"os":{"name":"macOS"}}}`,
			replayID, segment, now+float64(segment)*5, now, extra)
		data := []byte(events)
		if compress {
			var b bytes.Buffer
			z := zlib.NewWriter(&b)
			z.Write(data)
			z.Close()
			data = b.Bytes()
		}
		rec := append([]byte(fmt.Sprintf("{\"segment_id\":%d}\n", segment)), data...)
		var env bytes.Buffer
		fmt.Fprintf(&env, "{}\n{\"type\":\"replay_event\",\"length\":%d}\n%s\n{\"type\":\"replay_recording\",\"length\":%d}\n", len(meta), meta, len(rec))
		env.Write(rec)
		env.WriteString("\n")
		if code, b := a.req("POST", "/api/"+seq+"/envelope/", env.Bytes(), auth); code != 200 {
			t.Fatalf("envelope = %d %s", code, b)
		}
	}
	send(0, `[{"type":4,"data":{"href":"https://shop.test/"},"timestamp":1},{"type":2,"data":{},"timestamp":2}]`, true, "")
	send(1, `[{"type":3,"data":{"source":2},"timestamp":3}]`, false, fmt.Sprintf("%q", errorID))
	send(1, `[{"type":3,"data":{"source":2},"timestamp":3}]`, false, "") // a resent segment is stored once

	code, b := a.req("GET", "/api/0/organizations/acme/replays", nil, nil)
	var list []struct {
		ID, UserEmail, UserIP, Browser string
		Segments                       int
		DurationMs                     int64
		URLs, ErrorIDs                 []string
	}
	json.Unmarshal(b, &list)
	if code != 200 || len(list) != 1 {
		t.Fatalf("replays = %d %s", code, b)
	}
	r := list[0]
	if r.ID != replayID || r.Segments != 2 || r.DurationMs != 5000 || r.UserEmail != "ann@example.test" || r.UserIP != "203.0.113.0" ||
		r.Browser != "Chrome 130" || len(r.ErrorIDs) != 1 || r.ErrorIDs[0] != errorID {
		t.Errorf("replay = %+v", r)
	}
	if len(r.URLs) != 1 || strings.Contains(r.URLs[0], "abc123secret") {
		t.Errorf("urls not scrubbed: %v", r.URLs)
	}
	// search and the errors-only filter
	if _, b := a.req("GET", "/api/0/organizations/acme/replays?query=ann%40example&errors=1", nil, nil); !strings.Contains(string(b), replayID) {
		t.Errorf("search = %s", b)
	}
	if _, b := a.req("GET", "/api/0/organizations/acme/replays?query=nobody", nil, nil); strings.TrimSpace(string(b)) != "[]" {
		t.Errorf("no match = %s", b)
	}

	code, b = a.req("GET", "/api/0/organizations/acme/replays/"+replayID+"/recording", nil, nil)
	var events []struct{ Type int }
	if err := json.Unmarshal(b, &events); code != 200 || err != nil || len(events) != 3 || events[0].Type != 4 || events[2].Type != 3 {
		t.Errorf("recording = %d %s", code, b)
	}
	if code, _ := a.req("GET", "/api/0/organizations/acme/replays/"+strings.Repeat("0", 32)+"/recording", nil, nil); code != 404 {
		t.Errorf("unknown replay = %d", code)
	}
	if code, _ := a.req("GET", "/api/0/organizations/acme/replays/not-a-uuid", nil, nil); code != 404 {
		t.Errorf("bad id = %d", code)
	}

	// with replays turned off, nothing new is stored
	_, b = a.req("GET", "/api/0/organizations/acme/projects/web/", nil, nil)
	var ps map[string]any
	json.Unmarshal(b, &ps)
	if ps["storeReplays"] != true {
		t.Fatalf("default storeReplays = %v", ps["storeReplays"])
	}
	ps["storeReplays"] = false
	delete(ps, "id")
	delete(ps, "slug")
	delete(ps, "keys")
	if code, b := a.req("PUT", "/api/0/organizations/acme/projects/web/", ps, nil); code != 200 {
		t.Fatalf("settings = %d %s", code, b)
	}
	replayID = "b1b2c3d4e5f60718293a4b5c6d7e8f90"
	send(0, `[{"type":4,"data":{},"timestamp":1}]`, false, "")
	if _, b := a.req("GET", "/api/0/organizations/acme/replays", nil, nil); strings.Contains(string(b), replayID) {
		t.Errorf("stored with replays off: %s", b)
	}
}
