// Creates or resets an operator account for the admin panel. Run inside the site container:
//
//   docker exec -it errorlens-site node scripts/admin-account.ts create you@example.com
//   docker exec -it errorlens-site node scripts/admin-account.ts reset you@example.com    (new password and authenticator)
//   docker exec -it errorlens-site node scripts/admin-account.ts disable you@example.com
//   docker exec -it errorlens-site node scripts/admin-account.ts list
//
// It asks for the password without echoing it, then prints the authenticator key to add to your app.
import { randomUUID } from "node:crypto";
import { createInterface } from "node:readline";
import pg from "pg";
import { base32, hashPassword, newTotpSecret, passwordProblem, seal, totpUri, verifyTotp } from "../lib/admin/core.ts";

const [cmd, emailArg] = process.argv.slice(2);
const secret = process.env.ADMIN_SECRET ?? "";
const db = process.env.ADMIN_DATABASE_URL ?? "";
if (!db || secret.length < 32) fail("Set ADMIN_DATABASE_URL and ADMIN_SECRET (32+ characters) first.");

function fail(msg: string): never {
  console.error(msg);
  process.exit(1);
}

// One shared reader: lines typed (or piped) ahead of a prompt aren't lost between questions.
const tty = !!process.stdin.isTTY;
const rl = createInterface({ input: process.stdin, output: process.stdout, terminal: tty });
const lines: string[] = [];
const waiting: ((s: string) => void)[] = [];
rl.on("line", (l) => { const w = waiting.shift(); if (w) w(l); else lines.push(l); });

function ask(prompt: string, hidden = false): Promise<string> {
  process.stdout.write(prompt);
  const out = rl as unknown as { _writeToOutput: (s: string) => void };
  const original = out._writeToOutput;
  if (hidden && tty) out._writeToOutput = () => {};
  return new Promise((res) => {
    const done = (a: string) => { out._writeToOutput = original; if (hidden && tty) process.stdout.write("\n"); res(a); };
    const l = lines.shift();
    if (l !== undefined) done(l); else waiting.push(done);
  });
}

async function credentials(email: string) {
  const pw = await ask("New password: ", true);
  const problem = passwordProblem(pw);
  if (problem) fail(problem);
  if (pw !== (await ask("Same password again: ", true))) fail("The passwords don't match.");
  const totp = newTotpSecret();
  console.log(`\nAdd this key to your authenticator app (account: ${email}):\n\n  ${base32(totp).replace(/(.{4})/g, "$1 ").trim()}\n`);
  console.log(`Or open this link on a phone with an authenticator app:\n  ${totpUri(email, totp)}\n`);
  for (let i = 0; i < 3; i++) {
    if (verifyTotp(totp, await ask("Enter the 6-digit code it shows: "))) return { hash: hashPassword(pw), sealed: seal(secret, totp) };
    console.log("That code doesn't match; check the key and your phone's clock.");
  }
  fail("Not saved.");
}

const client = new pg.Client({ connectionString: db });
await client.connect();
try {
  const email = (emailArg ?? "").trim().toLowerCase();
  if (cmd === "list") {
    const { rows } = await client.query(`SELECT email, disabled_at, last_login_at, created_at FROM superadmins ORDER BY created_at`);
    for (const r of rows) console.log(`${r.email}\t${r.disabled_at ? "disabled" : "active"}\tlast sign-in ${r.last_login_at?.toISOString() ?? "never"}`);
  } else if (!/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(email)) {
    fail("Usage: admin-account.ts create|reset|disable|enable <email>  or  admin-account.ts list");
  } else if (cmd === "create") {
    const exists = await client.query(`SELECT 1 FROM superadmins WHERE lower(email) = $1`, [email]);
    if (exists.rowCount) fail("That account exists; use reset.");
    const c = await credentials(email);
    await client.query(`INSERT INTO superadmins (id, email, password_hash, totp_secret) VALUES ($1, $2, $3, $4)`, [randomUUID(), email, c.hash, c.sealed]);
    console.log("Created. Sign in at your admin path.");
  } else if (cmd === "reset") {
    const c = await credentials(email);
    const r = await client.query(`UPDATE superadmins SET password_hash = $2, totp_secret = $3, totp_last_step = 0, disabled_at = NULL WHERE lower(email) = $1 RETURNING id`,
      [email, c.hash, c.sealed]);
    if (!r.rowCount) fail("No such account.");
    await client.query(`DELETE FROM superadmin_sessions WHERE admin_id = $1`, [r.rows[0].id]);
    console.log("Reset. Old sessions are signed out.");
  } else if (cmd === "disable" || cmd === "enable") {
    const r = await client.query(`UPDATE superadmins SET disabled_at = ${cmd === "disable" ? "now()" : "NULL"} WHERE lower(email) = $1 RETURNING id`, [email]);
    if (!r.rowCount) fail("No such account.");
    if (cmd === "disable") await client.query(`DELETE FROM superadmin_sessions WHERE admin_id = $1`, [r.rows[0].id]);
    console.log(cmd === "disable" ? "Disabled and signed out." : "Enabled.");
  } else {
    fail("Unknown command.");
  }
} finally {
  rl.close();
  await client.end();
}
