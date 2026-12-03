package ingest

import (
	"encoding/json"
	"strings"
	"testing"
)

func event(t *testing.T, s string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestInboundFilters(t *testing.T) {
	all, err := NewFilters(true, true, true, []string{"*ResizeObserver*", "NetworkError when attempting to fetch resource."}, []string{"*-dev", "staging@*"})
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, ev, want string
	}{
		{"extension frame", `{"exception":{"values":[{"type":"TypeError","value":"x","stacktrace":{"frames":[{"abs_path":"chrome-extension://abc/content.js"}]}}]}}`, "browser_extension"},
		{"firefox extension", `{"exception":{"values":[{"type":"Error","value":"y","stacktrace":{"frames":[{"filename":"moz-extension://1/x.js"}]}}]}}`, "browser_extension"},
		{"top-level stacktrace", `{"stacktrace":{"frames":[{"abs_path":"safari-web-extension://x/y.js"}]},"message":"z"}`, "browser_extension"},
		{"extension noise", `{"exception":{"values":[{"type":"TypeError","value":"top.GLOBALS is undefined"}]}}`, "browser_extension"},
		{"localhost url", `{"request":{"url":"http://localhost:3000/cart"},"message":"x"}`, "localhost"},
		{"loopback url", `{"request":{"url":"http://127.0.0.1/x"},"message":"x"}`, "localhost"},
		{"dev .localhost", `{"request":{"url":"https://shop.localhost/x"},"message":"x"}`, "localhost"},
		{"loopback user ip", `{"user":{"ip_address":"::1"},"message":"x"}`, "localhost"},
		{"crawler (map headers)", `{"request":{"headers":{"User-Agent":"Mozilla/5.0 (compatible; Googlebot/2.1)"}},"message":"x"}`, "web_crawler"},
		{"crawler (pair headers)", `{"request":{"headers":[["user-agent","Mozilla/5.0 AhrefsBot/7.0"]]},"message":"x"}`, "web_crawler"},
		{"AI crawler", `{"request":{"headers":{"User-Agent":"Mozilla/5.0 (compatible; GPTBot/1.2)"}},"message":"x"}`, "web_crawler"},
		{"message glob", `{"exception":{"values":[{"type":"Error","value":"resizeobserver loop completed"}]}}`, "error_message"},
		{"exact message", `{"message":"NetworkError when attempting to fetch resource."}`, "error_message"},
		{"logentry message", `{"logentry":{"formatted":"NetworkError when attempting to fetch resource."}}`, "error_message"},
		{"release glob", `{"release":"web@1.2-dev","message":"x"}`, "release"},
		{"release prefix", `{"release":"staging@42","message":"x"}`, "release"},

		// Kept: real users and real errors.
		{"normal page error", `{"exception":{"values":[{"type":"TypeError","value":"x is undefined","stacktrace":{"frames":[{"abs_path":"https://shop.example/app.js"}]}}]},"request":{"url":"https://shop.example/cart","headers":{"User-Agent":"Mozilla/5.0 (Macintosh) Chrome/131.0 Safari/537.36"}}}`, ""},
		{"CUBOT phone is not a bot", `{"request":{"headers":{"User-Agent":"Mozilla/5.0 (Linux; Android 10; CUBOT X30) Chrome/120 Mobile"}},"message":"x"}`, ""},
		{"localhost only in the message", `{"message":"could not connect to localhost:5432"}`, ""},
		{"release not matching", `{"release":"web@1.2.0","message":"x"}`, ""},
		{"partial message is not a match", `{"message":"Error: NetworkError when attempting to fetch resource. Retrying"}`, ""},
	}
	for _, c := range cases {
		if got := all.Match(event(t, c.ev)); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}

	// Each filter only acts when it's on.
	none, _ := NewFilters(false, false, false, nil, nil)
	if none != nil || none.Match(event(t, `{"request":{"url":"http://localhost/"},"message":"top.GLOBALS"}`)) != "" {
		t.Fatal("filters off but something was dropped")
	}
	onlyLocal, _ := NewFilters(false, true, false, nil, nil)
	if onlyLocal.Match(event(t, `{"exception":{"values":[{"type":"E","value":"v","stacktrace":{"frames":[{"abs_path":"chrome-extension://x/y.js"}]}}]}}`)) != "" {
		t.Fatal("extension filter acted while off")
	}
}

func TestFilterPatternLimits(t *testing.T) {
	if err := ValidateGlobs([]string{strings.Repeat("a", MaxFilterPatternLen+1)}); err == nil {
		t.Error("over-long pattern accepted")
	}
	many := make([]string, MaxFilterPatterns+1)
	for i := range many {
		many[i] = "x"
	}
	if err := ValidateGlobs(many); err == nil {
		t.Error("too many patterns accepted")
	}
	// Regex metacharacters are literal: only * is special.
	f, _ := NewFilters(false, false, false, []string{"a.b(c)"}, nil)
	if f.Match(event(t, `{"message":"a.b(c)"}`)) != "error_message" || f.Match(event(t, `{"message":"axb(c)"}`)) != "" {
		t.Error("pattern isn't literal apart from *")
	}
}
