// Command errorlens runs the ErrorLens server.
//
//	errorlens serve      run migrations, then serve the UI, API and background worker
//	errorlens migrate    apply database migrations and exit
//	errorlens version    print the version
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"github.com/errorlenshq/errorlens/internal/mail"
	"github.com/errorlenshq/errorlens/internal/metrics"
	"github.com/errorlenshq/errorlens/internal/profiles"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/errorlenshq/errorlens/internal/alert"
	"github.com/errorlenshq/errorlens/internal/api"
	"github.com/errorlenshq/errorlens/internal/billing"
	"github.com/errorlenshq/errorlens/internal/config"
	"github.com/errorlenshq/errorlens/internal/crypto"
	"github.com/errorlenshq/errorlens/internal/db"
	"github.com/errorlenshq/errorlens/internal/forward"
	"github.com/errorlenshq/errorlens/internal/logs"
	"github.com/errorlenshq/errorlens/internal/notify"
	"github.com/errorlenshq/errorlens/internal/process"
	"github.com/errorlenshq/errorlens/internal/queue"
	"github.com/errorlenshq/errorlens/internal/retention"
	"github.com/errorlenshq/errorlens/internal/sourcemap"
	"github.com/errorlenshq/errorlens/internal/usage"
	"github.com/errorlenshq/errorlens/internal/version"
	"github.com/errorlenshq/errorlens/web"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Fprint(os.Stderr, `Usage: errorlens <command> [flags]

Commands:
  serve     Run the server (applies migrations first unless -no-migrate)
  migrate   Apply database migrations and exit
  version   Print version information
  healthcheck  Exit 0 if the local server answers /healthz (used by the Docker image)
  sourcemaps upload   Upload JavaScript source maps for a release (see --help)
  releases set-commits  Send a release's commits from the git repository here (suspect commits, "Fixes EL-123")
  releases deploy     Record a deploy of a release to an environment
  demo --dsn DSN      Send realistic sample data to a project
  email-test --to ADDRESS   Send a test email with the configured provider
  rotate-encryption-key     Move every organization key to a new ERRORLENS_ENCRYPTION_KEY

Configuration is read from environment variables and, if present, a YAML file (ERRORLENS_CONFIG,
default /etc/errorlens/errorlens.yaml) with the same names in lowercase without the prefix,
e.g. "public_url: https://errors.example.com". Environment variables win.
  ERRORLENS_DATABASE_URL   Postgres connection URL (required)
  ERRORLENS_PUBLIC_URL     External URL, used for DSNs and cookies (default http://localhost:8080)
  ERRORLENS_LISTEN_ADDR    Listen address (default :8080)
  ERRORLENS_LOG_LEVEL      debug | info | warn | error (default info)
  ERRORLENS_WORKERS        Background jobs run at once (default 16)
  ERRORLENS_METRICS_ADDR   Serve Prometheus /metrics on this host:port, e.g. 127.0.0.1:9090 (off if unset)
  ERRORLENS_SESSION_TTL    Login session lifetime (default 336h)
  ERRORLENS_TRUSTED_PROXIES  Comma-separated proxy IPs/CIDRs whose X-Forwarded-For is trusted
  ERRORLENS_EMAIL_PROVIDER   smtp | sendgrid | resend | ses | postmark | mailgun | brevo (email off if unset)
  ERRORLENS_EMAIL_FROM       Sender, e.g. "ErrorLens <alerts@example.com>" (verified with the provider)
  ERRORLENS_EMAIL_API_KEY    API key for sendgrid, resend, postmark (server token), mailgun, brevo
  ERRORLENS_SMTP_HOST, _PORT, _USERNAME, _PASSWORD   SMTP (port 465: TLS, others: STARTTLS)
  ERRORLENS_MAILGUN_DOMAIN, _REGION (us|eu)   Mailgun sending domain
  ERRORLENS_SES_REGION, _ACCESS_KEY_ID, _SECRET_ACCESS_KEY   Amazon SES (or the AWS_* variables)
  ERRORLENS_ALLOW_PRIVATE_WEBHOOKS  Allow alert webhooks to private addresses (default false)
  ERRORLENS_SIGNUP_ENABLED   Let anyone create an organization (hosted mode, default false)
  ERRORLENS_ENCRYPTION_KEY   Base64 32-byte key; encrypts stored event payloads (openssl rand -base64 32)
  ERRORLENS_ENCRYPTION_KEY_PREVIOUS   The old key while rotating to a new ERRORLENS_ENCRYPTION_KEY
  ERRORLENS_FREE_EVENT_QUOTA Monthly events for organizations created by sign-up (default 5000)
  ERRORLENS_OIDC_ISSUER, _CLIENT_ID, _CLIENT_SECRET, _NAME, _AUTO_JOIN_ORG, _DEFAULT_ROLE, _ALLOWED_DOMAINS   SSO
  ERRORLENS_STRIPE_SECRET_KEY, _WEBHOOK_SECRET, _PLANS (id:price_id:events,...)   Hosted billing
`)
}

func run(args []string) error {
	if len(args) == 0 {
		printUsage()
		return errors.New("missing command")
	}
	switch args[0] {
	case "version", "-v", "--version":
		fmt.Printf("errorlens %s (%s)\n", version.Version, version.Commit)
		return nil
	case "migrate":
		return withDB(func(ctx context.Context, _ *config.Config, d *db.DB, log *slog.Logger) error {
			return migrate(ctx, d, log)
		})
	case "serve":
		fs := flag.NewFlagSet("serve", flag.ExitOnError)
		noMigrate := fs.Bool("no-migrate", false, "do not apply migrations on startup")
		role := fs.String("role", roleAll, "all | web (HTTP only) | worker (background jobs only)")
		_ = fs.Parse(args[1:])
		if *role != roleAll && *role != roleWeb && *role != roleWorker {
			return fmt.Errorf("--role must be all, web or worker")
		}
		return withDB(func(ctx context.Context, cfg *config.Config, d *db.DB, log *slog.Logger) error {
			if !*noMigrate {
				if err := migrate(ctx, d, log); err != nil {
					return err
				}
			}
			return serve(ctx, cfg, d, log, *role)
		})
	case "healthcheck":
		return healthcheck()
	case "email-test":
		return emailTestCmd(args[1:])
	case "rotate-encryption-key":
		return rotateKeyCmd()
	case "sourcemaps":
		return sourcemapsCmd(args[1:])
	case "releases":
		return releasesCmd(args[1:])
	case "demo":
		return demoCmd(args[1:])
	case "help", "-h", "--help":
		printUsage()
		return nil
	default:
		printUsage()
		return fmt.Errorf("unknown command %q", args[0])
	}
}

// openKeyring opens the encryption keyring, including the previous master key during a rotation.
func openKeyring(cfg *config.Config, d *db.DB, masterKey []byte) (*crypto.Keyring, error) {
	if cfg.EncryptionKeyPrevious == "" {
		return crypto.NewKeyring(d, masterKey)
	}
	prev, err := crypto.ParseMasterKey(cfg.EncryptionKeyPrevious)
	if err != nil {
		return nil, fmt.Errorf("ERRORLENS_ENCRYPTION_KEY_PREVIOUS: %w", err)
	}
	return crypto.NewKeyring(d, masterKey, prev)
}

// rotateKeyCmd re-wraps every organization's data key with the new master key.
func rotateKeyCmd() error {
	return withDB(func(ctx context.Context, cfg *config.Config, d *db.DB, log *slog.Logger) error {
		if cfg.EncryptionKeyPrevious == "" {
			return errors.New("set ERRORLENS_ENCRYPTION_KEY to the new key and ERRORLENS_ENCRYPTION_KEY_PREVIOUS to the current one, then run this again")
		}
		master, err := crypto.ParseMasterKey(cfg.EncryptionKey)
		if err != nil {
			return err
		}
		k, err := openKeyring(cfg, d, master)
		if err != nil {
			return err
		}
		n, err := k.RotateAll(ctx)
		if err != nil {
			return fmt.Errorf("rotation stopped, nothing changed: %w", err)
		}
		fmt.Printf("Re-wrapped %d organization key(s) with the new master key and checked each one.\n"+
			"Remove ERRORLENS_ENCRYPTION_KEY_PREVIOUS and restart; keep a copy of the old key until your backups no longer need it.\n", n)
		return nil
	})
}

// startMetrics serves Prometheus metrics on cfg.MetricsAddr, a listener of its own, so they never reach the
// public port. Off when the address is empty.
func startMetrics(ctx context.Context, cfg *config.Config, d *db.DB, log *slog.Logger) {
	if cfg.MetricsAddr == "" {
		return
	}
	metrics.SetBuildInfo(version.Version, version.Commit)
	metrics.RegisterDB(d.Pool)
	if host, _, _ := net.SplitHostPort(cfg.MetricsAddr); host == "" || !isLoopback(host) {
		log.Warn("metrics listen on a non-loopback address: make sure only your monitoring can reach it", "addr", cfg.MetricsAddr)
	}
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", metrics.Handler())
	srv := &http.Server{Addr: cfg.MetricsAddr, Handler: mux, ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 30 * time.Second}
	go func() {
		log.Info("metrics listening", "addr", cfg.MetricsAddr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("metrics listener", "err", err)
		}
	}()
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// emailTestCmd sends one message with the configured provider, so email settings can be checked before
// (or without) starting the server.
func emailTestCmd(args []string) error {
	fs := flag.NewFlagSet("email-test", flag.ExitOnError)
	to := fs.String("to", "", "address to send the test email to")
	_ = fs.Parse(args)
	if *to == "" {
		return errors.New("usage: errorlens email-test --to you@example.com")
	}
	cfg, _, err := loadConfig()
	if err != nil {
		return err
	}
	m, err := mail.New(cfg)
	if err != nil {
		return fmt.Errorf("email settings: %w", err)
	}
	if m == nil {
		return errors.New("email is not configured: set ERRORLENS_EMAIL_PROVIDER (see errorlens help)")
	}
	if err := m.Send(context.Background(), mail.TestMessage(*to, cfg.PublicURL.String())); err != nil {
		return fmt.Errorf("sending with %s failed: %w", cfg.Email.Provider, err)
	}
	fmt.Printf("Sent a test email to %s with %s. Check the inbox (and the spam folder).\n", *to, cfg.Email.Provider)
	return nil
}

// loadConfig reads settings from the environment and, when present, errorlens.yaml.
func loadConfig() (*config.Config, *config.FileEnv, error) {
	f, err := config.ReadFile()
	if err != nil {
		return nil, nil, err
	}
	cfg, err := config.Load(f.Getenv)
	return cfg, f, err
}

func withDB(fn func(context.Context, *config.Config, *db.DB, *slog.Logger) error) error {
	cfg, file, err := loadConfig()
	if err != nil {
		return err
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: cfg.LogLevel}))
	if file.Path != "" {
		log.Info("configuration file", "path", file.Path)
	}
	for _, w := range file.Warnings {
		log.Warn(w)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var d *db.DB
	// Retry briefly so `docker compose up` works while Postgres is starting.
	for attempt := 1; ; attempt++ {
		d, err = db.Open(ctx, cfg.DatabaseURL)
		if err == nil {
			break
		}
		if attempt == 30 || ctx.Err() != nil {
			return fmt.Errorf("database: %w", err)
		}
		log.Warn("waiting for database", "attempt", attempt, "err", err)
		select {
		case <-ctx.Done():
		case <-time.After(2 * time.Second):
		}
	}
	defer d.Close()
	return fn(ctx, cfg, d, log)
}

func migrate(ctx context.Context, d *db.DB, log *slog.Logger) error {
	applied, err := d.Migrate(ctx)
	if err != nil {
		return err
	}
	log.Info("migrations up to date", "applied", applied)
	return nil
}

// Roles let large installs run HTTP servers and background workers separately.
const (
	roleAll    = "all"
	roleWeb    = "web"
	roleWorker = "worker"
)

func serve(ctx context.Context, cfg *config.Config, d *db.DB, log *slog.Logger, role string) error {
	mailer, err := mail.New(cfg)
	if err != nil {
		return fmt.Errorf("email settings: %w", err)
	}
	if mailer == nil {
		log.Info("email is not configured: invitations show a link to share, password resets need an administrator")
	}
	startMetrics(ctx, cfg, d, log)
	masterKey, err := crypto.ParseMasterKey(cfg.EncryptionKey)
	if err != nil {
		return err
	}
	keyring, err := openKeyring(cfg, d, masterKey)
	if err != nil {
		return err
	}
	if keyring != nil {
		log.Info("event payload encryption enabled")
	}
	stripe, err := billing.FromEnv(cfg.Getenv)
	if err != nil {
		return err
	}
	oidcCfg := api.OIDCFromEnv(cfg.Getenv)

	var wg sync.WaitGroup
	bg := func(fn func(context.Context)) {
		wg.Add(1)
		go func() { defer wg.Done(); fn(ctx) }()
	}

	if role == roleAll || role == roleWorker {
		worker := queue.NewWorker(d.Pool, log)
		worker.Concurrency = cfg.Workers
		worker.Handle(logs.JobKind, logs.Store(d))
		alerts := &alert.Engine{
			DB:     d,
			Log:    log,
			Sender: &notify.Sender{HTTP: notify.NewHTTPClient(cfg.AllowPrivateWebhooks), Mail: mailer},
			OrgURL: cfg.OrgURL,
		}
		forwarder := &forward.Service{DB: d, Keyring: keyring, HTTP: notify.NewHTTPClient(cfg.AllowPrivateWebhooks), Log: log}
		worker.Handle(process.JobKind, (&process.Processor{
			DB: d, Keyring: keyring, SourceMaps: &sourcemap.Resolver{DB: d},
			OnOutcome: func(ctx context.Context, job *process.Job, ev *process.Event, out process.Outcome) {
				alerts.OnOutcome(ctx, job, ev, out)
				forwarder.OnOutcome(ctx, job, ev, out)
			},
		}).Handle)
		worker.Handle(forward.JobKind, forwarder.Deliver)
		worker.Handle(api.OrgPurgeJob, api.PurgeOrg(d))
		worker.Handle(alert.EvaluateJob, alerts.Evaluate)
		worker.Handle(alert.DeliverJob, alerts.Deliver)
		registerExtraJobs(worker, d, log, cfg, mailer)
		worker.Handle(profiles.JobKind, profiles.Store(d, keyring))
		bg(worker.Run)
		bg(func(ctx context.Context) { process.RunFlusher(ctx, d, log, time.Second) })
		bg(func(ctx context.Context) { retention.Run(ctx, d, log) })
		bg(func(ctx context.Context) { runSchedulers(ctx, d, log, cfg) })
		bg(func(ctx context.Context) { api.RunWorkflowNotifications(ctx, d, mailer, cfg.OrgURL, log) })
		log.Info("background worker started")
	}

	if role == roleWorker {
		<-ctx.Done()
		log.Info("shutting down")
		wg.Wait()
		return nil
	}

	meter := usage.NewMeter(d, log)
	srvAPI := api.New(cfg, d, log, web.FS()).WithKeyring(keyring).WithBilling(stripe).WithOIDC(oidcCfg).WithSAML(api.SAMLFromEnv(nil)).WithMailer(mailer)
	srvAPI.Ingest().Meter = meter
	registerExtraIngest(srvAPI, d, log, cfg)
	bg(meter.Run)

	srv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           srvAPI.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() {
		log.Info("errorlens listening", "addr", cfg.ListenAddr, "public_url", cfg.PublicURL.String(), "role", role, "version", version.Version)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
	}
	log.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	err = srv.Shutdown(shutdownCtx)
	wg.Wait()
	return err
}

// healthcheck asks the local server's /healthz; the container image has no shell or curl, so Docker's
// HEALTHCHECK runs the binary itself. Exits non-zero when the server doesn't answer 200 within 3 seconds.
func healthcheck() error {
	addr := os.Getenv("ERRORLENS_LISTEN_ADDR")
	if f, err := config.ReadFile(); err == nil {
		addr = f.Getenv("ERRORLENS_LISTEN_ADDR")
	}
	if addr == "" {
		addr = ":8080"
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("healthcheck: bad ERRORLENS_LISTEN_ADDR %q", addr)
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://" + net.JoinHostPort(host, port) + "/healthz")
	if err != nil {
		return fmt.Errorf("healthcheck: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("healthcheck: status %d", resp.StatusCode)
	}
	return nil
}
