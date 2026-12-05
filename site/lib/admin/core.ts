// Cryptography for the operator panel. Node built-ins only, so the account script can use it as well.
// Password hashes use the ErrorLens server's exact argon2id format, so a password set here works at sign-in.
import { argon2Sync, createCipheriv, createDecipheriv, createHash, createHmac, randomBytes, timingSafeEqual } from "node:crypto";

const ARGON = { memory: 19 * 1024, passes: 2, parallelism: 1, tagLength: 32 } as const;

const b64 = (b: Buffer) => b.toString("base64").replace(/=+$/, "");

export function hashPassword(password: string): string {
  const salt = randomBytes(16);
  const key = argon2Sync("argon2id", { message: password, nonce: salt, ...ARGON });
  return `$argon2id$v=19$m=${ARGON.memory},t=${ARGON.passes},p=${ARGON.parallelism}$${b64(salt)}$${b64(key)}`;
}

export function verifyPassword(encoded: string, password: string): boolean {
  const parts = encoded.split("$");
  if (parts.length !== 6 || parts[1] !== "argon2id" || parts[2] !== "v=19") return false;
  const m = /^m=(\d+),t=(\d+),p=(\d+)$/.exec(parts[3]);
  if (!m) return false;
  const salt = Buffer.from(parts[4], "base64");
  const want = Buffer.from(parts[5], "base64");
  const got = argon2Sync("argon2id", {
    message: password, nonce: salt, memory: Number(m[1]), passes: Number(m[2]), parallelism: Number(m[3]), tagLength: want.length,
  });
  return got.length === want.length && timingSafeEqual(got, want);
}

/** Burns the same time as a real check, so sign-in timing doesn't reveal which emails exist. */
const dummy = "$argon2id$v=19$m=19456,t=2,p=1$c29tZXNhbHRzb21lc2FsdA$q9ZTlCCLIs1Q6xP1F3d1lq0h0zO0r5bS9KkF0pEw5Wc";
export function verifyDummy(password: string) { verifyPassword(dummy, password); }

/** The server's password rule. */
export function passwordProblem(pw: string): string | null {
  const n = [...pw].length;
  return n < 10 || n > 256 ? "Passwords must be 10 to 256 characters." : null;
}

// --- sessions ---------------------------------------------------------------------------

export function newToken(): { token: string; hash: Buffer } {
  const token = randomBytes(32).toString("base64url");
  return { token, hash: hashToken(token) };
}
export const hashToken = (token: string) => createHash("sha256").update(token).digest();

// --- sealed secrets (AES-256-GCM, key derived from the panel's secret) ------------------------

function key(secret: string) {
  if (secret.length < 32) throw new Error("ADMIN_SECRET must be at least 32 characters");
  return createHash("sha256").update("errorlens-superadmin-totp\0" + secret).digest();
}
export function seal(secret: string, plain: Buffer): Buffer {
  const iv = randomBytes(12);
  const c = createCipheriv("aes-256-gcm", key(secret), iv);
  const body = Buffer.concat([c.update(plain), c.final()]);
  return Buffer.concat([iv, c.getAuthTag(), body]);
}
export function open(secret: string, sealed: Buffer): Buffer {
  const d = createDecipheriv("aes-256-gcm", key(secret), sealed.subarray(0, 12));
  d.setAuthTag(sealed.subarray(12, 28));
  return Buffer.concat([d.update(sealed.subarray(28)), d.final()]);
}

// --- authenticator codes (RFC 6238: SHA-1, 6 digits, 30 seconds) ------------------------

const B32 = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567";
export function base32(b: Buffer): string {
  let bits = 0, value = 0, out = "";
  for (const byte of b) {
    value = (value << 8) | byte;
    bits += 8;
    while (bits >= 5) { out += B32[(value >>> (bits - 5)) & 31]; bits -= 5; }
  }
  if (bits > 0) out += B32[(value << (5 - bits)) & 31];
  return out;
}

export const newTotpSecret = () => randomBytes(20);

function code(secret: Buffer, step: number): string {
  const msg = Buffer.alloc(8);
  msg.writeBigUInt64BE(BigInt(step));
  const h = createHmac("sha1", secret).update(msg).digest();
  const o = h[h.length - 1] & 15;
  return String((h.readUInt32BE(o) & 0x7fffffff) % 1_000_000).padStart(6, "0");
}

/** Returns the time step of a valid code (one step of clock drift either way), or 0. */
export function verifyTotp(secret: Buffer, input: string, now = Date.now()): number {
  const c = input.replace(/\s/g, "");
  if (!/^\d{6}$/.test(c)) return 0;
  const t = Math.floor(now / 30_000);
  for (const s of [t, t - 1, t + 1]) {
    if (timingSafeEqual(Buffer.from(code(secret, s)), Buffer.from(c))) return s;
  }
  return 0;
}

export const totpUri = (email: string, secret: Buffer) =>
  `otpauth://totp/ErrorLens%20Admin:${encodeURIComponent(email)}?secret=${base32(secret)}&issuer=ErrorLens%20Admin`;
