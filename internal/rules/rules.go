// Package rules parses and matches a project's ownership rules (who an issue is assigned to) and grouping
// rules (which errors become one issue).
//
// Ownership, one rule per line, the last matching line wins:
//
//	path:src/billing/*        ann@example.com
//	url:*/checkout/*          bob@example.com ann@example.com
//	tags.service:payments     ann@example.com
//
// Grouping, the first matching line wins; the part after -> becomes the issue's fingerprint:
//
//	type:DatabaseUnavailable                  -> database-down
//	message:"*connection reset*" level:error -> flaky-network
//	path:vendor/*                             -> {{ default }}, vendor
//
// Every matcher is key:pattern, where * in a pattern matches anything. A line can hold several matchers;
// all of them must match. # starts a comment.
package rules

import (
	"fmt"
	"net/mail"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	MaxBytes = 64 << 10
	MaxRules = 500
)

// Event is what rules see of an event.
type Event struct {
	Level       string
	Message     string // the message, or the title when there is none
	URL         string // request URL
	Tags        map[string]string
	Exceptions  []Exception
	Environment string
	Release     string
}

type Exception struct {
	Type, Value, Module string
	Frames              []Frame
}

type Frame struct {
	Path, AbsPath, Module, Function string
}

// keys a matcher can use; tags.<name> is also allowed.
var keys = map[string]bool{
	"path": true, "url": true, "module": true, "function": true, "type": true, "value": true,
	"message": true, "level": true, "environment": true, "release": true,
}

type matcher struct {
	key, tag string // tag: for tags.<name>
	pattern  string
	re       *regexp.Regexp
	alt      *regexp.Regexp // path patterns without a leading / also match below any directory
}

// Rule is one line.
type Rule struct {
	Line     int
	matchers []matcher
	Owners   []string // ownership: emails, lower case
	Result   []string // grouping: fingerprint parts
}

// Rules are a parsed rule text.
type Rules []Rule

// Error is a mistake in a rule text, with its line number.
type Error struct {
	Line int
	Msg  string
}

func (e *Error) Error() string { return fmt.Sprintf("line %d: %s", e.Line, e.Msg) }

func glob(p string, fold bool) *regexp.Regexp {
	q := regexp.QuoteMeta(p)
	q = strings.ReplaceAll(q, `\*`, ".*")
	q = strings.ReplaceAll(q, `\?`, ".")
	if fold {
		q = "(?i)" + q
	}
	return regexp.MustCompile("^" + q + "$")
}

// fields splits a line on spaces, keeping "quoted parts" together; quotes are removed.
func fields(s string) ([]string, error) {
	var out []string
	var cur strings.Builder
	quoted, any := false, false
	for _, c := range s {
		switch {
		case c == '"':
			quoted = !quoted
			any = true
		case (c == ' ' || c == '\t') && !quoted:
			if cur.Len() > 0 || any {
				out = append(out, cur.String())
			}
			cur.Reset()
			any = false
		default:
			cur.WriteRune(c)
		}
	}
	if quoted {
		return nil, fmt.Errorf("a quote isn't closed")
	}
	if cur.Len() > 0 || any {
		out = append(out, cur.String())
	}
	return out, nil
}

func parseMatcher(tok string) (matcher, error) {
	key, pat, ok := strings.Cut(tok, ":")
	if !ok || pat == "" {
		return matcher{}, fmt.Errorf("%q isn't a matcher like path:src/* or type:KeyError", tok)
	}
	m := matcher{key: strings.ToLower(key), pattern: pat}
	if strings.HasPrefix(m.key, "tags.") && len(m.key) > 5 {
		m.tag, m.key = key[5:], "tags"
	} else if !keys[m.key] {
		return matcher{}, fmt.Errorf("unknown matcher %q; use path, url, module, function, type, value, message, level, environment, release or tags.<name>", key)
	}
	// messages, values and levels compare without case; code locations and names with it
	fold := m.key == "message" || m.key == "value" || m.key == "level"
	m.re = glob(pat, fold)
	if m.key == "path" && !strings.HasPrefix(pat, "/") && !strings.HasPrefix(pat, "*") {
		m.alt = glob("*/"+pat, false)
	}
	return m, nil
}

func lines(text string, each func(n int, line string) error) error {
	if len(text) > MaxBytes {
		return &Error{0, fmt.Sprintf("the rules are too long (at most %d KB)", MaxBytes>>10)}
	}
	if !utf8.ValidString(text) {
		return &Error{0, "the rules aren't valid text"}
	}
	count := 0
	for n, line := range strings.Split(text, "\n") {
		if i := strings.Index(line, "#"); i >= 0 && !strings.Contains(line[:i], `"`) {
			line = line[:i]
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if count++; count > MaxRules {
			return &Error{n + 1, fmt.Sprintf("at most %d rules", MaxRules)}
		}
		if err := each(n+1, line); err != nil {
			return &Error{n + 1, err.Error()}
		}
	}
	return nil
}

// ParseOwnership parses ownership rules: matchers, then one or more owner emails.
func ParseOwnership(text string) (Rules, error) {
	var out Rules
	err := lines(text, func(n int, line string) error {
		toks, err := fields(line)
		if err != nil {
			return err
		}
		r := Rule{Line: n}
		for _, t := range toks {
			if strings.Contains(t, "@") && !strings.Contains(t, ":") {
				a, err := mail.ParseAddress(t)
				if err != nil || a.Address != t {
					return fmt.Errorf("%q isn't an email address", t)
				}
				r.Owners = append(r.Owners, strings.ToLower(t))
				continue
			}
			if len(r.Owners) > 0 {
				return fmt.Errorf("put the matchers first, then the owners")
			}
			m, err := parseMatcher(t)
			if err != nil {
				return err
			}
			r.matchers = append(r.matchers, m)
		}
		if len(r.matchers) == 0 {
			return fmt.Errorf("a rule needs a matcher, like path:src/billing/*")
		}
		if len(r.Owners) == 0 {
			return fmt.Errorf("a rule needs at least one owner's email")
		}
		out = append(out, r)
		return nil
	})
	return out, err
}

// ParseGrouping parses grouping rules: matchers -> fingerprint parts, separated by commas.
func ParseGrouping(text string) (Rules, error) {
	var out Rules
	err := lines(text, func(n int, line string) error {
		left, right, ok := strings.Cut(line, "->")
		if !ok {
			return fmt.Errorf("write the fingerprint after ->, like type:KeyError -> missing-key")
		}
		toks, err := fields(left)
		if err != nil {
			return err
		}
		r := Rule{Line: n}
		for _, t := range toks {
			m, err := parseMatcher(t)
			if err != nil {
				return err
			}
			r.matchers = append(r.matchers, m)
		}
		if len(r.matchers) == 0 {
			return fmt.Errorf("a rule needs a matcher before ->")
		}
		for _, part := range strings.Split(right, ",") {
			part = strings.TrimSpace(strings.Trim(strings.TrimSpace(part), `"`))
			if part == "" {
				continue
			}
			if len(part) > 200 {
				return fmt.Errorf("a fingerprint part can be at most 200 characters")
			}
			r.Result = append(r.Result, part)
		}
		if len(r.Result) == 0 {
			return fmt.Errorf("the fingerprint after -> is empty")
		}
		out = append(out, r)
		return nil
	})
	return out, err
}

func (m *matcher) match(s string) bool {
	return m.re.MatchString(s) || (m.alt != nil && m.alt.MatchString(s))
}

func (m *matcher) matches(ev *Event) bool {
	switch m.key {
	case "level":
		return m.match(ev.Level)
	case "message":
		return m.match(ev.Message)
	case "url":
		return ev.URL != "" && m.match(ev.URL)
	case "environment":
		return m.match(ev.Environment)
	case "release":
		return m.match(ev.Release)
	case "tags":
		v, ok := ev.Tags[m.tag]
		return ok && m.match(v)
	}
	for _, ex := range ev.Exceptions {
		switch m.key {
		case "type":
			if m.match(ex.Type) {
				return true
			}
		case "value":
			if m.match(ex.Value) {
				return true
			}
		case "module":
			if ex.Module != "" && m.match(ex.Module) {
				return true
			}
		}
		for _, f := range ex.Frames {
			switch m.key {
			case "path":
				if (f.Path != "" && m.match(f.Path)) || (f.AbsPath != "" && m.match(f.AbsPath)) {
					return true
				}
			case "module":
				if f.Module != "" && m.match(f.Module) {
					return true
				}
			case "function":
				if f.Function != "" && m.match(f.Function) {
					return true
				}
			}
		}
	}
	return false
}

func (r *Rule) matches(ev *Event) bool {
	for i := range r.matchers {
		if !r.matchers[i].matches(ev) {
			return false
		}
	}
	return true
}

// Owners returns the owners of the last rule that matches and its line, or nil.
func (rs Rules) Owners(ev *Event) ([]string, int) {
	for i := len(rs) - 1; i >= 0; i-- {
		if rs[i].matches(ev) {
			return rs[i].Owners, rs[i].Line
		}
	}
	return nil, 0
}

// Fingerprint returns the fingerprint of the first rule that matches, or nil.
func (rs Rules) Fingerprint(ev *Event) []string {
	for i := range rs {
		if rs[i].matches(ev) {
			return rs[i].Result
		}
	}
	return nil
}

// AllOwners lists every owner the rules name, to check they are members.
func (rs Rules) AllOwners() []string {
	seen := map[string]bool{}
	var out []string
	for _, r := range rs {
		for _, o := range r.Owners {
			if !seen[o] {
				seen[o] = true
				out = append(out, o)
			}
		}
	}
	return out
}
