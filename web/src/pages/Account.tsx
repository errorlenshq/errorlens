import { FormEvent, useCallback, useEffect, useState } from "react";
import { api, NotificationSettings, Session, User } from "../api";
import { timeAgo } from "../ui";
import { goToOrg } from "../router";

export function AccountPage({ user, canCreateOrg, onChanged, org }: { user: User; canCreateOrg: boolean; onChanged: () => void; org?: string }) {
  return (
    <>
      <div className="page-head"><h1>Your account</h1></div>
      <p className="muted">{user.email}</p>
      {org && <NotificationsSection org={org} />}
      <PasswordSection />
      <MFASection />
      <SessionsSection />
      {canCreateOrg && <NewOrgSection onChanged={onChanged} />}
      <CloseAccountSection />
    </>
  );
}

function PasswordSection() {
  const [cur, setCur] = useState("");
  const [next, setNext] = useState("");
  const [msg, setMsg] = useState("");
  const [error, setError] = useState("");
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setMsg(""); setError("");
    try { await api.changePassword(cur, next); setMsg("Password changed."); setCur(""); setNext(""); } catch (err) { setError((err as Error).message); }
  };
  return (
    <form className="card form-grid" onSubmit={submit}>
      <h2>Password</h2>
      <label>Current password<input type="password" required value={cur} onChange={(e) => setCur(e.target.value)} autoComplete="current-password" /></label>
      <label>New password<input type="password" required minLength={10} value={next} onChange={(e) => setNext(e.target.value)} autoComplete="new-password" /></label>
      <div className="row"><button>Change password</button>{msg && <span className="ok-text">{msg}</span>}{error && <span className="error">{error}</span>}</div>
    </form>
  );
}

function MFASection() {
  const [status, setStatus] = useState<{ enabled: boolean; recoveryCodesLeft: number } | null>(null);
  const [setup, setSetup] = useState<{ secret: string; uri: string } | null>(null);
  const [code, setCode] = useState("");
  const [codes, setCodes] = useState<string[]>([]);
  const [password, setPassword] = useState("");
  const [error, setError] = useState("");
  const load = useCallback(() => { api.mfaStatus().then(setStatus).catch((e) => setError(e.message)); }, []);
  useEffect(load, [load]);

  const act = (fn: () => Promise<void>) => async (e?: FormEvent) => {
    e?.preventDefault();
    setError("");
    try { await fn(); } catch (err) { setError((err as Error).message); }
  };

  return (
    <section className="card form-grid">
      <h2>Two-factor authentication</h2>
      {status?.enabled ? (
        <>
          <p>✅ Enabled. {status.recoveryCodesLeft} recovery codes left.</p>
          {codes.length > 0 && <RecoveryCodes codes={codes} />}
          <form className="row" onSubmit={act(async () => { await api.mfaDisable(password); setPassword(""); setCodes([]); load(); })}>
            <input type="password" aria-label="Password" placeholder="Password to turn off 2FA" required value={password} onChange={(e) => setPassword(e.target.value)} />
            <button className="ghost danger">Turn off</button>
          </form>
        </>
      ) : setup ? (
        <form className="form-grid" onSubmit={act(async () => { const r = await api.mfaConfirm(code); setCodes(r.recoveryCodes); setSetup(null); setCode(""); load(); })}>
          <p className="muted small">Add this account to an authenticator app (1Password, Google Authenticator, Authy…) using the setup key or link, then enter the 6-digit code it shows.</p>
          <label>Setup key<code className="mono setup-key">{setup.secret.match(/.{1,4}/g)?.join(" ")}</code></label>
          <a className="link small" href={setup.uri}>Open in authenticator app</a>
          <label>Code<input inputMode="numeric" autoComplete="one-time-code" required value={code} onChange={(e) => setCode(e.target.value)} /></label>
          <div className="row"><button>Turn on</button><button type="button" className="ghost" onClick={() => setSetup(null)}>Cancel</button></div>
        </form>
      ) : (
        <>
          <p className="muted">Protect your account with a code from your phone in addition to your password.</p>
          <div><button onClick={act(async () => setSetup(await api.mfaSetup()))}>Set up two-factor authentication</button></div>
        </>
      )}
      {error && <p className="error">{error}</p>}
    </section>
  );
}

function RecoveryCodes({ codes }: { codes: string[] }) {
  return (
    <div className="recovery">
      <p className="small"><strong>Save these recovery codes now.</strong> Each works once if you lose your phone. They won't be shown again.</p>
      <pre className="mono">{codes.join("\n")}</pre>
    </div>
  );
}

function NewOrgSection({ onChanged }: { onChanged: () => void }) {
  const [name, setName] = useState("");
  const [error, setError] = useState("");
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError("");
    try {
      const org = await api.createOrganization(name);
      onChanged();
      goToOrg(org.slug, "projects");
    } catch (err) { setError((err as Error).message); }
  };
  return (
    <form className="card row" onSubmit={submit}>
      <input aria-label="Organization name" placeholder="New organization name" required value={name} onChange={(e) => setName(e.target.value)} />
      <button>Create organization</button>
      {error && <p className="error">{error}</p>}
    </form>
  );
}

// device turns a user agent into "Chrome on macOS".
function device(ua: string): string {
  if (!ua) return "Unknown device";
  const browser = /Edg\//.test(ua) ? "Edge" : /OPR\//.test(ua) ? "Opera" : /Firefox\//.test(ua) ? "Firefox"
    : /Chrome\//.test(ua) ? "Chrome" : /Safari\//.test(ua) ? "Safari" : /curl|python|Go-http/i.test(ua) ? "Script" : "Browser";
  const os = /Windows/.test(ua) ? "Windows" : /iPhone|iPad/.test(ua) ? "iOS" : /Mac OS X/.test(ua) ? "macOS"
    : /Android/.test(ua) ? "Android" : /Linux/.test(ua) ? "Linux" : "";
  return os ? `${browser} on ${os}` : browser;
}

function SessionsSection() {
  const [sessions, setSessions] = useState<Session[] | null>(null);
  const [error, setError] = useState("");
  const load = useCallback(() => { api.sessions().then(setSessions).catch((e) => setError(e.message)); }, []);
  useEffect(load, [load]);
  const act = async (fn: () => Promise<unknown>) => {
    setError("");
    try { await fn(); load(); } catch (e) { setError((e as Error).message); }
  };
  const others = (sessions ?? []).filter((x) => !x.current).length;
  return (
    <section className="card">
      <h2>Where you're signed in</h2>
      <p className="muted small">Changing your password or two-factor settings signs out everywhere else too.</p>
      <ul className="rows">
        {sessions?.map((x) => (
          <li key={x.id} className="row-item">
            <strong>{device(x.userAgent)}</strong>
            <span className="muted">{x.ip || "unknown address"}</span>
            <span className="muted small" title={new Date(x.lastSeenAt).toLocaleString()}>active {timeAgo(x.lastSeenAt)}</span>
            <span className="spacer" />
            {x.current ? <span className="badge">this device</span> : (
              <button className="ghost small" onClick={() => act(() => api.revokeSession(x.id))}>Sign out</button>
            )}
          </li>
        ))}
      </ul>
      {others > 0 && <button className="ghost" onClick={() => act(api.revokeOtherSessions)}>Sign out of {others} other session{others === 1 ? "" : "s"}</button>}
      {error && <p className="error">{error}</p>}
    </section>
  );
}

function NotificationsSection({ org }: { org: string }) {
  const [st, setSt] = useState<NotificationSettings | null>(null);
  const [msg, setMsg] = useState("");
  useEffect(() => { api.notificationSettings(org).then(setSt).catch(() => {}); }, [org]);
  if (!st) return null;
  const save = async (next: NotificationSettings) => {
    setSt(next); setMsg("");
    try { setSt(await api.saveNotificationSettings(org, next)); setMsg("Saved."); } catch (e) { setMsg((e as Error).message); }
  };
  const row = (k: keyof NotificationSettings, label: string) => (
    <label className="inline"><input type="checkbox" checked={st[k]} onChange={(e) => save({ ...st, [k]: e.target.checked })} /> {label}</label>
  );
  return (
    <section className="card">
      <h2>Notifications</h2>
      <p className="muted small">Emails about your issues in {org} (alert rules are set up separately, under Alerts).</p>
      <div className="stack-col">
        {row("assigned", "An issue is assigned to me")}
        {row("comments", "Someone comments on an issue assigned to me")}
        {row("regressions", "An issue assigned to me comes back after being resolved")}
      </div>
      {msg && <p className="muted small">{msg}</p>}
    </section>
  );
}

function CloseAccountSection() {
  const [open, setOpen] = useState(false);
  const [password, setPassword] = useState("");
  const [error, setError] = useState("");
  return (
    <section className="card">
      <h2>Close account</h2>
      <p className="muted small">Deletes your account and signs you out everywhere. Organizations you alone own must be handed to another owner or deleted first.</p>
      {!open ? <button className="ghost danger" onClick={() => setOpen(true)}>Close my account…</button> : (
        <form onSubmit={async (e) => {
          e.preventDefault(); setError("");
          try { await api.closeAccount(password); location.href = "/"; } catch (err) { setError((err as Error).message); }
        }}>
          <label>Password <span className="muted small">(with single sign-on and no password: leave empty right after signing in)</span>
            <input type="password" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} />
          </label>
          <button className="danger-btn">Close my account for good</button> <button type="button" className="ghost" onClick={() => setOpen(false)}>Cancel</button>
        </form>
      )}
      {error && <p className="error small">{error}</p>}
    </section>
  );
}
