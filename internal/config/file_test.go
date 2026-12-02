package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigFile(t *testing.T) {
	f, err := ParseFile([]byte(`
database_url: postgres://el:secret@db/errorlens
public_url: https://errors.example.com
workers: 24
signup_enabled: false
trusted_proxies: [10.0.0.0/8, 172.16.0.0/12]
ERRORLENS_EMAIL_PROVIDER: resend
email_api_key: re_123
email_from: ErrorLens <alerts@example.com>
`))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("ERRORLENS_WORKERS", "8") // the environment wins
	cfg, err := Load(f.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PublicURL.String() != "https://errors.example.com" || cfg.Workers != 8 || len(cfg.TrustedProxies) != 2 ||
		cfg.Email.Provider != "resend" || cfg.Email.APIKey != "re_123" || cfg.Getenv("ERRORLENS_SIGNUP_ENABLED") != "false" {
		t.Fatalf("config from file: %+v", cfg)
	}

	if _, err := ParseFile([]byte("databse_url: x\npubic_url: y\n")); err == nil || !strings.Contains(err.Error(), "databse_url, pubic_url") {
		t.Fatalf("typos not reported: %v", err)
	}
	if _, err := ParseFile([]byte("smtp:\n  host: x\n")); err == nil {
		t.Fatal("nested section accepted")
	}
	if _, err := ParseFile([]byte("public_url: [unclosed")); err == nil {
		t.Fatal("broken YAML accepted")
	}
}

func TestReadConfigFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "errorlens.yaml")
	if err := os.WriteFile(path, []byte("database_url: postgres://x/y\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ERRORLENS_CONFIG", path)
	f, err := ReadFile()
	if err != nil || f.Path != path || f.Getenv("ERRORLENS_DATABASE_URL") != "postgres://x/y" {
		t.Fatalf("read: %+v %v", f, err)
	}
	if len(f.Warnings) != 1 || !strings.Contains(f.Warnings[0], "chmod 600") {
		t.Fatalf("no warning for a world-readable file: %v", f.Warnings)
	}
	os.Chmod(path, 0o600)
	if f, _ := ReadFile(); len(f.Warnings) != 0 {
		t.Fatalf("warning for a private file: %v", f.Warnings)
	}
	t.Setenv("ERRORLENS_CONFIG", filepath.Join(dir, "missing.yaml"))
	if _, err := ReadFile(); err == nil {
		t.Fatal("a missing ERRORLENS_CONFIG file must be an error")
	}
}
