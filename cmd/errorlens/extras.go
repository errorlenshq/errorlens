package main

import (
	"context"
	"github.com/errorlenshq/errorlens/internal/custommetrics"
	"github.com/errorlenshq/errorlens/internal/mail"
	"log/slog"

	"github.com/errorlenshq/errorlens/internal/api"
	"github.com/errorlenshq/errorlens/internal/config"
	"github.com/errorlenshq/errorlens/internal/db"
	"github.com/errorlenshq/errorlens/internal/monitor"
	"github.com/errorlenshq/errorlens/internal/notify"
	"github.com/errorlenshq/errorlens/internal/perf"
	"github.com/errorlenshq/errorlens/internal/queue"
)

func monitorService(d *db.DB, log *slog.Logger, cfg *config.Config) *monitor.Service {
	return &monitor.Service{DB: d, Log: log, HTTP: notify.NewHTTPClient(cfg.AllowPrivateWebhooks), OrgURL: cfg.OrgURL}
}

// registerExtraJobs wires performance and monitor background jobs.
func registerExtraJobs(w *queue.Worker, d *db.DB, log *slog.Logger, cfg *config.Config, mailer mail.Mailer) {
	m := monitorService(d, log, cfg)
	w.Handle(perf.JobKind, perf.Store(d))
	w.Handle(custommetrics.JobKind, custommetrics.Store(d))
	w.Handle(monitor.UptimeJob, m.CheckUptime)
	w.Handle(monitor.NotifyJob, m.Notify(&notify.Sender{HTTP: notify.NewHTTPClient(cfg.AllowPrivateWebhooks), Mail: mailer}))
	w.Handle(api.MetricAlertNotifyJob, api.MetricAlertNotify(d, &notify.Sender{HTTP: notify.NewHTTPClient(cfg.AllowPrivateWebhooks), Mail: mailer}, cfg.OrgURL, log))
}

// registerExtraIngest wires cron check-ins into ingestion.
func registerExtraIngest(s *api.Server, d *db.DB, log *slog.Logger, cfg *config.Config) {
	s.Ingest().Monitors = monitorService(d, log, cfg)
}

// runSchedulers runs periodic jobs until ctx is done.
func runSchedulers(ctx context.Context, d *db.DB, log *slog.Logger, cfg *config.Config) {
	go api.RunMetricAlerts(ctx, d, log)
	monitorService(d, log, cfg).Run(ctx)
}
