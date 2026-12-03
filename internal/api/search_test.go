package api

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func parseForTest(t *testing.T, q string) (*issueSearch, []any, error) {
	t.Helper()
	var args []any
	s, err := parseIssueSearch(q, uuid.Nil, time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC), func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	})
	return s, args, err
}

func TestTokenize(t *testing.T) {
	got := tokenize(`is:unresolved  release:"web 1.0" !level:[error, fatal] "payment failed" plain`)
	want := []string{"is:unresolved", `release:"web 1.0"`, "!level:[error, fatal]", `"payment failed"`, "plain"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("tokenize = %q", got)
	}
}

func TestParseIssueSearch(t *testing.T) {
	s, args, err := parseForTest(t, `is:resolved level:[error,FATAL] release:"web 1.0" "payment failed" http://x.io/a times_seen:>=10`)
	if err != nil {
		t.Fatal(err)
	}
	if !s.hasStatus {
		t.Error("is:resolved should set the status")
	}
	if s.text != "payment failed http://x.io/a" {
		t.Errorf("text = %q", s.text)
	}
	joined := strings.Join(s.conds, " AND ")
	for _, frag := range []string{"i.status = 'resolved'", "i.level = ANY($1::text[])", "ir.release = ANY($2::text[])", "i.times_seen >= $3"} {
		if !strings.Contains(joined, frag) {
			t.Errorf("missing %q in %s", frag, joined)
		}
	}
	if fmt.Sprint(args[0]) != "[error fatal]" || fmt.Sprint(args[1]) != "[web 1.0]" || args[2] != int64(10) {
		t.Errorf("args = %v", args)
	}

	// values never reach the SQL text
	s, _, _ = parseForTest(t, `browser:"x' OR 1=1 --" release:*'; DROP TABLE issues;*`)
	for _, c := range s.conds {
		if strings.Contains(c, "OR 1=1") || strings.Contains(c, "DROP") {
			t.Fatalf("value in SQL: %s", c)
		}
	}

	// negation, wildcards, relative time, user fields
	s, args, _ = parseForTest(t, `!environment:staging release:web@1.* age:-24h user.email:a@b.c`)
	joined = strings.Join(s.conds, " AND ")
	if !strings.HasPrefix(s.conds[0], "NOT COALESCE((EXISTS") || !strings.Contains(joined, "ir.release LIKE $2") {
		t.Errorf("conds = %s", joined)
	}
	if args[1] != "web@1.%" {
		t.Errorf("wildcard = %v", args[1])
	}
	if at, ok := args[2].(time.Time); !ok || !at.Equal(time.Date(2026, 2, 28, 12, 0, 0, 0, time.UTC)) {
		t.Errorf("age = %v", args[2])
	}
	if fmt.Sprint(args[len(args)-1]) != "[email:a@b.c]" {
		t.Errorf("user.email arg = %v", args)
	}
	if s.hasStatus {
		t.Error("no status term")
	}

	// LIKE metacharacters in a wildcard value are literal
	_, args, _ = parseForTest(t, `release:100%_*`)
	if args[0] != `100\%\_%` {
		t.Errorf("escaped = %v", args[0])
	}
}

func TestParseIssueSearchErrors(t *testing.T) {
	for q, want := range map[string]string{
		"is:sleeping":                      "is:sleeping isn't a filter",
		"priority:urgent":                  "isn't a priority",
		"times_seen:lots":                  "isn't a number",
		"times_seen:[1,2]":                 "takes one number",
		"age:yesterday":                    "use -24h",
		"age:>2026-13-45":                  "isn't a date",
		"level:[]":                         "the list is empty",
		strings.Repeat("a", 1001):          "too long",
		strings.Repeat("level:error ", 21): "at most 20 filters",
	} {
		if _, _, err := parseForTest(t, q); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%.40q: err = %v, want %q", q, err, want)
		}
	}
}

func FuzzParseIssueSearch(f *testing.F) {
	f.Add(`is:unresolved !level:[error,fatal] release:"a b" x:* age:-1h times_seen:>5`)
	f.Add(`"unterminated [ ! : ::`)
	f.Fuzz(func(t *testing.T, q string) {
		s, _, err := parseForTest(t, q)
		if err != nil {
			return
		}
		for _, c := range s.conds {
			if strings.Contains(c, ";") {
				t.Fatalf("statement separator in SQL: %s", c)
			}
		}
	})
}
