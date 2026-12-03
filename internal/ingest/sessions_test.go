package ingest

import (
	"strings"
	"testing"
	"time"
)

func TestParseSession(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 30, 0, 0, time.UTC)
	c := parseSession([]byte(`{"sid":"s1","did":"u","init":true,"started":"2026-05-01T11:59:00Z","status":"ok","errors":0,
		"attrs":{"release":" web@1 ","environment":""}}`), now)
	if c == nil || c.release != "web@1" || c.environment != "production" || !c.hour.Equal(time.Date(2026, 5, 1, 11, 0, 0, 0, time.UTC)) {
		t.Fatalf("session = %+v", c)
	}
	for _, bad := range []string{
		`{"sid":"","attrs":{"release":"r"}}`,
		`{"sid":"s","attrs":{"release":""}}`,
		`{"sid":"s","attrs":{"release":"a\nb"}}`,
		`{"sid":"s","status":"exploded","attrs":{"release":"r"}}`,
		`{"sid":"s","started":"2026-01-01T00:00:00Z","attrs":{"release":"r"}}`, // older than 30 days
		`{"sid":"s","started":"2026-05-03T00:00:00Z","attrs":{"release":"r"}}`, // in the future
		`{"sid":"` + strings.Repeat("x", 65) + `","attrs":{"release":"r"}}`,
		`not json`,
	} {
		if c := parseSession([]byte(bad), now); c != nil {
			t.Errorf("accepted %s", bad)
		}
	}
	// a missing start time counts now
	if c := parseSession([]byte(`{"sid":"s","attrs":{"release":"r"}}`), now); c == nil || !c.hour.Equal(now.Truncate(time.Hour)) {
		t.Errorf("no start time = %+v", c)
	}
}

func TestParseSessionAggregates(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 30, 0, 0, time.UTC)
	rows := parseSessionAggregates([]byte(`{"attrs":{"release":"r","environment":"staging"},"aggregates":[
		{"started":"2026-05-01T12:00:00Z","exited":3,"errored":2,"abnormal":1,"crashed":1},
		{"started":"2026-05-01T12:00:00Z","exited":-50,"crashed":99999999999},
		{"started":"2026-05-01T12:00:00Z"}]}`), now)
	if len(rows) != 2 {
		t.Fatalf("rows = %+v", rows)
	}
	if r := rows[0]; r.started != 7 || r.errored != 4 || r.crashed != 1 || r.abnormal != 1 || !r.userCrashed || r.environment != "staging" {
		t.Errorf("row = %+v", r)
	}
	if r := rows[1]; r.started != maxSessionAggN || r.crashed != maxSessionAggN {
		t.Errorf("bounded row = %+v", r)
	}
	if parseSessionAggregates([]byte(`{"attrs":{},"aggregates":[{"exited":1}]}`), now) != nil {
		t.Error("aggregates without a release accepted")
	}
}
