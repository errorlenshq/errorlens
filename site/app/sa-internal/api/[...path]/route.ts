import { cookies, headers } from "next/headers";
import { NextResponse } from "next/server";
import type { PoolClient } from "pg";
import { hashPassword, hashToken, newToken, open, passwordProblem, verifyDummy, verifyPassword, verifyTotp } from "@/lib/admin/core";
import {
  type Admin, IDLE_MINUTES, SESSION_HOURS, adminConfig, allow, audit, clientIP, cookieName, currentAdmin, pool, tx,
} from "@/lib/admin/server";

// The operator panel's API. Reached only through the secret path (see proxy.ts). Every change needs a signed-in
// operator, a same-origin JSON request, and is written to the audit log; deleting and password changes also need
// a fresh authenticator code.

export const dynamic = "force-dynamic";

class HttpError extends Error {
  constructor(public status: number, message: string) { super(message); }
}
const bad = (msg: string) => new HttpError(400, msg);
const notFound = () => new HttpError(404, "Not found.");
const conflict = (msg: string) => new HttpError(409, msg);

type Ctx = { admin: Admin; ip: string; body: Record<string, unknown>; query: URLSearchParams; params: string[] };
type Handler = (c: Ctx) => Promise<unknown>;

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
const str = (v: unknown, max = 500) => (typeof v === "string" ? v.trim().slice(0, max) : "");
const id = (s: string) => { if (!UUID.test(s)) throw notFound(); return s; };
const like = (s: string) => s.replace(/[\\%_]/g, (m) => "\\" + m);

// --- auth -----------------------------------------------------------------------------------

async function login(body: Record<string, unknown>, ip: string) {
  const email = str(body.email, 200).toLowerCase();
  const password = typeof body.password === "string" ? body.password.slice(0, 256) : "";
  const code = str(body.code, 10);
  if (!allow("ip:" + ip, 10, 15 * 60_000) || !allow("email:" + email, 5, 15 * 60_000)) {
    throw new HttpError(429, "Too many attempts. Try again in 15 minutes.");
  }
  const { rows } = await pool().query(
    `SELECT id::text, email, password_hash, totp_secret, totp_last_step FROM superadmins WHERE lower(email) = $1 AND disabled_at IS NULL`,
    [email]);
  const a = rows[0];
  const fail = new HttpError(401, "Wrong email, password or code.");
  if (!a) { verifyDummy(password); throw fail; }
  if (!verifyPassword(a.password_hash, password)) throw fail;
  const step = verifyTotp(open(adminConfig().secret, a.totp_secret), code);
  if (!step || step <= Number(a.totp_last_step)) throw fail; // each code works once
  const { token, hash } = newToken();
  const ua = ((await headers()).get("user-agent") ?? "").slice(0, 300);
  await tx(async (c) => {
    const upd = await c.query(`UPDATE superadmins SET totp_last_step = $2, last_login_at = now() WHERE id = $1 AND totp_last_step < $2`,
      [a.id, step]);
    if (upd.rowCount === 0) throw fail;
    await c.query(`DELETE FROM superadmin_sessions WHERE admin_id = $1 AND expires_at < now()`, [a.id]);
    await c.query(`INSERT INTO superadmin_sessions (token_hash, admin_id, expires_at, ip, user_agent)
      VALUES ($1, $2, now() + make_interval(hours => $3), $4, $5)`, [hash, a.id, SESSION_HOURS, ip, ua]);
    await audit(c, { id: a.id, email: a.email }, "login", a.email, ip);
  });
  (await cookies()).set(cookieName(), token, {
    httpOnly: true, secure: process.env.NODE_ENV === "production", sameSite: "strict", path: "/", maxAge: SESSION_HOURS * 3600,
  });
  return { email: a.email };
}

async function logout() {
  const jar = await cookies();
  const token = jar.get(cookieName())?.value;
  if (token) {
    await pool().query(`DELETE FROM superadmin_sessions WHERE token_hash = $1`, [hashToken(token)]);
  }
  jar.delete(cookieName());
  return { ok: true };
}

/** A fresh authenticator code from the signed-in operator, for the actions that can't be undone. */
async function confirmCode(admin: Admin, body: Record<string, unknown>) {
  const { rows } = await pool().query(`SELECT totp_secret FROM superadmins WHERE id = $1`, [admin.id]);
  if (!rows[0] || !verifyTotp(open(adminConfig().secret, rows[0].totp_secret), str(body.code, 10))) {
    throw bad("Enter a current code from your authenticator app.");
  }
}

// --- overview -------------------------------------------------------------------------------

const MONTH = `date_trunc('month', now() AT TIME ZONE 'UTC')::date`;

async function overview() {
  const p = pool();
  const [counts, days, db] = await Promise.all([
    p.query(`SELECT
      (SELECT count(*) FROM users)::int AS users,
      (SELECT count(*) FROM users WHERE disabled_at IS NOT NULL)::int AS "disabledUsers",
      (SELECT count(*) FROM users WHERE created_at > now() - interval '7 days')::int AS "newUsers7d",
      (SELECT count(*) FROM organizations WHERE deleted_at IS NULL)::int AS organizations,
      (SELECT count(*) FROM organizations WHERE deleted_at IS NULL AND suspended_at IS NOT NULL)::int AS "suspendedOrganizations",
      (SELECT count(*) FROM organizations WHERE deleted_at IS NOT NULL)::int AS "deletingOrganizations",
      (SELECT count(*) FROM projects p JOIN organizations o ON o.id = p.org_id WHERE o.deleted_at IS NULL)::int AS projects,
      (SELECT count(*) FROM sessions WHERE expires_at > now() AND last_seen_at > now() - interval '1 day')::int AS "activeSessions",
      COALESCE((SELECT sum(events_accepted) FROM usage_daily WHERE day = (now() AT TIME ZONE 'UTC')::date), 0)::float8 AS "eventsToday",
      COALESCE((SELECT sum(events_accepted) FROM usage_daily WHERE day >= ${MONTH}), 0)::float8 AS "eventsThisMonth",
      COALESCE((SELECT sum(events_dropped) FROM usage_daily WHERE day >= ${MONTH}), 0)::float8 AS "droppedThisMonth",
      (SELECT count(*) FROM jobs WHERE attempts < max_attempts AND (locked_until IS NULL OR locked_until < now()))::int AS "jobsPending",
      (SELECT count(*) FROM jobs WHERE attempts < max_attempts AND locked_until > now())::int AS "jobsRunning",
      (SELECT count(*) FROM jobs WHERE attempts >= max_attempts)::int AS "jobsFailed"`),
    usageDays(null),
    p.query(`SELECT pg_database_size(current_database())::float8 AS bytes`),
  ]);
  const tables = await p.query(`
    SELECT COALESCE(parent.relname, c.relname) AS name, sum(pg_total_relation_size(c.oid))::float8 AS bytes
    FROM pg_class c
    JOIN pg_namespace n ON n.oid = c.relnamespace AND n.nspname = current_schema()
    LEFT JOIN pg_inherits i ON i.inhrelid = c.oid
    LEFT JOIN pg_class parent ON parent.oid = i.inhparent
    WHERE c.relkind = 'r' GROUP BY 1 ORDER BY 2 DESC LIMIT 10`);
  return { counts: counts.rows[0], days, database: { bytes: db.rows[0].bytes, tables: tables.rows } };
}

async function usageDays(orgId: string | null) {
  const { rows } = await pool().query(`
    SELECT d::date::text AS day, COALESCE(sum(u.events_accepted), 0)::float8 AS accepted, COALESCE(sum(u.events_dropped), 0)::float8 AS dropped
    FROM generate_series((now() AT TIME ZONE 'UTC')::date - 29, (now() AT TIME ZONE 'UTC')::date, interval '1 day') d
    LEFT JOIN usage_daily u ON u.day = d::date AND ($1::uuid IS NULL OR u.org_id = $1)
    GROUP BY 1 ORDER BY 1`, [orgId]);
  return rows;
}

// --- organizations --------------------------------------------------------------------------

const ORG = `
  SELECT o.id::text, o.name, o.slug, o.plan, o.monthly_event_quota::float8 AS quota, o.billing_status AS "billingStatus",
         (SELECT count(*) FROM memberships m WHERE m.org_id = o.id)::int AS members,
         (SELECT count(*) FROM projects p WHERE p.org_id = o.id)::int AS projects,
         COALESCE((SELECT sum(events_accepted) FROM usage_daily u WHERE u.org_id = o.id AND u.day >= ${MONTH}), 0)::float8 AS "usedThisMonth",
         o.created_at AS "createdAt", o.suspended_at AS "suspendedAt", o.suspended_reason AS "suspendedReason", o.deleted_at AS "deletedAt"
  FROM organizations o`;

async function listOrgs(c: Ctx) {
  const q = str(c.query.get("q"), 200);
  const { rows } = await pool().query(`${ORG}
    WHERE ($1 = '' OR o.name ILIKE '%' || $1 || '%' OR o.slug ILIKE '%' || $1 || '%')
    ORDER BY o.deleted_at IS NOT NULL, o.created_at DESC LIMIT 500`, [like(q)]);
  return rows;
}

async function getOrg(c: Ctx) {
  const orgId = id(c.params[1]);
  const p = pool();
  const org = await p.query(`${ORG} WHERE o.id = $1`, [orgId]);
  if (!org.rows[0]) throw notFound();
  const [members, projects, days] = await Promise.all([
    p.query(`SELECT u.id::text AS "userId", u.email, u.name, m.role, u.disabled_at IS NOT NULL AS disabled
      FROM memberships m JOIN users u ON u.id = m.user_id WHERE m.org_id = $1
      ORDER BY array_position(ARRAY['owner','admin','member','viewer'], m.role), u.email`, [orgId]),
    p.query(`SELECT id::text, name, slug, platform, created_at AS "createdAt" FROM projects WHERE org_id = $1 ORDER BY name`, [orgId]),
    usageDays(orgId),
  ]);
  return { organization: org.rows[0], members: members.rows, projects: projects.rows, days };
}

async function setOrgPlan(c: Ctx) {
  const orgId = id(c.params[1]);
  const plan = (await planCatalog()).find((p) => p.id === str(c.body.plan, 40) && p.assignable);
  if (!plan) throw bad("Unknown plan.");
  return tx(async (db) => {
    const r = await db.query(`UPDATE organizations SET plan = $2, monthly_event_quota = $3 WHERE id = $1 AND deleted_at IS NULL RETURNING slug`,
      [orgId, plan.id, plan.quota]);
    if (!r.rows[0]) throw notFound();
    await audit(db, c.admin, "org_plan", r.rows[0].slug, c.ip, orgId, { plan: plan.id, quota: plan.quota });
    return { ok: true };
  });
}

async function suspendOrg(c: Ctx) {
  const orgId = id(c.params[1]);
  const on = c.body.suspended === true;
  const reason = on ? str(c.body.reason, 500) : "";
  return tx(async (db) => {
    const r = await db.query(on
      ? `UPDATE organizations SET suspended_at = COALESCE(suspended_at, now()), suspended_reason = $2 WHERE id = $1 AND deleted_at IS NULL RETURNING slug`
      : `UPDATE organizations SET suspended_at = NULL, suspended_reason = $2 WHERE id = $1 AND deleted_at IS NULL RETURNING slug`,
    [orgId, reason]);
    if (!r.rows[0]) throw notFound();
    await audit(db, c.admin, on ? "org_suspend" : "org_unsuspend", r.rows[0].slug, c.ip, orgId, { reason });
    return { ok: true };
  });
}

/** Closes an organization exactly as its owner would; the ErrorLens server purges its data two minutes later. */
async function deleteOrg(c: Ctx) {
  const orgId = id(c.params[1]);
  await confirmCode(c.admin, c.body);
  return tx(async (db) => {
    const r = await db.query(`SELECT slug, name, billing_status, deleted_at FROM organizations WHERE id = $1 FOR UPDATE`, [orgId]);
    const o = r.rows[0];
    if (!o) throw notFound();
    if (o.deleted_at) throw conflict("This organization is already being deleted.");
    if (str(c.body.confirm, 100) !== o.slug) throw bad("Type the organization's slug to confirm.");
    if (["active", "trialing", "past_due"].includes(o.billing_status)) {
      throw conflict("It has a running subscription: cancel it in Stripe first.");
    }
    await db.query(`UPDATE organizations SET deleted_at = now(), slug = 'deleted-' || id::text, scim_token_hash = NULL WHERE id = $1`, [orgId]);
    for (const q of [
      `DELETE FROM memberships WHERE org_id = $1`,
      `DELETE FROM invitations WHERE org_id = $1`,
      `DELETE FROM api_tokens WHERE org_id = $1`,
      `UPDATE project_keys SET is_active = false WHERE project_id IN (SELECT id FROM projects WHERE org_id = $1)`,
    ]) await db.query(q, [orgId]);
    await db.query(`INSERT INTO jobs (kind, payload, run_at) VALUES ('org.purge', $1, now() + interval '2 minutes')`,
      [JSON.stringify({ org: orgId })]);
    await audit(db, c.admin, "org_delete", o.slug, c.ip, null, { org_id: orgId, name: o.name });
    return { ok: true };
  });
}

// --- users ----------------------------------------------------------------------------------

const USER = `
  SELECT u.id::text, u.email, u.name, u.is_superuser AS "isSuperuser", u.email_verified_at IS NOT NULL AS "emailVerified",
         u.totp_secret IS NOT NULL AS "mfaEnabled", u.oidc_subject IS NOT NULL AS sso, u.disabled_at AS "disabledAt",
         (SELECT count(*) FROM memberships m WHERE m.user_id = u.id)::int AS organizations,
         (SELECT max(s.last_seen_at) FROM sessions s WHERE s.user_id = u.id) AS "lastSeen", u.created_at AS "createdAt"
  FROM users u`;

async function listUsers(c: Ctx) {
  const q = like(str(c.query.get("q"), 200));
  const f = str(c.query.get("filter"), 20);
  const { rows } = await pool().query(`${USER}
    WHERE ($1 = '' OR u.email ILIKE '%' || $1 || '%' OR u.name ILIKE '%' || $1 || '%')
      AND ($2 = '' OR ($2 = 'disabled' AND u.disabled_at IS NOT NULL) OR ($2 = 'unverified' AND u.email_verified_at IS NULL)
           OR ($2 = 'no-org' AND NOT EXISTS (SELECT 1 FROM memberships m WHERE m.user_id = u.id)))
    ORDER BY u.created_at DESC LIMIT 500`, [q, f]);
  return rows;
}

async function getUser(c: Ctx) {
  const userId = id(c.params[1]);
  const p = pool();
  const u = await p.query(`${USER} WHERE u.id = $1`, [userId]);
  if (!u.rows[0]) throw notFound();
  const [orgs, sessions] = await Promise.all([
    p.query(`SELECT o.id::text AS "orgId", o.name, o.slug, m.role, m.created_at AS "joinedAt" FROM memberships m
      JOIN organizations o ON o.id = m.org_id WHERE m.user_id = $1 ORDER BY o.name`, [userId]),
    p.query(`SELECT created_at AS "createdAt", last_seen_at AS "lastSeen", ip, user_agent AS "userAgent" FROM sessions
      WHERE user_id = $1 AND expires_at > now() ORDER BY last_seen_at DESC LIMIT 50`, [userId]),
  ]);
  return { user: u.rows[0], organizations: orgs.rows, sessions: sessions.rows };
}

const USER_ACTIONS: Record<string, string[]> = {
  // Disabled accounts can't sign in, and their API tokens stop working (the server checks both).
  disable: [`UPDATE users SET disabled_at = COALESCE(disabled_at, now()) WHERE id = $1`, `DELETE FROM sessions WHERE user_id = $1`],
  enable: [`UPDATE users SET disabled_at = NULL WHERE id = $1`],
  logout: [`DELETE FROM sessions WHERE user_id = $1`],
  "reset-2fa": [`UPDATE users SET totp_secret = NULL, totp_pending = NULL, recovery_codes = '{}' WHERE id = $1`, `DELETE FROM sessions WHERE user_id = $1`],
  "verify-email": [`UPDATE users SET email_verified_at = COALESCE(email_verified_at, now()) WHERE id = $1`],
};

async function userAction(c: Ctx) {
  const userId = id(c.params[1]);
  const action = str(c.body.action, 20);
  const stmts = USER_ACTIONS[action];
  if (!stmts) throw bad("Unknown action.");
  return tx(async (db) => {
    const email = await userEmail(db, userId);
    for (const q of stmts) await db.query(q, [userId]);
    await audit(db, c.admin, "user_" + action.replace("-", "_"), email, c.ip);
    return { ok: true };
  });
}

async function userEmail(db: PoolClient, userId: string): Promise<string> {
  const r = await db.query(`SELECT email FROM users WHERE id = $1 FOR UPDATE`, [userId]);
  if (!r.rows[0]) throw notFound();
  return r.rows[0].email;
}

async function setUserPassword(c: Ctx) {
  const userId = id(c.params[1]);
  const pw = typeof c.body.password === "string" ? c.body.password : "";
  const problem = passwordProblem(pw);
  if (problem) throw bad(problem);
  await confirmCode(c.admin, c.body);
  const hash = hashPassword(pw);
  return tx(async (db) => {
    const email = await userEmail(db, userId);
    await db.query(`UPDATE users SET password_hash = $2 WHERE id = $1`, [userId, hash]);
    await db.query(`DELETE FROM sessions WHERE user_id = $1`, [userId]);
    await db.query(`DELETE FROM user_tokens WHERE user_id = $1 AND purpose = 'reset_password'`, [userId]);
    await audit(db, c.admin, "user_password", email, c.ip);
    return { ok: true };
  });
}

async function deleteUser(c: Ctx) {
  const userId = id(c.params[1]);
  await confirmCode(c.admin, c.body);
  return tx(async (db) => {
    const email = await userEmail(db, userId);
    const sole = await db.query(`SELECT o.name FROM memberships m JOIN organizations o ON o.id = m.org_id
      WHERE m.user_id = $1 AND m.role = 'owner' AND NOT EXISTS (
        SELECT 1 FROM memberships m2 WHERE m2.org_id = m.org_id AND m2.role = 'owner' AND m2.user_id <> $1)`, [userId]);
    if (sole.rows.length) {
      throw conflict(`Only owner of ${sole.rows.map((r) => r.name).join(", ")}: make someone else owner or delete the organization first.`);
    }
    await db.query(`UPDATE issues SET assignee_id = NULL WHERE assignee_id = $1`, [userId]);
    await db.query(`DELETE FROM users WHERE id = $1`, [userId]);
    await audit(db, c.admin, "user_delete", email, c.ip);
    return { ok: true };
  });
}

// --- plans ----------------------------------------------------------------------------------

type Plan = { id: string; label: string; quota: number | null; note: string; custom: boolean; assignable: boolean; orgs: number };

async function planCatalog(): Promise<Plan[]> {
  const p = pool();
  const [custom, used] = await Promise.all([
    p.query(`SELECT id, label, monthly_event_quota::float8 AS quota, note FROM plans ORDER BY created_at`),
    p.query(`SELECT plan, count(*)::int AS n FROM organizations WHERE deleted_at IS NULL GROUP BY plan`),
  ]);
  const counts = new Map<string, number>(used.rows.map((r) => [r.plan, r.n]));
  const plans: Plan[] = [
    { id: "free", label: "Free", quota: adminConfig().freeQuota, note: "What new sign-ups get.", custom: false, assignable: true, orgs: 0 },
    ...custom.rows.map((r) => ({ ...r, custom: true, assignable: true, orgs: 0 })),
  ];
  // Plans set elsewhere (self-hosted, Stripe billing): listed so their organizations make sense, not assignable here.
  for (const k of counts.keys()) {
    if (!plans.some((x) => x.id === k)) {
      plans.push({ id: k, label: k === "self-hosted" ? "Unlimited (self-hosted)" : k, quota: null, note: "Set by the server or billing.",
        custom: false, assignable: false, orgs: 0 });
    }
  }
  for (const x of plans) x.orgs = counts.get(x.id) ?? 0;
  return plans;
}

function planInput(body: Record<string, unknown>) {
  const label = str(body.label, 60);
  const note = str(body.note, 200);
  const quota = body.quota === null ? null : Number(body.quota);
  if (!label) throw bad("Name the plan.");
  if (quota !== null && (!Number.isSafeInteger(quota) || quota < 0)) throw bad("The monthly limit must be a whole number, 0 or more.");
  return { label, note, quota };
}

async function createPlan(c: Ctx) {
  const p = planInput(c.body);
  const planId = (str(c.body.id, 40) || p.label.toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "")).slice(0, 40);
  if (!/^[a-z0-9][a-z0-9-]{0,39}$/.test(planId)) throw bad("Plan id: lowercase letters, digits and dashes.");
  if (["free", "self-hosted"].includes(planId)) throw conflict("That id is reserved.");
  return tx(async (db) => {
    const r = await db.query(`INSERT INTO plans (id, label, monthly_event_quota, note) VALUES ($1, $2, $3, $4) ON CONFLICT DO NOTHING`,
      [planId, p.label, p.quota, p.note]);
    if (r.rowCount === 0) throw conflict("A plan with that id already exists.");
    await audit(db, c.admin, "plan_create", planId, c.ip, null, p);
    return { id: planId };
  });
}

async function updatePlan(c: Ctx) {
  const planId = str(c.params[1], 40);
  const p = planInput(c.body);
  return tx(async (db) => {
    const r = await db.query(`UPDATE plans SET label = $2, monthly_event_quota = $3, note = $4 WHERE id = $1`, [planId, p.label, p.quota, p.note]);
    if (r.rowCount === 0) throw notFound();
    // Organizations on the plan get its new limit at once.
    await db.query(`UPDATE organizations SET monthly_event_quota = $2 WHERE plan = $1`, [planId, p.quota]);
    await audit(db, c.admin, "plan_update", planId, c.ip, null, p);
    return { ok: true };
  });
}

async function deletePlan(c: Ctx) {
  const planId = str(c.params[1], 40);
  return tx(async (db) => {
    const n = await db.query(`SELECT count(*)::int AS n FROM organizations WHERE plan = $1 AND deleted_at IS NULL`, [planId]);
    if (n.rows[0].n > 0) throw conflict(`${n.rows[0].n} organization(s) are on this plan: move them to another plan first.`);
    const r = await db.query(`DELETE FROM plans WHERE id = $1`, [planId]);
    if (r.rowCount === 0) throw notFound();
    await audit(db, c.admin, "plan_delete", planId, c.ip);
    return { ok: true };
  });
}

// --- jobs and audit log ---------------------------------------------------------------------

async function jobs() {
  const p = pool();
  const [kinds, failed] = await Promise.all([
    p.query(`SELECT kind,
        count(*) FILTER (WHERE attempts < max_attempts AND (locked_until IS NULL OR locked_until < now()))::int AS pending,
        count(*) FILTER (WHERE attempts < max_attempts AND locked_until > now())::int AS running,
        count(*) FILTER (WHERE attempts >= max_attempts)::int AS failed,
        min(run_at) FILTER (WHERE attempts < max_attempts AND (locked_until IS NULL OR locked_until < now())) AS "oldestPending"
      FROM jobs GROUP BY kind ORDER BY kind`),
    p.query(`SELECT id::float8 AS id, kind, attempts, left(COALESCE(last_error, ''), 500) AS "lastError", run_at AS "runAt", created_at AS "createdAt"
      FROM jobs WHERE attempts >= max_attempts ORDER BY id DESC LIMIT 100`),
  ]);
  return { kinds: kinds.rows, failed: failed.rows };
}

function jobsAction(retry: boolean): Handler {
  return async (c) => {
    const jobId = Number(c.body.id ?? 0);
    if (!Number.isSafeInteger(jobId) || jobId < 0) throw bad("Bad job id.");
    return tx(async (db) => {
      const r = await db.query(retry
        ? `UPDATE jobs SET attempts = 0, run_at = now(), locked_until = NULL WHERE attempts >= max_attempts AND ($1 = 0 OR id = $1)`
        : `DELETE FROM jobs WHERE attempts >= max_attempts AND ($1 = 0 OR id = $1)`, [jobId]);
      await audit(db, c.admin, retry ? "jobs_retry" : "jobs_discard", jobId ? String(jobId) : "all failed", c.ip, null, { count: r.rowCount });
      return { count: r.rowCount };
    });
  };
}

async function auditLog(c: Ctx) {
  const q = str(c.query.get("q"), 200);
  const action = str(c.query.get("action"), 60);
  const before = Number(c.query.get("before") ?? 0) || 0;
  const { rows } = await pool().query(`
    SELECT a.id::float8 AS id, a.action, a.target, a.ip, COALESCE(u.email, a.data->>'superadmin') AS actor, o.slug AS organization,
           a.data, a.created_at AS "createdAt"
    FROM audit_log a LEFT JOIN users u ON u.id = a.actor_id LEFT JOIN organizations o ON o.id = a.org_id
    WHERE ($1 = '' OR a.action LIKE $1 || '%')
      AND ($2 = '' OR a.target ILIKE '%' || $2 || '%' OR u.email ILIKE '%' || $2 || '%' OR o.slug ILIKE '%' || $2 || '%'
           OR a.data->>'superadmin' ILIKE '%' || $2 || '%' OR a.ip = $3)
      AND ($4 = 0 OR a.id < $4)
    ORDER BY a.id DESC LIMIT 200`, [like(action), like(q), q, before]);
  return rows;
}

// --- router ---------------------------------------------------------------------------------

const routes: [string, RegExp, Handler][] = [
  ["GET", /^me$/, async (c) => ({ email: c.admin.email, idleMinutes: IDLE_MINUTES })],
  ["GET", /^overview$/, overview],
  ["GET", /^orgs$/, listOrgs],
  ["GET", /^orgs\/[^/]+$/, getOrg],
  ["POST", /^orgs\/[^/]+\/plan$/, setOrgPlan],
  ["POST", /^orgs\/[^/]+\/suspend$/, suspendOrg],
  ["POST", /^orgs\/[^/]+\/delete$/, deleteOrg],
  ["GET", /^users$/, listUsers],
  ["GET", /^users\/[^/]+$/, getUser],
  ["POST", /^users\/[^/]+\/action$/, userAction],
  ["POST", /^users\/[^/]+\/password$/, setUserPassword],
  ["POST", /^users\/[^/]+\/delete$/, deleteUser],
  ["GET", /^plans$/, async () => planCatalog()],
  ["POST", /^plans$/, createPlan],
  ["PUT", /^plans\/[^/]+$/, updatePlan],
  ["DELETE", /^plans\/[^/]+$/, deletePlan],
  ["GET", /^jobs$/, jobs],
  ["POST", /^jobs\/retry$/, jobsAction(true)],
  ["POST", /^jobs\/discard$/, jobsAction(false)],
  ["GET", /^audit$/, auditLog],
];

const json = (status: number, body: unknown) =>
  NextResponse.json(body, { status, headers: { "Cache-Control": "no-store", "X-Robots-Tag": "noindex" } });

async function handle(req: Request, segments: string[]) {
  if (!adminConfig().enabled) return json(404, { error: "Not found." });
  const method = req.method;
  const path = segments.join("/");
  try {
    if (method !== "GET") {
      // Same-origin JSON only: with the SameSite=Strict cookie, other sites can't make the browser act here.
      const h = await headers();
      const origin = h.get("origin");
      // After the proxy's rewrite, Host is the internal address; the visitor's host is in X-Forwarded-Host (set by
      // Next.js, and overwritten by the edge proxy in production).
      const host = (h.get("x-forwarded-host") ?? h.get("host") ?? "").split(",")[0].trim();
      if (!origin || new URL(origin).host !== host) throw new HttpError(403, "Cross-site request refused.");
      if (method !== "DELETE" && !(h.get("content-type") ?? "").startsWith("application/json")) throw new HttpError(415, "Send JSON.");
    }
    let body: Record<string, unknown> = {};
    if (method === "POST" || method === "PUT") {
      const text = await req.text();
      if (text.length > 64_000) throw new HttpError(413, "Too large.");
      const parsed = text ? JSON.parse(text) : {};
      if (typeof parsed !== "object" || parsed === null || Array.isArray(parsed)) throw bad("Send a JSON object.");
      body = parsed;
    }
    const ip = await clientIP();
    if (method === "POST" && path === "login") return json(200, await login(body, ip));
    if (method === "POST" && path === "logout") return json(200, await logout());
    const admin = await currentAdmin();
    if (!admin) throw new HttpError(401, "Sign in again.");
    const route = routes.find(([m, re]) => m === method && re.test(path));
    if (!route) throw notFound();
    const query = new URL(req.url).searchParams;
    return json(200, (await route[2]({ admin, ip, body, query, params: segments })) ?? { ok: true });
  } catch (e) {
    if (e instanceof HttpError) return json(e.status, { error: e.message });
    if (e instanceof SyntaxError) return json(400, { error: "Bad JSON." });
    console.error("superadmin api", method, path, e);
    return json(500, { error: "Something went wrong. Check the site's logs." });
  }
}

type Params = { params: Promise<{ path: string[] }> };
const make = (r: Request, p: Params) => p.params.then((x) => handle(r, x.path));
export const GET = make;
export const POST = make;
export const PUT = make;
export const DELETE = make;

