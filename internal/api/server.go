// Package api serves ErrorLens's HTTP endpoints: the JSON API used by the
// web UI, health checks, and the embedded single-page app.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/errorlenshq/errorlens/internal/mail"
	"github.com/errorlenshq/errorlens/internal/metrics"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/errorlenshq/errorlens/internal/auth"
	"github.com/errorlenshq/errorlens/internal/billing"
	"github.com/errorlenshq/errorlens/internal/config"
	"github.com/errorlenshq/errorlens/internal/crypto"
	"github.com/errorlenshq/errorlens/internal/db"
	"github.com/errorlenshq/errorlens/internal/ingest"
	"github.com/errorlenshq/errorlens/internal/notify"
	"github.com/errorlenshq/errorlens/internal/version"
)

const sessionCookie = "errorlens_session"

// Server holds dependencies for HTTP handlers.
type Server struct {
	cfg          *config.Config
	db           *db.DB
	log          *slog.Logger
	ui           fs.FS // built web UI; may be nil
	loginByIP    *auth.Limiter
	loginByEmail *auth.Limiter
	sender       *notify.Sender
	mailer       mail.Mailer // nil: email is not configured
	ingest       *ingest.Handler
	keyring      *crypto.Keyring
	billing      *billing.Stripe
	oidc         *oidcProvider
	saml         *samlProvider
	statusCache  sync.Map // public status pages, for a minute
}

// WithKeyring enables reading encrypted event payloads.
func (s *Server) WithKeyring(k *crypto.Keyring) *Server {
	s.keyring = k
	s.ingest.Keyring = k
	return s
}

// WithMailer sets how the server sends email (invitations, confirmations, password resets, email alerts).
func (s *Server) WithMailer(m mail.Mailer) *Server {
	s.mailer = m
	s.sender.Mail = m
	return s
}

// Ingest exposes the ingest handler so other features can register item types.
func (s *Server) Ingest() *ingest.Handler { return s.ingest }

// New builds a Server. ui is the static web bundle (nil disables the UI).
func New(cfg *config.Config, d *db.DB, log *slog.Logger, ui fs.FS) *Server {
	return &Server{
		cfg:          cfg,
		db:           d,
		log:          log,
		ui:           ui,
		loginByIP:    auth.NewLimiter(2*time.Second, 30),
		loginByEmail: auth.NewLimiter(30*time.Second, 10),
		sender:       &notify.Sender{HTTP: notify.NewHTTPClient(cfg.AllowPrivateWebhooks)},
		ingest:       ingest.NewHandler(d, log),
	}
}

// ingestKeysChanged drops cached DSN keys so changes apply immediately.
func (s *Server) ingestKeysChanged() { s.ingest.InvalidateCache() }

// Handler returns the root HTTP handler.
func (s *Server) Handler() http.Handler {
	r := chi.NewRouter()
	r.Use(realIP(s.cfg.TrustedProxies))
	r.Use(middleware.Recoverer)
	r.Use(s.securityHeaders)
	// Compress API JSON and the dashboard's files (5-10x smaller). Length-based
	// attacks on compressed responses (BREACH) need the victim's browser to
	// send authenticated cross-site requests; the session cookie is SameSite=Lax,
	// so such requests carry no session.
	// SDK ingest is skipped: its replies are a few bytes, and a compressor per in-flight request (~200 KB
	// each) is what ran a 512 MB server out of memory at 500 events/s.
	compress := middleware.Compress(5, "application/json", "text/html", "text/css", "application/javascript", "text/javascript", "image/svg+xml")
	r.Use(func(next http.Handler) http.Handler {
		zipped := compress(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if isIngestPath(r.URL.Path) {
				endpoint := ingestEndpoint(r.URL.Path)
				rec := &metrics.StatusRecorder{ResponseWriter: w}
				start := time.Now()
				next.ServeHTTP(rec, r)
				metrics.IngestDuration.WithLabelValues(endpoint).Observe(time.Since(start).Seconds())
				metrics.IngestRequests.WithLabelValues(endpoint, rec.Label()).Inc()
				return
			}
			zipped.ServeHTTP(w, r)
		})
	})

	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) })
	r.Get("/readyz", s.readyz)

	// SDK event ingestion: /api/{projectID}/envelope/ and /store/.
	s.ingest.Routes(r)

	// Payment provider webhooks authenticate by signature, not session.
	r.Post("/webhooks/stripe", s.stripeWebhook)

	r.Route("/scim/v2", s.scimRoutes)
	r.Get("/status/{slug}", s.publicStatusPage)
	r.Route("/auth/saml", func(r chi.Router) { s.samlRoutes(r) })

	r.Route("/api/0", func(r chi.Router) {
		r.Use(limitBody(1<<20, 64<<20))
		r.Use(s.sameOrigin)
		r.Use(s.loadSession)

		r.Get("/version", func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusOK, map[string]string{"version": version.Version})
		})
		r.Get("/setup/status", s.setupStatus)
		r.Post("/setup", s.setup)
		r.Post("/auth/login", s.login)
		r.Post("/auth/logout", s.logout)
		r.Post("/auth/login/mfa", s.loginMFA)
		r.Post("/auth/signup", s.signup)
		r.Post("/auth/verify-email", s.verifyEmail)
		r.Post("/auth/password/forgot", s.forgotPassword)
		r.Post("/auth/password/reset", s.resetPassword)
		r.Get("/auth/config", s.authConfig)
		r.Get("/auth/oidc/start", s.oidcStart)
		r.Get("/auth/oidc/callback", s.oidcCallback)
		r.Get("/invitations/{token}", s.getInvite)
		r.Post("/invitations/{token}/accept", s.acceptInvite)

		r.Group(func(r chi.Router) {
			r.Use(requireUser)
			r.Get("/auth/me", s.me)
			r.Post("/auth/account/close", s.closeAccount)
			r.Post("/auth/verify-email/resend", s.resendVerification)
			r.Post("/auth/password", s.changePassword)
			r.Get("/auth/mfa", s.mfaStatus)
			r.Post("/auth/mfa/setup", s.mfaSetup)
			r.Post("/auth/mfa/confirm", s.mfaConfirm)
			r.Post("/auth/mfa/disable", s.mfaDisable)
			r.Get("/auth/sessions", s.listSessions)
			r.Delete("/auth/sessions/{sessionID}", s.revokeSession)
			r.Delete("/auth/sessions", s.revokeOtherSessionsHandler) // everywhere but here
			r.Post("/organizations", s.createOrg)
			r.Route("/admin", func(r chi.Router) {
				r.Use(requireSuperuser)
				r.Get("/overview", s.adminOverview)
				r.Get("/organizations", s.adminListOrgs)
				r.Get("/organizations/{orgID}", s.adminGetOrg)
				r.Put("/organizations/{orgID}", s.adminUpdateOrg)
				r.Post("/organizations/{orgID}/suspend", s.adminSuspendOrg)
				r.Post("/organizations/{orgID}/delete", s.adminDeleteOrg)
				r.Get("/users", s.adminListUsers)
				r.Get("/users/{userID}", s.adminGetUser)
				r.Put("/users/{userID}", s.adminUpdateUser)
				r.Post("/users/{userID}/logout", s.adminLogoutUser)
				r.Post("/users/{userID}/reset-2fa", s.adminResetMFA)
				r.Post("/users/{userID}/delete", s.adminDeleteUser)
				r.Get("/plans", s.adminPlans)
				r.Post("/plans", s.adminCreatePlan)
				r.Put("/plans/{planID}", s.adminUpdatePlan)
				r.Delete("/plans/{planID}", s.adminDeletePlan)
				r.Get("/jobs", s.adminJobs)
				r.Post("/jobs/retry", s.adminRetryJobs)
				r.Post("/jobs/discard", s.adminDiscardJobs)
				r.Get("/audit-log", s.adminAudit)
				r.Get("/email", s.adminEmail)
				r.Post("/email/test", s.adminEmailTest)
			})
			r.Route("/organizations/{org}", func(r chi.Router) {
				r.Use(s.loadOrg)
				r.Get("/projects", s.listProjects)
				r.With(requireRole("owner", "admin")).Post("/projects", s.createProject)
				r.With(requireRole("owner", "admin")).Get("/audit-log", s.listAuditLog)

				r.Get("/issues", s.listIssues)
				r.Get("/issues/{issueID}", s.getIssue)
				member := requireRole("owner", "admin", "member")
				r.With(member).Put("/issues", s.bulkUpdateIssues)
				r.With(member).Post("/issues/merge", s.mergeIssues)
				r.Get("/issues/{issueID}/merged", s.listMergedIssues)
				r.Get("/issues/{issueID}/similar", s.listSimilarIssues)
				r.Get("/issues/{issueID}/feedback", s.issueFeedback)
				r.Get("/feedback", s.listFeedback)
				r.Get("/attachments/{attachmentID}", s.downloadAttachment)
				r.With(member).Put("/feedback/{feedbackID}", s.updateFeedback)
				r.With(requireRole("owner", "admin")).Delete("/feedback/{feedbackID}", s.deleteFeedback)
				r.With(member).Post("/issues/{issueID}/unmerge", s.unmergeIssue)
				r.With(member).Put("/issues/{issueID}", s.updateIssue)
				r.Get("/issues/{issueID}/activity", s.listIssueActivity)
				r.Get("/saved-searches", s.listSavedSearches)
				r.Post("/saved-searches", s.createSavedSearch)
				r.Delete("/saved-searches/{searchID}", s.deleteSavedSearch)
				r.Get("/environments", s.listEnvironments)
				r.With(member).Post("/issues/{issueID}/comments", s.addComment)
				r.With(member).Put("/issues/{issueID}/comments/{commentID}", s.editComment)
				r.With(member).Delete("/issues/{issueID}/comments/{commentID}", s.deleteComment)
				r.Get("/issues/{issueID}/events", s.listIssueEvents)
				r.Get("/issues/{issueID}/events/{eventID}", s.getEvent)

				admin := requireRole("owner", "admin")
				r.Route("/projects/{project}", func(r chi.Router) {
					r.Use(admin)
					r.Get("/", s.getProjectSettings)
					r.Put("/", s.updateProjectSettings)
					r.Delete("/", s.deleteProject)
					r.Post("/keys", s.createKey)
					r.Put("/keys/{keyID}", s.updateKey)
					r.Get("/rules", s.getProjectRules)
					r.Get("/forwarders", s.listForwarders)
					r.Post("/forwarders", s.createForwarder)
					r.Delete("/forwarders/{forwarderID}", s.deleteForwarder)
					r.Post("/forwarders/{forwarderID}/test", s.testForwarder)
					r.Put("/rules", s.updateProjectRules)
				})

				r.With(admin).Get("/alerts/channels", s.listChannels)
				r.With(admin).Post("/alerts/channels", s.createChannel)
				r.With(admin).Put("/alerts/channels/{channelID}", s.updateChannel)
				r.With(admin).Delete("/alerts/channels/{channelID}", s.deleteChannel)
				r.With(admin).Post("/alerts/channels/{channelID}/test", s.testChannel)
				r.With(admin).Get("/alerts/rules", s.listRules)
				r.With(admin).Post("/alerts/rules", s.saveRule)
				r.With(admin).Put("/alerts/rules/{ruleID}", s.saveRule)
				r.With(admin).Delete("/alerts/rules/{ruleID}", s.deleteRule)
				r.With(admin).Get("/alerts/history", s.listAlertHistory)
				r.With(admin).Get("/alerts/metric", s.listMetricAlerts)
				r.With(admin).Post("/alerts/metric", s.saveMetricAlert)
				r.With(admin).Put("/alerts/metric/{alertID}", s.saveMetricAlert)
				r.With(admin).Delete("/alerts/metric/{alertID}", s.deleteMetricAlert)

				r.Get("/logs", s.listLogs)
				r.Get("/performance", s.listPerformance)
				r.Get("/web-vitals", s.webVitals)
				r.Get("/web-vitals/pageloads", s.pageLoads)
				r.Get("/insights/{module}", s.insights)
				r.Get("/metrics", s.listMetrics)
				r.Get("/replays", s.listReplays)
				r.Get("/profiles", s.listProfiles)
				r.Get("/profiles/functions", s.profileFunctions)
				r.Get("/profiles/{profileID}", s.getProfile)
				r.Get("/replays/{replayID}", s.getReplay)
				r.Get("/replays/{replayID}/recording", s.replayRecording)
				r.Get("/replays/{replayID}/errors", s.replayErrors)
				r.Get("/metrics/query", s.queryMetric)
				r.Get("/stats", s.stats)
				r.Get("/notifications", s.getNotificationSettings)
				r.Put("/notifications", s.saveNotificationSettings)
				r.Post("/explore", s.explore)
				r.Get("/dashboards", s.listDashboards)
				r.Get("/dashboards/{dashboardID}", s.getDashboard)
				r.With(member).Post("/dashboards", s.saveDashboard)
				r.With(member).Put("/dashboards/{dashboardID}", s.saveDashboard)
				r.With(member).Delete("/dashboards/{dashboardID}", s.deleteDashboard)
				r.Get("/transactions", s.listTransactions)
				r.Get("/traces/{traceID}", s.getTrace)
				r.Get("/monitors", s.listMonitors)
				r.Get("/slos", s.listSLOs)
				r.With(member).Post("/slos", s.saveSLO)
				r.With(member).Put("/slos/{sloID}", s.saveSLO)
				r.With(member).Delete("/slos/{sloID}", s.deleteSLO)
				r.With(admin).Get("/status-pages", s.listStatusPages)
				r.With(admin).Post("/status-pages", s.saveStatusPage)
				r.With(admin).Put("/status-pages/{pageID}", s.saveStatusPage)
				r.With(admin).Delete("/status-pages/{pageID}", s.deleteStatusPage)
				r.Get("/monitors/{monitorID}", s.getMonitor)
				r.With(admin).Post("/monitors", s.saveMonitor)
				r.With(admin).Put("/monitors/{monitorID}", s.saveMonitor)
				r.With(admin).Delete("/monitors/{monitorID}", s.deleteMonitor)
				r.Get("/releases", s.listReleases)
				r.Get("/release-health", s.releaseHealth)
				r.Get("/projects/{project}/releases/{release}/files", s.listArtifacts)
				r.Get("/projects/{project}/releases/{release}/commits", s.listReleaseCommits)
				r.Get("/projects/{project}/releases/{release}/deploys", s.listDeploys)
				r.With(requireRole("owner", "admin", "member")).Post("/projects/{project}/releases/{release}/commits", s.setReleaseCommits)
				r.With(requireRole("owner", "admin", "member")).Post("/projects/{project}/releases/{release}/deploys", s.createDeploy)
				r.Get("/issues/{issueID}/commits", s.issueCommits)
				r.Get("/issues/{issueID}/links", s.listIssueLinks)
				r.With(member).Post("/issues/{issueID}/links", s.createIssueLink)
				r.With(member).Delete("/issues/{issueID}/links", s.deleteIssueLink)
				r.Get("/integrations", s.listIntegrations)
				r.With(admin).Post("/integrations", s.createIntegration)
				r.With(admin).Get("/ai", s.getAISettings)
				r.With(admin).Put("/ai", s.saveAISettings)
				r.With(member).Post("/issues/{issueID}/suggest-fix", s.suggestFix)
				r.With(admin).Delete("/integrations/{integrationID}", s.deleteIntegration)
				r.Get("/repositories", s.listRepositories)
				r.With(admin).Post("/repositories", s.saveRepository)
				r.With(admin).Put("/repositories/{repoID}", s.saveRepository)
				r.With(admin).Delete("/repositories/{repoID}", s.deleteRepository)
				r.Get("/code-mappings", s.listCodeMappings)
				r.With(admin).Post("/code-mappings", s.saveCodeMapping)
				r.With(admin).Put("/code-mappings/{mappingID}", s.saveCodeMapping)
				r.With(admin).Delete("/code-mappings/{mappingID}", s.deleteCodeMapping)
				r.With(requireRole("owner", "admin", "member")).Post("/projects/{project}/releases/{release}/files", s.uploadArtifact)
				r.Get("/teams", s.listTeams)
				r.With(admin).Post("/teams", s.saveTeam)
				r.With(admin).Put("/teams/{teamID}", s.saveTeam)
				r.With(admin).Delete("/teams/{teamID}", s.deleteTeam)
				r.With(admin).Get("/tokens", s.listTokens)
				r.With(admin).Post("/tokens", s.createToken)
				r.With(admin).Delete("/tokens/{tokenID}", s.deleteToken)

				r.Get("/security", s.orgSecurity)
				r.With(requireRole("owner")).Put("/security", s.updateOrgSecurity)
				r.With(requireRole("owner")).Post("/scim/token", s.rotateSCIMToken)
				r.With(requireRole("owner")).Get("/export", s.exportOrg)
				r.With(requireRole("owner")).Post("/delete", s.deleteOrg)
				r.With(requireRole("owner")).Delete("/scim/token", s.rotateSCIMToken)
				r.With(requireRole("owner")).Get("/billing", s.getBilling)
				r.With(requireRole("owner")).Post("/billing/checkout", s.billingCheckout)
				r.With(requireRole("owner")).Post("/billing/portal", s.billingPortal)

				r.Get("/members", s.listMembers)
				r.With(admin).Post("/members", s.invite)
				r.With(admin).Delete("/invitations/{email}", s.revokeInvite)
				r.With(admin).Put("/members/{userID}", s.updateMember)
				r.With(admin).Delete("/members/{userID}", s.removeMember)
			})
		})
		r.NotFound(func(w http.ResponseWriter, _ *http.Request) {
			writeError(w, http.StatusNotFound, "not found")
		})
	})

	r.NotFound(s.serveUI)
	return r
}

func (s *Server) readyz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.db.Pool.Ping(ctx); err != nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Write([]byte("ok"))
}

// --- middleware -----------------------------------------------------------

// isIngestPath reports SDK and OpenTelemetry ingest routes: /api/{project}/envelope/ and /store/, /v1/logs and
// /v1/traces (the dashboard API lives under /api/0/).
// ingestEndpoint names an ingest path for metrics (a fixed set, so labels stay few).
func ingestEndpoint(p string) string {
	switch {
	case strings.HasSuffix(p, "/envelope/"):
		return "envelope"
	case strings.HasSuffix(p, "/store/"):
		return "store"
	case p == "/v1/logs":
		return "otlp_logs"
	case p == "/v1/traces":
		return "otlp_traces"
	}
	return "other"
}

func isIngestPath(p string) bool {
	return strings.HasPrefix(p, "/v1/") || strings.HasPrefix(p, "/api/") && !strings.HasPrefix(p, "/api/0/")
}

// securityHeaders hardens every response. The dashboard loads nothing from third parties and has no inline
// scripts, so its policy can be strict; SDK ingest stays reachable from other sites' pages.
func (s *Server) securityHeaders(next http.Handler) http.Handler {
	https := s.cfg.PublicURL.Scheme == "https"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; object-src 'none'; img-src 'self' data:; "+
			"style-src 'self' 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=()")
		if https {
			// browsers then refuse plain-HTTP connections to this host for a year
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		if !isIngestPath(r.URL.Path) {
			// keep other sites' windows and pages from reaching into the dashboard or embedding its files
			h.Set("Cross-Origin-Opener-Policy", "same-origin")
			h.Set("Cross-Origin-Resource-Policy", "same-origin")
		}
		next.ServeHTTP(w, r)
	})
}

// limitBody caps request bodies; release file uploads get the larger limit.
func limitBody(n, upload int64) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			limit := n
			if strings.HasSuffix(r.URL.Path, "/files") && r.Method == http.MethodPost {
				limit = upload
			} else if strings.HasSuffix(r.URL.Path, "/commits") && r.Method == http.MethodPost {
				limit = 16 << 20
			}
			r.Body = http.MaxBytesReader(w, r.Body, limit)
			next.ServeHTTP(w, r)
		})
	}
}

// sameOrigin is the CSRF defence for cookie-authenticated API calls:
// state-changing requests must be JSON and, if the browser sends an Origin,
// it must match the configured public URL (or, in tenant mode, an
// organization subdomain of it).
func (s *Server) sameOrigin(next http.Handler) http.Handler {
	want := s.cfg.PublicURL.Scheme + "://" + s.cfg.PublicURL.Host
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.Header.Get("Authorization"), "Bearer "+tokenPrefix) {
			next.ServeHTTP(w, r) // API tokens are not ambient credentials: no CSRF risk
			return
		}
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
		default:
			if origin := r.Header.Get("Origin"); origin != "" && origin != want && !s.cfg.IsTenantOrigin(origin) {
				writeError(w, http.StatusForbidden, "cross-origin request rejected")
				return
			}
			// Bodyless DELETEs are safe: browsers can't send cross-site DELETEs without a CORS preflight.
			bodyless := r.Method == http.MethodDelete && r.ContentLength <= 0
			if !bodyless && !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
				writeError(w, http.StatusUnsupportedMediaType, "content type must be application/json")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// --- helpers ----------------------------------------------------------------

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func (s *Server) internalError(w http.ResponseWriter, r *http.Request, err error) {
	s.log.Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	writeError(w, http.StatusInternalServerError, "internal error")
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
		} else {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
		}
		return false
	}
	return true
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// pageSize is the page length of lists paged with ?before= or ?offset=.
const pageSize = 100

// beforeID reads the ?before= keyset cursor (an id); 0 means the first page.
func beforeID(r *http.Request) int64 {
	n, err := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// maxSearchLen bounds search text so one request can't make the database
// match very long patterns against every row.
const maxSearchLen = 200

// searchText trims a search box value and cuts it to maxSearchLen bytes
// (on a character boundary).
func searchText(s string) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxSearchLen {
		return s
	}
	s = s[:maxSearchLen]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}
