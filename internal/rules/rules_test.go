package rules

import (
	"strings"
	"testing"
)

var billing = &Event{
	Level:   "error",
	Message: "Payment declined: card 4242",
	URL:     "https://shop.example.com/checkout/pay",
	Tags:    map[string]string{"service": "payments"},
	Exceptions: []Exception{{
		Type: "CardError", Value: "Payment declined", Module: "stripe.error",
		Frames: []Frame{
			{Path: "src/billing/charge.py", AbsPath: "/srv/app/src/billing/charge.py", Module: "billing.charge", Function: "charge"},
			{Path: "site-packages/stripe/api.py", Module: "stripe.api", Function: "request"},
		},
	}},
	Environment: "production",
	Release:     "shop@2.4.1",
}

func TestOwnership(t *testing.T) {
	rs, err := ParseOwnership(`
# who owns what
path:src/*                   dev@example.com
path:src/billing/*           Ann@Example.com bob@example.com   # payments team
url:*/admin/*                admin@example.com
tags.service:search          search@example.com
`)
	if err != nil {
		t.Fatal(err)
	}
	if got, line := rs.Owners(billing); strings.Join(got, ",") != "ann@example.com,bob@example.com" || line != 4 {
		t.Fatalf("owners = %v (line %d)", got, line)
	}
	if got := rs.AllOwners(); len(got) != 5 {
		t.Fatalf("all owners = %v", got)
	}
	// the absolute path matches a pattern written from the project root, and so does a deeper one
	for _, pat := range []string{"path:/srv/app/src/billing/*", "path:billing/charge.py", "module:billing.*", "function:charge",
		"type:Card*", "value:payment*", "message:*declined*", "level:ERROR", "environment:prod*", "release:shop@2.*",
		"url:https://shop.example.com/*", "tags.service:payments", "type:CardError function:charge"} {
		rs, err := ParseOwnership(pat + " x@example.com")
		if err != nil {
			t.Fatalf("%s: %v", pat, err)
		}
		if o, _ := rs.Owners(billing); o == nil {
			t.Errorf("%s didn't match", pat)
		}
	}
	for _, pat := range []string{"path:billing/*.js", "type:carderror", "function:charg", "tags.team:payments", "url:*/admin/*",
		"type:CardError function:refund", "module:billing"} {
		rs, _ := ParseOwnership(pat + " x@example.com")
		if o, _ := rs.Owners(billing); o != nil {
			t.Errorf("%s matched", pat)
		}
	}
}

func TestGrouping(t *testing.T) {
	rs, err := ParseGrouping(`
type:TimeoutError                       -> timeouts
message:"*declined*" level:error        -> payments, declined
path:vendor/*                           -> {{ default }}, vendor
`)
	if err != nil {
		t.Fatal(err)
	}
	if got := rs.Fingerprint(billing); strings.Join(got, "|") != "payments|declined" {
		t.Fatalf("fingerprint = %v", got)
	}
	if rs.Fingerprint(&Event{Level: "info", Message: "hello"}) != nil {
		t.Fatal("matched an unrelated event")
	}
}

func TestErrors(t *testing.T) {
	for text, want := range map[string]string{
		"path:src/* not-an-email":                    `"not-an-email" isn't a matcher`,
		"ann@example.com path:src/*":                 "put the matchers first",
		"ann@example.com":                            "a rule needs a matcher",
		"path:src/*":                                 "at least one owner",
		"colour:red ann@example.com":                 `unknown matcher "colour"`,
		"path: ann@example.com":                      `isn't a matcher`,
		`message:"oops ann@example.com`:              "quote isn't closed",
		"\n\npath:src/* ann@":                        "line 3:",
		strings.Repeat("x", MaxBytes+1):              "too long",
		strings.Repeat("path:a b@c.d\n", MaxRules+1): "at most 500 rules",
	} {
		if _, err := ParseOwnership(text); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%.40q: err = %v, want %q", text, err, want)
		}
	}
	for text, want := range map[string]string{
		"type:KeyError":         "after ->",
		"-> name":               "needs a matcher",
		"type:KeyError ->  ,  ": "is empty",
		"type:KeyError -> " + strings.Repeat("a", 201): "at most 200",
	} {
		if _, err := ParseGrouping(text); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%.40q: err = %v, want %q", text, err, want)
		}
	}
}

func FuzzParse(f *testing.F) {
	f.Add("path:src/* a@b.c\ntype:\"x y\" -> z")
	f.Fuzz(func(t *testing.T, s string) {
		if rs, err := ParseOwnership(s); err == nil {
			rs.Owners(billing)
		}
		if rs, err := ParseGrouping(s); err == nil {
			rs.Fingerprint(billing)
		}
	})
}
