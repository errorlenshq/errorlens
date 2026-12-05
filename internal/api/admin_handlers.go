package api

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/errorlenshq/errorlens/internal/audit"
	"github.com/errorlenshq/errorlens/internal/version"
)

// The instance admin panel: everything an operator needs across organizations and accounts. Every handler
// here sits behind requireSuperuser (signed-in instance administrators, never API tokens), runs as the
// system role on purpose, and records what it changed in the audit log.

// --- overview ---------------------------------------------------------------------------

type adminDay struct {
	Day      string `json:"day"`
	Accepted int64  `json:"accepted"`
	Dropped  int64  `json:"dropped"`
}

type adminTable struct {
	Name  string `json:"name"`
	Bytes int64  `json:"bytes"`
}

func (s *Server) adminOverview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	out := map[string]any{}
	var users, disabled, superusers, newUsers, orgs, suspended, deleting, projects, sessions int64
	var today, month, droppedMonth, pending, running, failed, dbBytes int64
	days := []adminDay{}
	tables := []adminTable{}
	err := s.db.System(ctx, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `
			SELECT (SELECT count(*) FROM users),
			       (SELECT count(*) FROM users WHERE disabled_at IS NOT NULL),
			       (SELECT count(*) FROM users WHERE is_superuser),
			       (SELECT count(*) FROM users WHERE created_at > now() - interval '7 days'),
			       (SELECT count(*) FROM organizations WHERE deleted_at IS NULL),
			       (SELECT count(*) FROM organizations WHERE deleted_at IS NULL AND suspended_at IS NOT NULL),
			       (SELECT count(*) FROM organizations WHERE deleted_at IS NOT NULL),
			       (SELECT count(*) FROM projects p JOIN organizations o ON o.id = p.org_id WHERE o.deleted_at IS NULL),
			       (SELECT count(*) FROM sessions WHERE expires_at > now() AND last_seen_at > now() - interval '1 day'),
			       COALESCE((SELECT sum(events_accepted) FROM usage_daily WHERE day = (now() AT TIME ZONE 'UTC')::date), 0)::bigint,
			       COALESCE((SELECT sum(events_accepted) FROM usage_daily WHERE day >= date_trunc('month', now() AT TIME ZONE 'UTC')::date), 0)::bigint,
			       COALESCE((SELECT sum(events_dropped) FROM usage_daily WHERE day >= date_trunc('month', now() AT TIME ZONE 'UTC')::date), 0)::bigint,
			       (SELECT count(*) FROM jobs WHERE attempts < max_attempts AND (locked_until IS NULL OR locked_until < now())),
			       (SELECT count(*) FROM jobs WHERE attempts < max_attempts AND locked_until > now()),
			       (SELECT count(*) FROM jobs WHERE attempts >= max_attempts),
			       pg_database_size(current_database())`,
		).Scan(&users, &disabled, &superusers, &newUsers, &orgs, &suspended, &deleting, &projects, &sessions,
			&today, &month, &droppedMonth, &pending, &running, &failed, &dbBytes); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `
			SELECT d::date::text, COALESCE(sum(u.events_accepted), 0)::bigint, COALESCE(sum(u.events_dropped), 0)::bigint
			FROM generate_series((now() AT TIME ZONE 'UTC')::date - 29, (now() AT TIME ZONE 'UTC')::date, interval '1 day') d
			LEFT JOIN usage_daily u ON u.day = d::date
			GROUP BY 1 ORDER BY 1`)
		if err != nil {
			return err
		}
		if days, err = pgx.CollectRows(rows, pgx.RowToStructByPos[adminDay]); err != nil {
			return err
		}
		// Partitions add up to their parent table.
		rows, err = tx.Query(ctx, `
			SELECT COALESCE(parent.relname, c.relname) AS name, sum(pg_total_relation_size(c.oid))::bigint
			FROM pg_class c
			JOIN pg_namespace n ON n.oid = c.relnamespace AND n.nspname = current_schema()
			LEFT JOIN pg_inherits i ON i.inhrelid = c.oid
			LEFT JOIN pg_class parent ON parent.oid = i.inhparent
			WHERE c.relkind = 'r'
			GROUP BY 1 ORDER BY 2 DESC LIMIT 10`)
		if err != nil {
			return err
		}
		tables, err = pgx.CollectRows(rows, pgx.RowToStructByPos[adminTable])
		return err
	})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	sso := ""
	if s.oidc != nil {
		sso = "OpenID Connect (" + s.oidc.cfg.Name + ")"
	} else if s.saml != nil {
		sso = "SAML (" + s.saml.cfg.Name + ")"
	}
	out["counts"] = map[string]int64{
		"users": users, "disabledUsers": disabled, "superusers": superusers, "newUsers7d": newUsers,
		"organizations": orgs, "suspendedOrganizations": suspended, "deletingOrganizations": deleting,
		"projects": projects, "activeSessions": sessions,
		"eventsToday": today, "eventsThisMonth": month, "droppedThisMonth": droppedMonth,
		"jobsPending": pending, "jobsRunning": running, "jobsFailed": failed,
	}
	out["days"] = days
	out["database"] = map[string]any{"bytes": dbBytes, "tables": tables}
	out["server"] = map[string]any{
		"version": version.Version, "commit": version.Commit, "publicUrl": s.cfg.PublicURL.String(),
		"hosted": s.hosted(), "signupEnabled": s.cfg.SignupEnabled, "tenantDomain": s.cfg.TenantDomain,
		"email": s.mailer != nil, "emailProvider": s.cfg.Email.Provider, "billing": s.billing != nil, "sso": sso,
	}
	writeJSON(w, http.StatusOK, out)
}

// --- users ------------------------------------------------------------------------------

type adminUser struct {
	ID            uuid.UUID  `json:"id"`
	Email         string     `json:"email"`
	Name          string     `json:"name"`
	Superuser     bool       `json:"isSuperuser"`
	EmailVerified bool       `json:"emailVerified"`
	MFA           bool       `json:"mfaEnabled"`
	SSO           bool       `json:"sso"`
	DisabledAt    *time.Time `json:"disabledAt"`
	Orgs          int64      `json:"organizations"`
	LastSeen      *time.Time `json:"lastSeen"`
	CreatedAt     time.Time  `json:"createdAt"`
}

const adminUserCols = `u.id, u.email, u.name, u.is_superuser, u.email_verified_at IS NOT NULL, u.totp_secret IS NOT NULL,
	u.oidc_subject IS NOT NULL, u.disabled_at,
	(SELECT count(*) FROM memberships m WHERE m.user_id = u.id),
	(SELECT max(s.last_seen_at) FROM sessions s WHERE s.user_id = u.id),
	u.created_at`

func (s *Server) adminListUsers(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(q) > 200 {
		q = q[:200]
	}
	filter := r.URL.Query().Get("filter") // "", disabled, superusers, unverified
	var out []adminUser
	err := s.db.System(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+adminUserCols+` FROM users u
			WHERE ($1 = '' OR u.email ILIKE '%' || $1 || '%' OR u.name ILIKE '%' || $1 || '%')
			  AND ($2 = '' OR ($2 = 'disabled' AND u.disabled_at IS NOT NULL) OR ($2 = 'superusers' AND u.is_superuser)
			       OR ($2 = 'unverified' AND u.email_verified_at IS NULL))
			ORDER BY u.created_at DESC LIMIT 500`, escapeLike(q), filter)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, pgx.RowToStructByPos[adminUser])
		return err
	})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if out == nil {
		out = []adminUser{}
	}
	writeJSON(w, http.StatusOK, out)
}

func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

type adminMembership struct {
	OrgID   uuid.UUID `json:"orgId"`
	Name    string    `json:"name"`
	Slug    string    `json:"slug"`
	Role    string    `json:"role"`
	Created time.Time `json:"joinedAt"`
}

type adminSession struct {
	Created  time.Time `json:"createdAt"`
	LastSeen time.Time `json:"lastSeen"`
	IP       string    `json:"ip"`
	Agent    string    `json:"userAgent"`
}

func (s *Server) adminGetUser(w http.ResponseWriter, r *http.Request) {
	id, ok := urlUUID(w, r, "userID")
	if !ok {
		return
	}
	ctx := r.Context()
	var u adminUser
	var orgs []adminMembership
	var sessions []adminSession
	err := s.db.System(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+adminUserCols+` FROM users u WHERE u.id = $1`, id)
		if err != nil {
			return err
		}
		if u, err = pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[adminUser]); err != nil {
			return err
		}
		rows, err = tx.Query(ctx, `SELECT o.id, o.name, o.slug, m.role, m.created_at FROM memberships m
			JOIN organizations o ON o.id = m.org_id WHERE m.user_id = $1 ORDER BY o.name`, id)
		if err != nil {
			return err
		}
		if orgs, err = pgx.CollectRows(rows, pgx.RowToStructByPos[adminMembership]); err != nil {
			return err
		}
		rows, err = tx.Query(ctx, `SELECT created_at, last_seen_at, ip, user_agent FROM sessions
			WHERE user_id = $1 AND expires_at > now() ORDER BY last_seen_at DESC LIMIT 50`, id)
		if err != nil {
			return err
		}
		sessions, err = pgx.CollectRows(rows, pgx.RowToStructByPos[adminSession])
		return err
	})
	if err != nil {
		s.finish(w, r, err, nil)
		return
	}
	if orgs == nil {
		orgs = []adminMembership{}
	}
	if sessions == nil {
		sessions = []adminSession{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": u, "organizations": orgs, "sessions": sessions})
}

// adminUpdateUser disables or enables an account, grants or removes instance administration, or marks the
// email verified. An administrator can't disable, demote or delete themself, so the server always keeps one.
func (s *Server) adminUpdateUser(w http.ResponseWriter, r *http.Request) {
	id, ok := urlUUID(w, r, "userID")
	if !ok {
		return
	}
	var req struct {
		Disabled      *bool  `json:"disabled"`
		Superuser     *bool  `json:"isSuperuser"`
		EmailVerified *bool  `json:"emailVerified"`
		Password      string `json:"password"` // granting instance administration needs the caller's identity
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	ctx := r.Context()
	me := userFrom(ctx)
	if id == me.ID && (req.Disabled != nil || req.Superuser != nil) {
		writeError(w, http.StatusBadRequest, "you can't disable yourself or remove your own administrator access")
		return
	}
	if req.Superuser != nil && *req.Superuser {
		if err := s.confirmIdentity(r, req.Password); err != nil {
			s.finish(w, r, err, nil)
			return
		}
	}
	err := s.db.System(ctx, func(tx pgx.Tx) error {
		var email string
		if err := tx.QueryRow(ctx, `SELECT email FROM users WHERE id = $1 FOR UPDATE`, id).Scan(&email); err != nil {
			return err
		}
		rec := func(action string) error {
			return audit.Record(ctx, tx, audit.Entry{ActorID: me.ID, Action: action, Target: email, IP: clientIP(r)})
		}
		if req.Disabled != nil {
			if *req.Disabled {
				if _, err := tx.Exec(ctx, `UPDATE users SET disabled_at = COALESCE(disabled_at, now()) WHERE id = $1`, id); err != nil {
					return err
				}
				// Signed out everywhere; API tokens stop working because their creator is disabled.
				if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1`, id); err != nil {
					return err
				}
				if err := rec("admin.user_disable"); err != nil {
					return err
				}
			} else {
				if _, err := tx.Exec(ctx, `UPDATE users SET disabled_at = NULL WHERE id = $1`, id); err != nil {
					return err
				}
				if err := rec("admin.user_enable"); err != nil {
					return err
				}
			}
		}
		if req.Superuser != nil {
			if _, err := tx.Exec(ctx, `UPDATE users SET is_superuser = $2 WHERE id = $1`, id, *req.Superuser); err != nil {
				return err
			}
			action := "admin.superuser_revoke"
			if *req.Superuser {
				action = "admin.superuser_grant"
			} else if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1`, id); err != nil {
				return err
			}
			if err := rec(action); err != nil {
				return err
			}
		}
		if req.EmailVerified != nil && *req.EmailVerified {
			if _, err := tx.Exec(ctx, `UPDATE users SET email_verified_at = COALESCE(email_verified_at, now()) WHERE id = $1`, id); err != nil {
				return err
			}
			if err := rec("admin.user_verify_email"); err != nil {
				return err
			}
		}
		return nil
	})
	s.finish(w, r, err, nil)
}

// adminLogoutUser ends every session of an account.
func (s *Server) adminLogoutUser(w http.ResponseWriter, r *http.Request) {
	s.adminUserAction(w, r, "admin.user_logout", `DELETE FROM sessions WHERE user_id = $1`)
}

// adminResetMFA turns two-factor authentication off for someone who lost their device.
func (s *Server) adminResetMFA(w http.ResponseWriter, r *http.Request) {
	s.adminUserAction(w, r, "admin.user_reset_2fa",
		`UPDATE users SET totp_secret = NULL, totp_pending = NULL, recovery_codes = '{}' WHERE id = $1`,
		`DELETE FROM sessions WHERE user_id = $1`)
}

func (s *Server) adminUserAction(w http.ResponseWriter, r *http.Request, action string, stmts ...string) {
	id, ok := urlUUID(w, r, "userID")
	if !ok {
		return
	}
	ctx := r.Context()
	err := s.db.System(ctx, func(tx pgx.Tx) error {
		var email string
		if err := tx.QueryRow(ctx, `SELECT email FROM users WHERE id = $1`, id).Scan(&email); err != nil {
			return err
		}
		for _, q := range stmts {
			if _, err := tx.Exec(ctx, q, id); err != nil {
				return err
			}
		}
		return audit.Record(ctx, tx, audit.Entry{ActorID: userFrom(ctx).ID, Action: action, Target: email, IP: clientIP(r)})
	})
	s.finish(w, r, err, nil)
}

func (s *Server) adminDeleteUser(w http.ResponseWriter, r *http.Request) {
	id, ok := urlUUID(w, r, "userID")
	if !ok {
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	ctx := r.Context()
	if id == userFrom(ctx).ID {
		writeError(w, http.StatusBadRequest, "close your own account from Your account instead")
		return
	}
	if err := s.confirmIdentity(r, req.Password); err != nil {
		s.finish(w, r, err, nil)
		return
	}
	err := s.db.System(ctx, func(tx pgx.Tx) error {
		var email string
		if err := tx.QueryRow(ctx, `SELECT email FROM users WHERE id = $1`, id).Scan(&email); err != nil {
			return err
		}
		if err := audit.Record(ctx, tx, audit.Entry{ActorID: userFrom(ctx).ID, Action: "admin.user_delete", Target: email, IP: clientIP(r)}); err != nil {
			return err
		}
		return removeUser(ctx, tx, id, clientIP(r))
	})
	s.finish(w, r, err, nil)
}

// --- organizations ----------------------------------------------------------------------

type adminProject struct {
	ID       uuid.UUID `json:"id"`
	Name     string    `json:"name"`
	Slug     string    `json:"slug"`
	Platform string    `json:"platform"`
	Created  time.Time `json:"createdAt"`
}

type adminMember struct {
	UserID   uuid.UUID `json:"userId"`
	Email    string    `json:"email"`
	Name     string    `json:"name"`
	Role     string    `json:"role"`
	Disabled bool      `json:"disabled"`
}

func (s *Server) adminGetOrg(w http.ResponseWriter, r *http.Request) {
	id, ok := urlUUID(w, r, "orgID")
	if !ok {
		return
	}
	ctx := r.Context()
	var o adminOrg
	var members []adminMember
	var projects []adminProject
	var days []adminDay
	err := s.db.System(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, adminOrgQuery+` WHERE o.id = $1`, id)
		if err != nil {
			return err
		}
		if o, err = pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[adminOrg]); err != nil {
			return err
		}
		rows, err = tx.Query(ctx, `SELECT u.id, u.email, u.name, m.role, u.disabled_at IS NOT NULL FROM memberships m
			JOIN users u ON u.id = m.user_id WHERE m.org_id = $1
			ORDER BY array_position(ARRAY['owner','admin','member','viewer'], m.role), u.email`, id)
		if err != nil {
			return err
		}
		if members, err = pgx.CollectRows(rows, pgx.RowToStructByPos[adminMember]); err != nil {
			return err
		}
		rows, err = tx.Query(ctx, `SELECT id, name, slug, platform, created_at FROM projects WHERE org_id = $1 ORDER BY name`, id)
		if err != nil {
			return err
		}
		if projects, err = pgx.CollectRows(rows, pgx.RowToStructByPos[adminProject]); err != nil {
			return err
		}
		rows, err = tx.Query(ctx, `
			SELECT d::date::text, COALESCE(u.events_accepted, 0), COALESCE(u.events_dropped, 0)
			FROM generate_series((now() AT TIME ZONE 'UTC')::date - 29, (now() AT TIME ZONE 'UTC')::date, interval '1 day') d
			LEFT JOIN usage_daily u ON u.day = d::date AND u.org_id = $1 ORDER BY 1`, id)
		if err != nil {
			return err
		}
		days, err = pgx.CollectRows(rows, pgx.RowToStructByPos[adminDay])
		return err
	})
	if err != nil {
		s.finish(w, r, err, nil)
		return
	}
	if members == nil {
		members = []adminMember{}
	}
	if projects == nil {
		projects = []adminProject{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"organization": o, "members": members, "projects": projects, "days": days})
}

// adminSuspendOrg suspends an organization (nobody can open it and its SDK keys are refused) or lifts that.
func (s *Server) adminSuspendOrg(w http.ResponseWriter, r *http.Request) {
	id, ok := urlUUID(w, r, "orgID")
	if !ok {
		return
	}
	var req struct {
		Suspended bool   `json:"suspended"`
		Reason    string `json:"reason"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if len(req.Reason) > 500 {
		writeError(w, http.StatusBadRequest, "reason is too long")
		return
	}
	ctx := r.Context()
	err := s.db.System(ctx, func(tx pgx.Tx) error {
		var slug string
		q := `UPDATE organizations SET suspended_at = COALESCE(suspended_at, now()), suspended_reason = $2
			WHERE id = $1 AND deleted_at IS NULL RETURNING slug`
		action := "admin.org_suspend"
		if !req.Suspended {
			q = `UPDATE organizations SET suspended_at = NULL, suspended_reason = $2 WHERE id = $1 AND deleted_at IS NULL RETURNING slug`
			action, req.Reason = "admin.org_unsuspend", ""
		}
		if err := tx.QueryRow(ctx, q, id, strings.TrimSpace(req.Reason)).Scan(&slug); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{OrgID: id, ActorID: userFrom(ctx).ID, Action: action, Target: slug, IP: clientIP(r),
			Data: map[string]any{"reason": req.Reason}})
	})
	s.finish(w, r, err, nil)
}

// adminDeleteOrg deletes an organization the same way its owner would, after the administrator types its slug.
func (s *Server) adminDeleteOrg(w http.ResponseWriter, r *http.Request) {
	id, ok := urlUUID(w, r, "orgID")
	if !ok {
		return
	}
	var req struct {
		Confirm  string `json:"confirm"`
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := s.confirmIdentity(r, req.Password); err != nil {
		s.finish(w, r, err, nil)
		return
	}
	ctx := r.Context()
	err := s.db.System(ctx, func(tx pgx.Tx) error {
		var slug string
		if err := tx.QueryRow(ctx, `SELECT slug FROM organizations WHERE id = $1`, id).Scan(&slug); err != nil {
			return err
		}
		if req.Confirm != slug {
			return &httpError{http.StatusBadRequest, "type the organization's slug to confirm"}
		}
		return closeOrg(ctx, tx, id, userFrom(ctx).ID, clientIP(r))
	})
	s.finish(w, r, err, nil)
}

// --- plans ------------------------------------------------------------------------------

var planIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

type planInput struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Quota *int64 `json:"quota"` // null = no limit
	Note  string `json:"note"`
}

func (p *planInput) validate() error {
	p.Label, p.Note = strings.TrimSpace(p.Label), strings.TrimSpace(p.Note)
	switch {
	case p.Label == "" || len(p.Label) > 60:
		return &httpError{http.StatusBadRequest, "name the plan (at most 60 characters)"}
	case len(p.Note) > 200:
		return &httpError{http.StatusBadRequest, "description is too long (at most 200 characters)"}
	case p.Quota != nil && *p.Quota < 0:
		return &httpError{http.StatusBadRequest, "the monthly limit can't be negative"}
	}
	return nil
}

func (s *Server) adminCreatePlan(w http.ResponseWriter, r *http.Request) {
	var p planInput
	if !decodeJSON(w, r, &p) {
		return
	}
	if err := p.validate(); err != nil {
		s.finish(w, r, err, nil)
		return
	}
	if p.ID == "" {
		p.ID = slugify(p.Label)
		if len(p.ID) > 40 {
			p.ID = strings.TrimRight(p.ID[:40], "-")
		}
	}
	if !planIDPattern.MatchString(p.ID) {
		writeError(w, http.StatusBadRequest, "plan id: lowercase letters, digits and dashes")
		return
	}
	for _, b := range s.builtinPlans() {
		if b.ID == p.ID {
			writeError(w, http.StatusConflict, "a built-in plan already uses that id")
			return
		}
	}
	if p.ID == "free" || p.ID == "self-hosted" {
		writeError(w, http.StatusConflict, "that id is reserved")
		return
	}
	ctx := r.Context()
	err := s.db.System(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO plans (id, label, monthly_event_quota, note) VALUES ($1, $2, $3, $4)`,
			p.ID, p.Label, p.Quota, p.Note); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{ActorID: userFrom(ctx).ID, Action: "admin.plan_create", Target: p.ID, IP: clientIP(r),
			Data: map[string]any{"label": p.Label, "quota": p.Quota}})
	})
	s.finish(w, r, err, map[string]string{"id": p.ID})
}

// adminUpdatePlan edits a plan created here; organizations on it get its new limit at once.
func (s *Server) adminUpdatePlan(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "planID")
	var p planInput
	if !decodeJSON(w, r, &p) {
		return
	}
	if err := p.validate(); err != nil {
		s.finish(w, r, err, nil)
		return
	}
	ctx := r.Context()
	err := s.db.System(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE plans SET label = $2, monthly_event_quota = $3, note = $4 WHERE id = $1`, id, p.Label, p.Quota, p.Note)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return &httpError{http.StatusNotFound, "only plans created here can be edited"}
		}
		if _, err := tx.Exec(ctx, `UPDATE organizations SET monthly_event_quota = $2 WHERE plan = $1`, id, p.Quota); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{ActorID: userFrom(ctx).ID, Action: "admin.plan_update", Target: id, IP: clientIP(r),
			Data: map[string]any{"label": p.Label, "quota": p.Quota}})
	})
	s.finish(w, r, err, nil)
}

func (s *Server) adminDeletePlan(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "planID")
	ctx := r.Context()
	err := s.db.System(ctx, func(tx pgx.Tx) error {
		var n int64
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM organizations WHERE plan = $1 AND deleted_at IS NULL`, id).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return &httpError{http.StatusConflict, strconv.FormatInt(n, 10) + " organization(s) are on this plan: move them to another plan first"}
		}
		tag, err := tx.Exec(ctx, `DELETE FROM plans WHERE id = $1`, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return &httpError{http.StatusNotFound, "only plans created here can be deleted"}
		}
		return audit.Record(ctx, tx, audit.Entry{ActorID: userFrom(ctx).ID, Action: "admin.plan_delete", Target: id, IP: clientIP(r)})
	})
	s.finish(w, r, err, nil)
}

// --- background jobs --------------------------------------------------------------------

type adminJobKind struct {
	Kind    string     `json:"kind"`
	Pending int64      `json:"pending"`
	Running int64      `json:"running"`
	Failed  int64      `json:"failed"`
	Oldest  *time.Time `json:"oldestPending"`
}

type adminJob struct {
	ID        int64     `json:"id"`
	Kind      string    `json:"kind"`
	Attempts  int       `json:"attempts"`
	Error     string    `json:"lastError"`
	RunAt     time.Time `json:"runAt"`
	CreatedAt time.Time `json:"createdAt"`
}

func (s *Server) adminJobs(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var kinds []adminJobKind
	var failed []adminJob
	err := s.db.System(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT kind,
			       count(*) FILTER (WHERE attempts < max_attempts AND (locked_until IS NULL OR locked_until < now())),
			       count(*) FILTER (WHERE attempts < max_attempts AND locked_until > now()),
			       count(*) FILTER (WHERE attempts >= max_attempts),
			       min(run_at) FILTER (WHERE attempts < max_attempts AND (locked_until IS NULL OR locked_until < now()))
			FROM jobs GROUP BY kind ORDER BY kind`)
		if err != nil {
			return err
		}
		if kinds, err = pgx.CollectRows(rows, pgx.RowToStructByPos[adminJobKind]); err != nil {
			return err
		}
		rows, err = tx.Query(ctx, `SELECT id, kind, attempts, left(COALESCE(last_error, ''), 500), run_at, created_at
			FROM jobs WHERE attempts >= max_attempts ORDER BY id DESC LIMIT 100`)
		if err != nil {
			return err
		}
		failed, err = pgx.CollectRows(rows, pgx.RowToStructByPos[adminJob])
		return err
	})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if kinds == nil {
		kinds = []adminJobKind{}
	}
	if failed == nil {
		failed = []adminJob{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"kinds": kinds, "failed": failed})
}

// adminRetryJobs runs failed jobs again: one ({"id": n}) or all of them ({}).
func (s *Server) adminRetryJobs(w http.ResponseWriter, r *http.Request) {
	s.adminFailedJobs(w, r, "admin.jobs_retry",
		`UPDATE jobs SET attempts = 0, run_at = now(), locked_until = NULL WHERE attempts >= max_attempts AND ($1 = 0 OR id = $1)`)
}

// adminDiscardJobs deletes failed jobs: one or all of them.
func (s *Server) adminDiscardJobs(w http.ResponseWriter, r *http.Request) {
	s.adminFailedJobs(w, r, "admin.jobs_discard", `DELETE FROM jobs WHERE attempts >= max_attempts AND ($1 = 0 OR id = $1)`)
}

func (s *Server) adminFailedJobs(w http.ResponseWriter, r *http.Request, action, q string) {
	var req struct {
		ID int64 `json:"id"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	ctx := r.Context()
	var n int64
	err := s.db.System(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, q, req.ID)
		if err != nil {
			return err
		}
		n = tag.RowsAffected()
		return audit.Record(ctx, tx, audit.Entry{ActorID: userFrom(ctx).ID, Action: action, IP: clientIP(r),
			Data: map[string]any{"id": req.ID, "count": n}})
	})
	s.finish(w, r, err, map[string]int64{"count": n})
}

// --- audit log --------------------------------------------------------------------------

type adminAuditEntry struct {
	ID      int64           `json:"id"`
	Action  string          `json:"action"`
	Target  string          `json:"target"`
	IP      string          `json:"ip"`
	Actor   *string         `json:"actor"`
	OrgSlug *string         `json:"organization"`
	Data    json.RawMessage `json:"data"`
	At      time.Time       `json:"createdAt"`
	OrgID   *uuid.UUID      `json:"orgId"`
}

// adminAudit lists the whole server's audit log, newest first, optionally filtered by action prefix or text.
func (s *Server) adminAudit(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(q) > 200 {
		q = q[:200]
	}
	action := r.URL.Query().Get("action") // a prefix such as "admin." or "login"
	if len(action) > 60 {
		action = action[:60]
	}
	before, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
	var out []adminAuditEntry
	err := s.db.System(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT a.id, a.action, a.target, a.ip, u.email, o.slug, a.data, a.created_at, a.org_id
			FROM audit_log a LEFT JOIN users u ON u.id = a.actor_id LEFT JOIN organizations o ON o.id = a.org_id
			WHERE ($1 = '' OR a.action LIKE $1 || '%')
			  AND ($2 = '' OR a.target ILIKE '%' || $2 || '%' OR u.email ILIKE '%' || $2 || '%' OR o.slug ILIKE '%' || $2 || '%' OR a.ip = $3)
			  AND ($4 = 0 OR a.id < $4)
			ORDER BY a.id DESC LIMIT 200`, escapeLike(action), escapeLike(q), q, before)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, pgx.RowToStructByPos[adminAuditEntry])
		return err
	})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if out == nil {
		out = []adminAuditEntry{}
	}
	writeJSON(w, http.StatusOK, out)
}

// --- helpers ----------------------------------------------------------------------------

func urlUUID(w http.ResponseWriter, r *http.Request, name string) (uuid.UUID, bool) {
	id, err := uuid.Parse(chi.URLParam(r, name))
	if err != nil {
		writeError(w, http.StatusNotFound, "not found")
		return uuid.Nil, false
	}
	return id, true
}
