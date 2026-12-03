package ingest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/errorlenshq/errorlens/internal/jsonsafe"
	"github.com/errorlenshq/errorlens/internal/metrics"
)

// Content Security Policy violation reports, sent by browsers to the URL in the policy:
//
//	Content-Security-Policy: ...; report-uri https://host/api/1/security/?sentry_key=<key>
//	Reporting-Endpoints: csp="https://host/api/1/security/?sentry_key=<key>"  (with report-to csp)
//
// Each violation becomes a warning event grouped by directive and blocked host, so a site's policy problems
// show up as a handful of issues rather than one per page view.

const (
	maxReportBody = 64 << 10
	maxReports    = 100
)

// cspReport is the fields both report formats carry, under their two sets of names.
type cspReport struct {
	DocumentURI        string `json:"document-uri"`
	DocumentURL        string `json:"documentURL"`
	Referrer           string `json:"referrer"`
	BlockedURI         string `json:"blocked-uri"`
	BlockedURL         string `json:"blockedURL"`
	ViolatedDirective  string `json:"violated-directive"`
	EffectiveDirective string `json:"effective-directive"`
	EffectiveDir2      string `json:"effectiveDirective"`
	OriginalPolicy     string `json:"original-policy"`
	OriginalPolicy2    string `json:"originalPolicy"`
	SourceFile         string `json:"source-file"`
	SourceFile2        string `json:"sourceFile"`
	LineNumber         any    `json:"line-number"`
	LineNumber2        any    `json:"lineNumber"`
	ColumnNumber       any    `json:"column-number"`
	ColumnNumber2      any    `json:"columnNumber"`
	ScriptSample       string `json:"script-sample"`
	Sample             string `json:"sample"`
	Disposition        string `json:"disposition"`
	StatusCode         any    `json:"status-code"`
	StatusCode2        any    `json:"statusCode"`
}

func first(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func firstAny(vals ...any) string {
	for _, v := range vals {
		switch x := v.(type) {
		case float64:
			return strconv.FormatFloat(x, 'f', -1, 64)
		case string:
			if x != "" {
				return x
			}
		}
	}
	return ""
}

// cspNoiseSchemes are blocked URIs caused by browser extensions, not by the site: dropped as noise.
var cspNoiseSchemes = []string{"chrome-extension", "moz-extension", "safari-extension", "safari-web-extension",
	"ms-browser-extension", "chrome", "resource", "about", "webviewprogressproxy", "mxjscall", "jar"}

func (h *Handler) security(w http.ResponseWriter, r *http.Request) {
	key, status, msg := h.authenticate(r, "")
	if key == nil {
		fail(w, status, msg)
		return
	}
	body, err := readBody(w, r)
	if err != nil {
		fail(w, statusFor(err), err.Error())
		return
	}
	if len(body) > maxReportBody {
		fail(w, http.StatusRequestEntityTooLarge, "report too large")
		return
	}
	body = jsonsafe.NoNUL(body)
	var reports []cspReport
	var userAgent string
	trimmed := strings.TrimSpace(string(body))
	switch {
	case strings.HasPrefix(trimmed, "["): // Reporting API: application/reports+json
		var batch []struct {
			Type      string    `json:"type"`
			URL       string    `json:"url"`
			UserAgent string    `json:"user_agent"`
			Body      cspReport `json:"body"`
		}
		if err := json.Unmarshal(body, &batch); err != nil {
			fail(w, http.StatusBadRequest, "invalid report JSON")
			return
		}
		for _, b := range batch {
			if b.Type == "csp-violation" && len(reports) < maxReports {
				if b.Body.DocumentURL == "" {
					b.Body.DocumentURL = b.URL
				}
				reports = append(reports, b.Body)
				userAgent = b.UserAgent
			}
		}
	default: // report-uri: application/csp-report
		var single struct {
			Report *cspReport `json:"csp-report"`
		}
		if err := json.Unmarshal(body, &single); err != nil || single.Report == nil {
			fail(w, http.StatusBadRequest, "invalid CSP report")
			return
		}
		reports = append(reports, *single.Report)
	}
	if userAgent == "" {
		userAgent = r.Header.Get("User-Agent")
	}

	var events []map[string]any
	for _, rep := range reports {
		ev := cspEvent(rep, userAgent)
		if ev == nil {
			metrics.IngestItems.WithLabelValues("event", "filtered_csp_noise").Inc()
			continue
		}
		if reason := key.Filters.Match(ev); reason != "" {
			h.filtered(key, reason)
			continue
		}
		events = append(events, ev)
	}
	if !h.allow(w, key, len(events)) {
		return
	}
	for _, ev := range events {
		if _, err := h.enqueue(r.Context(), key, ev); err != nil {
			h.Log.Error("ingest: enqueue security report", "err", err)
			fail(w, http.StatusServiceUnavailable, "temporarily unavailable")
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// cspEvent turns a violation into an event, or nil for violations browser extensions cause.
func cspEvent(rep cspReport, userAgent string) map[string]any {
	blocked := first(rep.BlockedURI, rep.BlockedURL)
	directive := first(rep.EffectiveDirective, rep.EffectiveDir2, rep.ViolatedDirective)
	if i := strings.IndexByte(directive, ' '); i > 0 { // old browsers: "script-src 'self'"
		directive = directive[:i]
	}
	directive = strings.ToLower(directive)
	if directive == "" {
		directive = "unknown"
	}
	blockedLower := strings.ToLower(blocked)
	scheme, _, _ := strings.Cut(blockedLower, ":")
	for _, s := range cspNoiseSchemes {
		if scheme == s {
			return nil
		}
	}
	source := first(rep.SourceFile, rep.SourceFile2)
	if s := strings.ToLower(source); strings.Contains(s, "-extension://") {
		return nil
	}

	// what was blocked, in words: a host, inline code or eval
	kind := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(directive, "-src-elem"), "-src-attr"), "-src")
	var what, origin string
	switch {
	case blockedLower == "inline" || blockedLower == "'unsafe-inline'":
		what, origin = fmt.Sprintf("Blocked unsafe inline '%s'", kind), "inline"
	case blockedLower == "eval" || blockedLower == "'unsafe-eval'":
		what, origin = fmt.Sprintf("Blocked unsafe eval() '%s'", kind), "eval"
	case blockedLower == "wasm-eval":
		what, origin = fmt.Sprintf("Blocked WebAssembly '%s'", kind), "wasm-eval"
	case blockedLower == "data" || blockedLower == "blob" || blockedLower == "self":
		what, origin = fmt.Sprintf("Blocked '%s' from '%s:'", kind, blockedLower), blockedLower+":"
	default:
		origin = blocked
		if u, err := url.Parse(blocked); err == nil && u.Host != "" {
			origin = u.Host
		}
		if origin == "" {
			origin = "unknown"
		}
		what = fmt.Sprintf("Blocked '%s' from '%s'", kind, origin)
	}
	disposition := first(rep.Disposition, "enforce")

	csp := map[string]any{
		"document_uri": first(rep.DocumentURI, rep.DocumentURL), "blocked_uri": blocked, "effective_directive": directive,
		"violated_directive": rep.ViolatedDirective, "original_policy": first(rep.OriginalPolicy, rep.OriginalPolicy2),
		"source_file": source, "line_number": firstAny(rep.LineNumber, rep.LineNumber2),
		"column_number": firstAny(rep.ColumnNumber, rep.ColumnNumber2), "sample": first(rep.ScriptSample, rep.Sample),
		"disposition": disposition, "status_code": firstAny(rep.StatusCode, rep.StatusCode2), "referrer": rep.Referrer,
	}
	headers := map[string]any{}
	if userAgent != "" {
		headers["User-Agent"] = userAgent
	}
	if rep.Referrer != "" {
		headers["Referer"] = rep.Referrer
	}
	return map[string]any{
		"level":       "warning",
		"logger":      "csp",
		"platform":    "javascript",
		"message":     what,
		"culprit":     directive,
		"fingerprint": []any{"csp", directive, origin},
		"tags":        map[string]any{"csp.directive": directive, "csp.blocked": origin, "csp.disposition": disposition},
		"request":     map[string]any{"url": first(rep.DocumentURI, rep.DocumentURL), "headers": headers},
		"contexts":    map[string]any{"csp": csp},
	}
}
