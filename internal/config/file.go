package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Settings are every ERRORLENS_* setting. An errorlens.yaml file may set any of them, by the same name in
// lowercase without the prefix (database_url, email_provider, ...). Environment variables win over the file.
var Settings = []string{
	"ALLOW_PRIVATE_WEBHOOKS", "DATABASE_URL", "EMAIL_API_KEY", "EMAIL_FROM", "EMAIL_PROVIDER", "ENCRYPTION_KEY", "ENCRYPTION_KEY_PREVIOUS",
	"FREE_EVENT_QUOTA", "LISTEN_ADDR", "LOG_LEVEL", "MAILGUN_DOMAIN", "MAILGUN_REGION", "METRICS_ADDR",
	"OIDC_ALLOWED_DOMAINS", "OIDC_AUTO_JOIN_ORG", "OIDC_CLIENT_ID", "OIDC_CLIENT_SECRET", "OIDC_DEFAULT_ROLE",
	"OIDC_ISSUER", "OIDC_NAME", "PUBLIC_URL", "SESSION_TTL", "SES_ACCESS_KEY_ID", "SES_REGION",
	"SES_SECRET_ACCESS_KEY", "SES_SESSION_TOKEN", "SIGNUP_ENABLED", "SMTP_FROM", "SMTP_HOST", "SMTP_PASSWORD",
	"SMTP_PORT", "SMTP_USERNAME", "STRIPE_PLANS", "STRIPE_SECRET_KEY", "STRIPE_WEBHOOK_SECRET", "TENANT_DOMAIN",
	"TRUSTED_PROXIES", "WORKERS",
}

// DefaultFile is read when ERRORLENS_CONFIG isn't set and the file exists.
const DefaultFile = "/etc/errorlens/errorlens.yaml"

// FileEnv is the result of reading the configuration file.
type FileEnv struct {
	Path     string   // file read, "" when none
	Warnings []string // e.g. a file others can read
	values   map[string]string
}

// Getenv looks a setting up: the environment first, then the file.
func (f *FileEnv) Getenv(key string) string {
	if v, ok := os.LookupEnv(key); ok {
		return v
	}
	return f.values[key]
}

// ReadFile reads ERRORLENS_CONFIG (which must exist when set) or, if present, DefaultFile.
func ReadFile() (*FileEnv, error) {
	path, explicit := os.LookupEnv("ERRORLENS_CONFIG")
	if !explicit || path == "" {
		path = DefaultFile
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) && !explicit {
		return &FileEnv{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("config file: %w", err)
	}
	f, err := ParseFile(data)
	if err != nil {
		return nil, fmt.Errorf("config file %s: %w", path, err)
	}
	f.Path = path
	if st, err := os.Stat(path); err == nil && st.Mode().Perm()&0o077 != 0 {
		f.Warnings = append(f.Warnings, fmt.Sprintf("%s can be read by other users (mode %o); it may hold secrets: chmod 600 it", path, st.Mode().Perm()))
	}
	return f, nil
}

// ParseFile parses errorlens.yaml: a flat map of setting names (lowercase, no prefix) to values. Lists are
// joined with commas (trusted_proxies, oidc_allowed_domains). Unknown names are an error, so typos show up.
func ParseFile(data []byte) (*FileEnv, error) {
	var raw map[string]any
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	known := map[string]bool{}
	for _, s := range Settings {
		known[s] = true
	}
	f := &FileEnv{values: map[string]string{}}
	var unknown []string
	for k, v := range raw {
		name := strings.ToUpper(strings.TrimPrefix(strings.ToLower(k), "errorlens_"))
		if !known[name] {
			unknown = append(unknown, k)
			continue
		}
		switch t := v.(type) {
		case nil:
		case []any:
			parts := make([]string, len(t))
			for i, p := range t {
				parts[i] = fmt.Sprint(p)
			}
			f.values["ERRORLENS_"+name] = strings.Join(parts, ",")
		case map[string]any:
			return nil, fmt.Errorf("%s: expected a value, not a section", k)
		default:
			f.values["ERRORLENS_"+name] = fmt.Sprint(t)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return nil, fmt.Errorf("unknown setting(s) %s (names are the ERRORLENS_* variables, lowercase, without the prefix)", strings.Join(unknown, ", "))
	}
	return f, nil
}
