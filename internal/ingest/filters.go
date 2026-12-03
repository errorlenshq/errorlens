package ingest

import (
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strings"
)

// Filters are a project's inbound filters: error events they match are dropped before storage and don't
// count against the quota (they're counted as "filtered").
type Filters struct {
	BrowserExtensions bool
	Localhost         bool
	WebCrawlers       bool
	messages          []*regexp.Regexp
	releases          []*regexp.Regexp
}

// MaxFilterPatterns and MaxFilterPatternLen bound what a project can configure.
const (
	MaxFilterPatterns   = 100
	MaxFilterPatternLen = 200
)

// NewFilters compiles the glob patterns ("*" matches anything; case-insensitive; the whole text must match).
func NewFilters(extensions, localhost, crawlers bool, messages, releases []string) (*Filters, error) {
	f := &Filters{BrowserExtensions: extensions, Localhost: localhost, WebCrawlers: crawlers}
	var err error
	if f.messages, err = globs(messages); err != nil {
		return nil, err
	}
	if f.releases, err = globs(releases); err != nil {
		return nil, err
	}
	if !extensions && !localhost && !crawlers && len(f.messages) == 0 && len(f.releases) == 0 {
		return nil, nil
	}
	return f, nil
}

// ValidateGlobs checks patterns a user entered.
func ValidateGlobs(patterns []string) error {
	_, err := globs(patterns)
	return err
}

func globs(patterns []string) ([]*regexp.Regexp, error) {
	if len(patterns) > MaxFilterPatterns {
		return nil, fmt.Errorf("at most %d patterns", MaxFilterPatterns)
	}
	var out []*regexp.Regexp
	for _, p := range patterns {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if len(p) > MaxFilterPatternLen {
			return nil, fmt.Errorf("pattern longer than %d characters: %.40s…", MaxFilterPatternLen, p)
		}
		parts := strings.Split(p, "*")
		for i := range parts {
			parts[i] = regexp.QuoteMeta(parts[i])
		}
		out = append(out, regexp.MustCompile(`(?is)^`+strings.Join(parts, `.*`)+`$`))
	}
	return out, nil
}

// Match returns the name of the filter that drops ev, or "" to keep it.
func (f *Filters) Match(ev map[string]any) string {
	if f == nil {
		return ""
	}
	if f.BrowserExtensions && fromBrowserExtension(ev) {
		return "browser_extension"
	}
	if f.Localhost && fromLocalhost(ev) {
		return "localhost"
	}
	if f.WebCrawlers && crawlerUA.MatchString(userAgent(ev)) {
		return "web_crawler"
	}
	if len(f.releases) > 0 {
		if rel, _ := ev["release"].(string); rel != "" && anyMatch(f.releases, rel) {
			return "release"
		}
	}
	if len(f.messages) > 0 {
		for _, m := range messages(ev) {
			if anyMatch(f.messages, m) {
				return "error_message"
			}
		}
	}
	return ""
}

func anyMatch(res []*regexp.Regexp, s string) bool {
	for _, re := range res {
		if re.MatchString(s) {
			return true
		}
	}
	return false
}

var extensionSchemes = []string{"chrome-extension://", "moz-extension://", "safari-extension://", "safari-web-extension://",
	"ms-browser-extension://", "edge-extension://"}

// extensionNoise are errors injected by common browser extensions and toolbars, not by the page.
var extensionNoise = regexp.MustCompile(`(?i)(top\.GLOBALS|originalCreateNotification|canvas\.contentDocument|` +
	`MyApp_RemoveAllHighlights|atomicFindClose|jigsaw is not defined|ComboSearch is not defined|conduitPage|` +
	`http://loading\.retry\.widdit\.com/|Can't find variable: ZiteReader|EBCallBackMessageReceived|` +
	`_gCrWeb)`)

func fromBrowserExtension(ev map[string]any) bool {
	for _, fr := range frames(ev) {
		for _, k := range []string{"abs_path", "filename", "module"} {
			if s, _ := fr[k].(string); s != "" {
				for _, scheme := range extensionSchemes {
					if strings.HasPrefix(strings.ToLower(s), scheme) {
						return true
					}
				}
			}
		}
	}
	for _, m := range messages(ev) {
		if extensionNoise.MatchString(m) {
			return true
		}
	}
	return false
}

func fromLocalhost(ev map[string]any) bool {
	if req, ok := ev["request"].(map[string]any); ok {
		if raw, _ := req["url"].(string); raw != "" {
			if u, err := url.Parse(raw); err == nil && isLocalHost(u.Hostname()) {
				return true
			}
		}
	}
	if user, ok := ev["user"].(map[string]any); ok {
		if ip, _ := user["ip_address"].(string); ip != "" {
			if p := net.ParseIP(ip); p != nil && p.IsLoopback() {
				return true
			}
		}
	}
	return false
}

func isLocalHost(h string) bool {
	h = strings.ToLower(strings.TrimSuffix(h, "."))
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && (ip.IsLoopback() || ip.IsUnspecified())
}

// crawlerUA names search engines, SEO tools, archivers and monitoring bots. It lists them explicitly: a bare
// "bot" would also match real phones (e.g. "CUBOT").
var crawlerUA = regexp.MustCompile(`(?i)(googlebot|adsbot-google|mediapartners-google|google-inspectiontool|bingbot|bingpreview|` +
	`yandex(bot|images)|baiduspider|duckduckbot|slurp|facebookexternalhit|facebot|twitterbot|linkedinbot|ahrefsbot|` +
	`semrushbot|mj12bot|dotbot|rogerbot|exabot|ia_archiver|archive\.org_bot|seznambot|sogou|bytespider|petalbot|` +
	`applebot|gptbot|chatgpt-user|oai-searchbot|claudebot|claude-web|ccbot|amazonbot|perplexitybot|youbot|` +
	`headlesschrome|lighthouse|pingdom|uptimerobot|statuscake|site24x7|crawler|spider)`)

func userAgent(ev map[string]any) string {
	req, ok := ev["request"].(map[string]any)
	if !ok {
		return ""
	}
	switch h := req["headers"].(type) {
	case map[string]any:
		for k, v := range h {
			if strings.EqualFold(k, "user-agent") {
				s, _ := v.(string)
				return s
			}
		}
	case []any: // [[name, value], ...]
		for _, pair := range h {
			if p, ok := pair.([]any); ok && len(p) == 2 {
				if k, _ := p[0].(string); strings.EqualFold(k, "user-agent") {
					s, _ := p[1].(string)
					return s
				}
			}
		}
	}
	return ""
}

// messages are the texts an error is known by: "Type: value" per exception, and the log message.
func messages(ev map[string]any) []string {
	var out []string
	if exc, ok := ev["exception"].(map[string]any); ok {
		if vals, ok := exc["values"].([]any); ok {
			for _, v := range vals {
				if e, ok := v.(map[string]any); ok {
					t, _ := e["type"].(string)
					val, _ := e["value"].(string)
					switch {
					case t != "" && val != "":
						out = append(out, t+": "+val, val)
					case t != "":
						out = append(out, t)
					case val != "":
						out = append(out, val)
					}
				}
			}
		}
	}
	switch m := ev["message"].(type) {
	case string:
		out = append(out, m)
	case map[string]any:
		if s, _ := m["formatted"].(string); s != "" {
			out = append(out, s)
		} else if s, _ := m["message"].(string); s != "" {
			out = append(out, s)
		}
	}
	if le, ok := ev["logentry"].(map[string]any); ok {
		if s, _ := le["formatted"].(string); s != "" {
			out = append(out, s)
		} else if s, _ := le["message"].(string); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func frames(ev map[string]any) []map[string]any {
	var out []map[string]any
	add := func(st any) {
		s, ok := st.(map[string]any)
		if !ok {
			return
		}
		fs, _ := s["frames"].([]any)
		for _, f := range fs {
			if m, ok := f.(map[string]any); ok {
				out = append(out, m)
			}
		}
	}
	if exc, ok := ev["exception"].(map[string]any); ok {
		if vals, ok := exc["values"].([]any); ok {
			for _, v := range vals {
				if e, ok := v.(map[string]any); ok {
					add(e["stacktrace"])
				}
			}
		}
	}
	add(ev["stacktrace"])
	return out
}
