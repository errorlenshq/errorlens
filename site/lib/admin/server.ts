import "server-only";
import { Pool, type PoolClient } from "pg";
import { cookies, headers } from "next/headers";
import { hashToken } from "./core";
import { adminConfig } from "./config";

export { adminConfig };

const g = globalThis as unknown as { __saPool?: Pool };
export function pool(): Pool {
  if (!g.__saPool) {
    g.__saPool = new Pool({ connectionString: adminConfig().db, max: 5, idleTimeoutMillis: 30_000, statement_timeout: 30_000 });
  }
  return g.__saPool;
}

export async function tx<T>(fn: (c: PoolClient) => Promise<T>): Promise<T> {
  const c = await pool().connect();
  try {
    await c.query("BEGIN");
    const out = await fn(c);
    await c.query("COMMIT");
    return out;
  } catch (e) {
    await c.query("ROLLBACK").catch(() => {});
    throw e;
  } finally {
    c.release();
  }
}

// --- sessions ---------------------------------------------------------------------------

export const SESSION_HOURS = 12;
export const IDLE_MINUTES = 60;
export const cookieName = () => (process.env.NODE_ENV === "production" ? "__Host-el_sa" : "el_sa");

export type Admin = { id: string; email: string };

/** The signed-in operator, or null. Sessions end after 12 hours, or after an hour without use. */
export async function currentAdmin(): Promise<Admin | null> {
  if (!adminConfig().enabled) return null;
  const token = (await cookies()).get(cookieName())?.value;
  if (!token || token.length > 100) return null;
  const { rows } = await pool().query<Admin>(
    `UPDATE superadmin_sessions s SET last_seen_at = now()
     FROM superadmins a
     WHERE s.token_hash = $1 AND a.id = s.admin_id AND a.disabled_at IS NULL
       AND s.expires_at > now() AND s.last_seen_at > now() - make_interval(mins => $2)
     RETURNING a.id::text, a.email`,
    [hashToken(token), IDLE_MINUTES],
  );
  return rows[0] ?? null;
}

export async function clientIP(): Promise<string> {
  // The edge proxy sets X-Forwarded-For to the visitor's address (from Cloudflare's header when it came through it).
  const h = await headers();
  return (h.get("x-forwarded-for") ?? "").split(",")[0].trim().slice(0, 64);
}

// --- rate limits (per process; the site runs as one) ------------------------------------------

const buckets = new Map<string, { n: number; reset: number }>();
export function allow(key: string, max: number, windowMs: number): boolean {
  const now = Date.now();
  const b = buckets.get(key);
  if (!b || b.reset < now) {
    if (buckets.size > 10_000) buckets.clear();
    buckets.set(key, { n: 1, reset: now + windowMs });
    return true;
  }
  b.n++;
  return b.n <= max;
}

// --- audit ------------------------------------------------------------------------------

/** Records an operator action in the server-wide audit log (actor: the operator's email in data). */
export async function audit(c: PoolClient, admin: Admin, action: string, target: string, ip: string, orgId: string | null = null,
  data: Record<string, unknown> = {}) {
  await c.query(`INSERT INTO audit_log (org_id, actor_id, action, target, ip, data) VALUES ($1, NULL, $2, $3, $4, $5)`,
    [orgId, "superadmin." + action, target, ip, JSON.stringify({ ...data, superadmin: admin.email })]);
}
