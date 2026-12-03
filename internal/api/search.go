package api

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

// The issue search language.
//
//	is:unresolved level:error release:2.4.* !environment:staging times_seen:>100 age:-24h "payment failed"
//
// Terms are key:value; a leading ! negates one. Values may be quoted ("a b"), lists ([a,b]: any of them),
// or, for text values, use * as a wildcard. Anything that isn't a term is free text, matched against the
// issue's title and location. Every value reaches SQL as a bind parameter; only fixed fragments written
// here are concatenated.

const (
	maxQueryLen   = 1000 // the whole search box
	maxQueryTerms = 20
	maxListValues = 20
)

// searchError is a mistake in the query, shown to the person who typed it.
type searchError struct{ msg string }

func (e *searchError) Error() string { return e.msg }

func badSearch(format string, a ...any) error { return &searchError{fmt.Sprintf(format, a...)} }

type searchTerm struct {
	neg    bool
	key    string
	values []string // one, or several from [a,b]
	raw    string   // the value as typed, for errors and ranges
}

var termKey = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.\-]{0,63}$`)

// tokenize splits a query on spaces, keeping quoted parts ("a b", key:"a b") together.
func tokenize(q string) []string {
	var out []string
	var cur strings.Builder
	quoted, bracket := false, false
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	for _, c := range q {
		switch {
		case c == '"':
			quoted = !quoted
			cur.WriteRune(c)
		case c == '[' && !quoted:
			bracket = true
			cur.WriteRune(c)
		case c == ']' && !quoted:
			bracket = false
			cur.WriteRune(c)
		case (c == ' ' || c == '\t' || c == '\n') && !quoted && !bracket:
			flush()
		default:
			cur.WriteRune(c)
		}
	}
	flush()
	return out
}

func unquote(s string) string {
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		return s[1 : len(s)-1]
	}
	return strings.ReplaceAll(s, `"`, "")
}

// parseTerms splits a query into terms and free text.
func parseTerms(q string) ([]searchTerm, string, error) {
	if len(q) > maxQueryLen {
		return nil, "", badSearch("the search is too long (at most %d characters)", maxQueryLen)
	}
	if !utf8.ValidString(q) {
		return nil, "", badSearch("the search isn't valid text")
	}
	var terms []searchTerm
	var text []string
	for _, tok := range tokenize(q) {
		body, neg := tok, false
		if strings.HasPrefix(body, "!") && len(body) > 1 {
			body, neg = body[1:], true
		}
		key, val, ok := strings.Cut(body, ":")
		// not a term: free text (also "http://…", and "key:" with nothing after it)
		if !ok || val == "" || strings.HasPrefix(val, "//") || !termKey.MatchString(key) {
			text = append(text, unquote(tok))
			continue
		}
		t := searchTerm{neg: neg, key: strings.ToLower(key), raw: unquote(val)}
		if strings.HasPrefix(val, "[") && strings.HasSuffix(val, "]") {
			for _, v := range strings.Split(val[1:len(val)-1], ",") {
				if v = strings.TrimSpace(unquote(strings.TrimSpace(v))); v != "" {
					t.values = append(t.values, v)
				}
			}
			if len(t.values) == 0 {
				return nil, "", badSearch("%s: the list is empty", key)
			}
			if len(t.values) > maxListValues {
				return nil, "", badSearch("%s: at most %d values in a list", key, maxListValues)
			}
		} else {
			t.values = []string{t.raw}
		}
		terms = append(terms, t)
		if len(terms) > maxQueryTerms {
			return nil, "", badSearch("at most %d filters in one search", maxQueryTerms)
		}
	}
	return terms, strings.Join(text, " "), nil
}

// issueSearch is a parsed query, as SQL conditions over issues i JOIN projects p.
type issueSearch struct {
	conds     []string
	hasStatus bool   // the query chose a status (is:resolved, ...): the status tabs don't apply
	text      string // free text
}

// statusWords maps is: values to issue statuses. "ignored" is the old name of archived.
var statusWords = map[string]string{"unresolved": "unresolved", "resolved": "resolved", "archived": "ignored", "ignored": "ignored"}

// userTagFields maps user.* search keys to the field name in the "user" tag ("email:a@b.c").
var userTagFields = map[string]string{"user.id": "id", "user.email": "email", "user.username": "username", "user.ip": "ip_address", "user.ip_address": "ip_address"}

// parseIssueSearch turns a query into conditions; arg binds a value and returns its placeholder.
func parseIssueSearch(q string, me uuid.UUID, now time.Time, arg func(any) string) (*issueSearch, error) {
	terms, text, err := parseTerms(q)
	if err != nil {
		return nil, err
	}
	out := &issueSearch{text: text}
	for _, t := range terms {
		cond, err := termCond(t, me, now, arg, out)
		if err != nil {
			return nil, err
		}
		if t.neg {
			cond = "NOT COALESCE((" + cond + "), false)"
		}
		out.conds = append(out.conds, cond)
	}
	return out, nil
}

// likePattern turns a value with * wildcards into a LIKE pattern.
func likePattern(v string) string {
	v = strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(v)
	return strings.ReplaceAll(v, "*", "%")
}

// textMatch matches column against the term's values: equality, any of a list, or a wildcard pattern.
func textMatch(col string, t searchTerm, arg func(any) string) string {
	if len(t.values) == 1 && strings.Contains(t.values[0], "*") {
		return col + " LIKE " + arg(likePattern(t.values[0]))
	}
	var parts []string
	var exact []string
	for _, v := range t.values {
		if strings.Contains(v, "*") {
			parts = append(parts, col+" LIKE "+arg(likePattern(v)))
		} else {
			exact = append(exact, v)
		}
	}
	if len(exact) > 0 {
		parts = append(parts, col+" = ANY("+arg(exact)+"::text[])")
	}
	return strings.Join(parts, " OR ")
}

func termCond(t searchTerm, me uuid.UUID, now time.Time, arg func(any) string, out *issueSearch) (string, error) {
	switch t.key {
	case "is":
		var parts []string
		for _, v := range t.values {
			v = strings.ToLower(v)
			if st, ok := statusWords[v]; ok {
				out.hasStatus = true
				parts = append(parts, "i.status = '"+st+"'")
				continue
			}
			switch v {
			case "regressed":
				parts = append(parts, "(i.status = 'unresolved' AND i.regressed_at IS NOT NULL)")
			case "assigned":
				parts = append(parts, "i.assignee_id IS NOT NULL")
			case "unassigned":
				parts = append(parts, "i.assignee_id IS NULL")
			default:
				return "", badSearch("is:%s isn't a filter; use unresolved, resolved, archived, regressed, assigned or unassigned", v)
			}
		}
		return strings.Join(parts, " OR "), nil

	case "category", "issue.category", "issue.type":
		var parts []string
		for _, v := range t.values {
			switch v = strings.ToLower(v); v {
			case "error", "errors":
				parts = append(parts, "i.category = 'error'")
			case "performance":
				parts = append(parts, "i.category = 'performance'")
			default:
				return "", badSearch("%s:%s isn't a category; use error or performance", t.key, v)
			}
		}
		return strings.Join(parts, " OR "), nil

	case "assigned", "assigned_to", "assignee":
		var parts []string
		var emails []string
		for _, v := range t.values {
			switch strings.ToLower(v) {
			case "me", "#me":
				parts = append(parts, "i.assignee_id = "+arg(me))
			case "none", "nobody":
				parts = append(parts, "i.assignee_id IS NULL")
			default:
				emails = append(emails, strings.ToLower(v))
			}
		}
		if len(emails) > 0 {
			parts = append(parts, "i.assignee_id IN (SELECT id FROM users WHERE lower(email) = ANY("+arg(emails)+"::text[]))")
		}
		return strings.Join(parts, " OR "), nil

	case "level":
		for i, v := range t.values {
			t.values[i] = strings.ToLower(v)
		}
		return textMatch("i.level", t, arg), nil

	case "priority":
		for i, v := range t.values {
			v = strings.ToLower(v)
			if v != "high" && v != "medium" && v != "low" {
				return "", badSearch("priority:%s isn't a priority; use high, medium or low", v)
			}
			t.values[i] = v
		}
		return "i.priority = ANY(" + arg(t.values) + "::text[])", nil

	case "project":
		return textMatch("p.slug", t, arg), nil

	case "environment", "env":
		return "EXISTS (SELECT 1 FROM issue_environments ie WHERE ie.issue_id = i.id AND (" + textMatch("ie.environment", t, arg) + "))", nil

	case "release":
		return "EXISTS (SELECT 1 FROM issue_releases ir WHERE ir.issue_id = i.id AND (" + textMatch("ir.release", t, arg) + "))", nil

	case "first_release", "firstrelease", "first-release":
		return textMatch("i.first_release", t, arg), nil

	case "times_seen", "timesseen", "events", "count":
		return numberCond("i.times_seen", t, arg)

	case "users", "user_count", "users_affected":
		return numberCond("i.user_count", t, arg)

	case "age", "first_seen", "firstseen":
		return timeCond("i.first_seen", t, now, arg)

	case "last_seen", "lastseen":
		return timeCond("i.last_seen", t, now, arg)

	case "has":
		return "EXISTS (SELECT 1 FROM events e WHERE e.issue_id = i.id AND e.tags ?| " + arg(t.values) + "::text[])", nil
	}

	// user.email:a@b.c and friends match the "user" tag, which holds the first of id, email, username, IP
	if field, ok := userTagFields[t.key]; ok {
		for i, v := range t.values {
			t.values[i] = field + ":" + v
		}
		t.key = "user"
	}
	// any other key is a tag
	return "EXISTS (SELECT 1 FROM events e WHERE e.issue_id = i.id AND e.tags ? " + arg(t.key) +
		" AND (" + textMatch("e.tags->>"+arg(t.key), t, arg) + "))", nil
}

var rangeOp = regexp.MustCompile(`^(>=|<=|>|<|=)?(.+)$`)

func numberCond(col string, t searchTerm, arg func(any) string) (string, error) {
	if len(t.values) != 1 {
		return "", badSearch("%s takes one number, like %s:>100", t.key, t.key)
	}
	m := rangeOp.FindStringSubmatch(t.values[0])
	op := m[1]
	if op == "" {
		op = "="
	}
	n, err := strconv.ParseInt(m[2], 10, 64)
	if err != nil || n < 0 {
		return "", badSearch("%s:%s isn't a number; try %s:>100", t.key, t.raw, t.key)
	}
	return col + " " + op + " " + arg(n), nil
}

var relTime = regexp.MustCompile(`^([+-])(\d{1,6})([mhdw])$`)

// timeCond: age:-24h (within the last 24 hours), age:+7d (more than 7 days ago), or a date with <, >, <=, >=.
func timeCond(col string, t searchTerm, now time.Time, arg func(any) string) (string, error) {
	if len(t.values) != 1 {
		return "", badSearch("%s takes one time, like %s:-24h", t.key, t.key)
	}
	v := t.values[0]
	if m := relTime.FindStringSubmatch(v); m != nil {
		n, _ := strconv.Atoi(m[2])
		unit := map[string]time.Duration{"m": time.Minute, "h": time.Hour, "d": 24 * time.Hour, "w": 7 * 24 * time.Hour}[m[3]]
		at := now.Add(-time.Duration(n) * unit)
		if m[1] == "-" {
			return col + " >= " + arg(at), nil
		}
		return col + " < " + arg(at), nil
	}
	m := rangeOp.FindStringSubmatch(v)
	op := m[1]
	if op == "" || op == "=" {
		return "", badSearch("%s:%s: use -24h (within the last 24 hours), +7d (longer ago) or a date with > or <", t.key, t.raw)
	}
	var at time.Time
	var err error
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02"} {
		if at, err = time.ParseInLocation(layout, m[2], time.UTC); err == nil {
			break
		}
	}
	if err != nil {
		return "", badSearch("%s:%s: %q isn't a date like 2026-03-01", t.key, t.raw, m[2])
	}
	return col + " " + op + " " + arg(at), nil
}
