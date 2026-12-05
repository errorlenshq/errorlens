// The operator panel is off unless ADMIN_PATH, ADMIN_SECRET and ADMIN_DATABASE_URL are all set. ADMIN_PATH is the
// secret first path segment the panel answers on; every other URL keeps showing the site's 404 page.
export function adminConfig() {
  const path = process.env.ADMIN_PATH ?? "";
  const secret = process.env.ADMIN_SECRET ?? "";
  const db = process.env.ADMIN_DATABASE_URL ?? "";
  const enabled = /^[A-Za-z0-9_-]{16,64}$/.test(path) && secret.length >= 32 && db !== "";
  return { enabled, base: `/${path}`, secret, db, freeQuota: Number(process.env.ADMIN_FREE_EVENT_QUOTA ?? 5000) };
}

/** Where the panel's pages and API live inside the app; never reachable under this name from outside. */
export const INTERNAL = "/sa-internal";
