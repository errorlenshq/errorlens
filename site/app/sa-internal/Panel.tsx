"use client";
import { createContext, useCallback, useContext, useEffect, useState } from "react";

// --- types ----------------------------------------------------------------------------------

type Day = { day: string; accepted: number; dropped: number };
type Org = {
  id: string; name: string; slug: string; plan: string; quota: number | null; billingStatus: string; members: number; projects: number;
  usedThisMonth: number; createdAt: string; suspendedAt: string | null; suspendedReason: string; deletedAt: string | null;
};
type OrgDetail = {
  organization: Org;
  members: { userId: string; email: string; name: string; role: string; disabled: boolean }[];
  projects: { id: string; name: string; slug: string; platform: string }[];
  days: Day[];
};
type User = {
  id: string; email: string; name: string; isSuperuser: boolean; emailVerified: boolean; mfaEnabled: boolean; sso: boolean;
  disabledAt: string | null; organizations: number; lastSeen: string | null; createdAt: string;
};
type UserDetail = {
  user: User;
  organizations: { orgId: string; name: string; slug: string; role: string }[];
  sessions: { createdAt: string; lastSeen: string; ip: string; userAgent: string }[];
};
type Plan = { id: string; label: string; quota: number | null; note: string; custom: boolean; assignable: boolean; orgs: number };
type Jobs = {
  kinds: { kind: string; pending: number; running: number; failed: number; oldestPending: string | null }[];
  failed: { id: number; kind: string; attempts: number; lastError: string; createdAt: string }[];
};
type AuditRow = { id: number; action: string; target: string; ip: string; actor: string | null; organization: string | null; createdAt: string };
type Overview = { counts: Record<string, number>; days: Day[]; database: { bytes: number; tables: { name: string; bytes: number }[] } };

// --- api ------------------------------------------------------------------------------------

const Base = createContext("");

function useApi() {
  const base = useContext(Base);
  return useCallback(async <T,>(method: string, path: string, body?: unknown): Promise<T> => {
    const res = await fetch(`${base}/api/${path.replace(/\?|$/, (m) => "/" + m)}`, {
      method, credentials: "same-origin",
      headers: body !== undefined ? { "Content-Type": "application/json" } : undefined,
      body: body !== undefined ? JSON.stringify(body) : undefined,
    });
    if (res.status === 401) { location.reload(); throw new Error("Signed out."); }
    const data = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(data.error ?? `Request failed (${res.status})`);
    return data as T;
  }, [base]);
}

function useLoad<T>(path: string | null) {
  const api = useApi();
  const [data, setData] = useState<T | null>(null);
  const [error, setError] = useState("");
  const reload = useCallback(() => {
    if (path === null) return;
    api<T>("GET", path).then((d) => { setData(d); setError(""); }).catch((e) => setError(e.message));
  }, [api, path]);
  useEffect(() => { const t = setTimeout(reload, 200); return () => clearTimeout(t); }, [reload]);
  return { data, error, reload };
}

// --- helpers --------------------------------------------------------------------------------

const qs = (p: Record<string, string>) => {
  const s = new URLSearchParams(Object.entries(p).filter(([, v]) => v)).toString();
  return s ? `?${s}` : "";
};
const count = (n: number) => (n >= 1e9 ? `${(n / 1e9).toFixed(1)}B` : n >= 1e6 ? `${(n / 1e6).toFixed(1)}M` : n >= 1e4 ? `${(n / 1e3).toFixed(1)}k` : n.toLocaleString());
const bytes = (n: number) => {
  const u = ["B", "KB", "MB", "GB", "TB"];
  let i = 0;
  while (n >= 1024 && i < u.length - 1) { n /= 1024; i++; }
  return `${n >= 10 || i === 0 ? Math.round(n) : n.toFixed(1)} ${u[i]}`;
};
const date = (iso: string) => new Date(iso).toLocaleDateString(undefined, { year: "numeric", month: "short", day: "numeric" });
function ago(iso: string) {
  const s = (Date.now() - new Date(iso).getTime()) / 1000;
  if (s < 60) return "just now";
  if (s < 3600) return `${Math.floor(s / 60)}m ago`;
  if (s < 86400) return `${Math.floor(s / 3600)}h ago`;
  if (s < 86400 * 60) return `${Math.floor(s / 86400)}d ago`;
  return date(iso);
}
const limit = (q: number | null) => (q === null ? "No limit" : `${q.toLocaleString()} error events a month`);

function Bars({ data, height = 60, label }: { data: number[]; height?: number; label: string }) {
  const max = Math.max(1, ...data);
  const w = 100 / Math.max(1, data.length);
  return (
    <svg className="sa-bars" viewBox={`0 0 100 ${height}`} preserveAspectRatio="none" height={height} role="img" aria-label={label}>
      {data.map((n, i) => {
        const h = n === 0 ? 0 : Math.max(1.5, (n / max) * height);
        return <rect key={i} x={i * w + w * 0.12} width={w * 0.76} y={height - h} height={h}><title>{n.toLocaleString()}</title></rect>;
      })}
    </svg>
  );
}

// --- shell ----------------------------------------------------------------------------------

const TABS = [["overview", "Overview"], ["orgs", "Organizations"], ["users", "Users"], ["plans", "Plans"], ["jobs", "Background jobs"], ["audit", "Audit log"]] as const;
type Tab = (typeof TABS)[number][0];

export function Panel({ base, email }: { base: string; email: string }) {
  const [tab, setTab] = useState<Tab>("overview");
  useEffect(() => {
    const h = location.hash.slice(1) as Tab;
    if (TABS.some(([t]) => t === h)) setTab(h);
  }, []);
  const choose = (t: Tab) => { setTab(t); history.replaceState(null, "", `#${t}`); };
  const signOut = async () => {
    await fetch(`${base}/api/logout/`, { method: "POST", credentials: "same-origin", headers: { "Content-Type": "application/json" }, body: "{}" });
    location.reload();
  };
  return (
    <Base.Provider value={base}>
      <header className="sa-top">
        <strong>ErrorLens admin</strong>
        <nav>{TABS.map(([t, label]) => <button key={t} className={tab === t ? "on" : ""} onClick={() => choose(t)}>{label}</button>)}</nav>
        <span className="sa-muted">{email}</span>
        <button className="ghost small" onClick={signOut}>Sign out</button>
      </header>
      <main className="sa-main">
        {tab === "overview" && <OverviewTab />}
        {tab === "orgs" && <OrgsTab />}
        {tab === "users" && <UsersTab />}
        {tab === "plans" && <PlansTab />}
        {tab === "jobs" && <JobsTab />}
        {tab === "audit" && <AuditTab />}
      </main>
    </Base.Provider>
  );
}

// --- overview -------------------------------------------------------------------------------

function OverviewTab() {
  const { data, error } = useLoad<Overview>("overview");
  if (error) return <p className="sa-error">{error}</p>;
  if (!data) return <p className="sa-muted">Loading…</p>;
  const c = data.counts;
  const stat = (label: string, value: number, sub?: string, bad?: boolean) => (
    <div className="sa-stat"><span>{label}</span><strong className={bad && value ? "sa-danger" : ""}>{count(value)}</strong>{sub && <small>{sub}</small>}</div>
  );
  return (
    <>
      <div className="sa-stats">
        {stat("Organizations", c.organizations, [c.suspendedOrganizations && `${c.suspendedOrganizations} suspended`, c.deletingOrganizations && `${c.deletingOrganizations} being deleted`].filter(Boolean).join(" · "))}
        {stat("Users", c.users, `${c.newUsers7d} new this week${c.disabledUsers ? ` · ${c.disabledUsers} disabled` : ""}`)}
        {stat("Projects", c.projects)}
        {stat("Signed in today", c.activeSessions, "active sessions")}
        {stat("Error events today", c.eventsToday)}
        {stat("Error events this month", c.eventsThisMonth, c.droppedThisMonth ? `${count(c.droppedThisMonth)} dropped` : undefined)}
        {stat("Jobs waiting", c.jobsPending, `${c.jobsRunning} running`)}
        {stat("Failed jobs", c.jobsFailed, undefined, true)}
      </div>
      <section className="sa-card">
        <h2>Error events, last 30 days</h2>
        <Bars data={data.days.map((d) => d.accepted)} label="Error events per day" />
        <div className="sa-axis sa-muted"><span>{data.days[0]?.day}</span><span>{data.days[data.days.length - 1]?.day}</span></div>
        {data.days.some((d) => d.dropped > 0) && <><h3>Dropped (over a limit or rate-limited)</h3><Bars data={data.days.map((d) => d.dropped)} height={30} label="Dropped per day" /></>}
      </section>
      <section className="sa-card">
        <h2>Database · {bytes(data.database.bytes)}</h2>
        <table className="sa-table compact"><tbody>
          {data.database.tables.map((t) => <tr key={t.name}><td className="mono">{t.name}</td><td className="num">{bytes(t.bytes)}</td></tr>)}
        </tbody></table>
      </section>
    </>
  );
}

// --- organizations --------------------------------------------------------------------------

function OrgsTab() {
  const [q, setQ] = useState("");
  const { data: orgs, error, reload } = useLoad<Org[]>(`orgs${qs({ q })}`);
  const plans = useLoad<Plan[]>("plans");
  const [open, setOpen] = useState<string | null>(null);
  const label = (id: string) => plans.data?.find((p) => p.id === id)?.label ?? id;
  return (
    <>
      <div className="sa-toolbar"><input type="search" placeholder="Search by name or slug" value={q} onChange={(e) => setQ(e.target.value)} /></div>
      {error && <p className="sa-error">{error}</p>}
      <div className="sa-card flush">
        <table className="sa-table">
          <thead><tr><th>Organization</th><th>Plan</th><th>Error events this month</th><th className="num">Members</th><th className="num">Projects</th><th>Created</th></tr></thead>
          <tbody>
            {!orgs && !error && <tr><td colSpan={6} className="sa-muted">Loading…</td></tr>}
            {orgs?.length === 0 && <tr><td colSpan={6} className="sa-muted">No organizations found.</td></tr>}
            {orgs?.map((o) => {
              const share = o.quota ? Math.min(1, o.usedThisMonth / o.quota) : 0;
              return (
                <tr key={o.id} className={o.deletedAt ? "gone" : ""}>
                  <td>
                    {o.deletedAt ? <strong>{o.name}</strong> : <button className="link" onClick={() => setOpen(o.id)}>{o.name}</button>}
                    <div className="sa-muted mono">{o.slug}</div>
                    {o.suspendedAt && !o.deletedAt && <span className="badge danger" title={o.suspendedReason}>Suspended</span>}
                    {o.deletedAt && <span className="badge">Being deleted</span>}
                  </td>
                  <td><span className="badge accent">{label(o.plan)}</span>{o.billingStatus && <div className="sa-muted">{o.billingStatus}</div>}</td>
                  <td>
                    <strong>{count(o.usedThisMonth)}</strong> <span className="sa-muted">{o.quota === null ? "· no limit" : `of ${count(o.quota)}`}</span>
                    {o.quota !== null && <div className={`sa-quota${share >= 1 ? " full" : share >= 0.8 ? " high" : ""}`}><span style={{ width: `${Math.max(2, share * 100)}%` }} /></div>}
                  </td>
                  <td className="num">{o.members}</td>
                  <td className="num">{o.projects}</td>
                  <td>{date(o.createdAt)}</td>
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>
      {open && <OrgDialog id={open} plans={plans.data ?? []} onClose={() => setOpen(null)} onChanged={() => { reload(); plans.reload(); }} />}
    </>
  );
}

function OrgDialog({ id, plans, onClose, onChanged }: { id: string; plans: Plan[]; onClose: () => void; onChanged: () => void }) {
  const api = useApi();
  const { data: d, error, reload } = useLoad<OrgDetail>(`orgs/${id}`);
  const [confirm, setConfirm] = useState<null | "suspend" | "delete" | "plan">(null);
  const [err, setErr] = useState("");
  const o = d?.organization;
  const changed = () => { reload(); onChanged(); };
  const unsuspend = () => api("POST", `orgs/${id}/suspend`, { suspended: false }).then(changed).catch((e) => setErr(e.message));
  return (
    <Dialog title={o?.name ?? "Organization"} wide onClose={onClose}>
      {(error || err) && <p className="sa-error">{error || err}</p>}
      {!d && !error && <p className="sa-muted">Loading…</p>}
      {o && d && (
        <>
          <p className="sa-muted"><span className="mono">{o.slug}</span> · {plans.find((p) => p.id === o.plan)?.label ?? o.plan} ({limit(o.quota)}) · created {date(o.createdAt)}</p>
          {o.suspendedAt && <p className="sa-error">Suspended {ago(o.suspendedAt)}{o.suspendedReason && <>: {o.suspendedReason}</>}. Members can't open it and its SDK keys are refused.</p>}
          <div className="sa-row">
            <button className="ghost small" onClick={() => setConfirm("plan")}>Change plan</button>
            {o.suspendedAt ? <button className="ghost small" onClick={unsuspend}>Lift suspension</button> : <button className="ghost small" onClick={() => setConfirm("suspend")}>Suspend</button>}
            <button className="danger small" onClick={() => setConfirm("delete")}>Delete…</button>
          </div>
          <h3>Error events, last 30 days</h3>
          <Bars data={d.days.map((x) => x.accepted)} height={40} label="Error events per day" />
          <h3>Members ({d.members.length})</h3>
          <table className="sa-table compact"><tbody>
            {d.members.map((m) => (
              <tr key={m.userId}><td>{m.name || m.email} {m.name && <span className="sa-muted">{m.email}</span>} {m.disabled && <span className="badge danger">Disabled</span>}</td><td className="num"><span className="badge">{m.role}</span></td></tr>
            ))}
          </tbody></table>
          <h3>Projects ({d.projects.length})</h3>
          {d.projects.length === 0 ? <p className="sa-muted">No projects.</p> : (
            <table className="sa-table compact"><tbody>
              {d.projects.map((p) => <tr key={p.id}><td>{p.name} <span className="sa-muted mono">{p.slug}</span></td><td className="num sa-muted">{p.platform}</td></tr>)}
            </tbody></table>
          )}
        </>
      )}
      {confirm === "plan" && o && <PlanPicker org={o} plans={plans} onClose={() => setConfirm(null)} onSaved={changed} />}
      {confirm === "suspend" && o && (
        <Confirm title={`Suspend ${o.name}?`} body="Members can't open it and its SDK keys are refused until you lift the suspension. Nothing is deleted."
          reason action="Suspend" onClose={() => setConfirm(null)}
          onConfirm={async (v) => { await api("POST", `orgs/${id}/suspend`, { suspended: true, reason: v.reason }); changed(); }} />
      )}
      {confirm === "delete" && o && (
        <Confirm title={`Delete ${o.name}?`} body="It closes at once for everyone, and all of its data is removed a couple of minutes later. This can't be undone."
          typed={o.slug} code danger action="Delete organization" onClose={() => setConfirm(null)}
          onConfirm={async (v) => { await api("POST", `orgs/${id}/delete`, { confirm: v.typed, code: v.code }); onChanged(); onClose(); }} />
      )}
    </Dialog>
  );
}

function PlanPicker({ org, plans, onClose, onSaved }: { org: Org; plans: Plan[]; onClose: () => void; onSaved: () => void }) {
  const api = useApi();
  const choices = plans.filter((p) => p.assignable);
  const [plan, setPlan] = useState(choices.some((p) => p.id === org.plan) ? org.plan : "");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const save = async (e: React.FormEvent) => {
    e.preventDefault();
    setBusy(true);
    try { await api("POST", `orgs/${org.id}/plan`, { plan }); onSaved(); onClose(); } catch (err) { setError((err as Error).message); setBusy(false); }
  };
  return (
    <Dialog title={`Plan for ${org.name}`} onClose={onClose} onSubmit={save}>
      <div className="sa-options">
        {choices.map((p) => (
          <label key={p.id} className={plan === p.id ? "on" : ""}>
            <input type="radio" name="plan" checked={plan === p.id} onChange={() => setPlan(p.id)} />
            <span><strong>{p.label}</strong><small>{limit(p.quota)}</small>{p.note && <small className="sa-muted">{p.note}</small>}</span>
          </label>
        ))}
      </div>
      <p className="sa-muted">Only error events count. At the limit, new errors pause until the 1st of next month. Create more plans under Plans.</p>
      {error && <p className="sa-error">{error}</p>}
      <div className="sa-actions"><button type="button" className="ghost" onClick={onClose}>Cancel</button><button disabled={busy || !plan || plan === org.plan}>Save</button></div>
    </Dialog>
  );
}

// --- users ----------------------------------------------------------------------------------

function UsersTab() {
  const [q, setQ] = useState("");
  const [filter, setFilter] = useState("");
  const { data: users, error, reload } = useLoad<User[]>(`users${qs({ q, filter })}`);
  const [open, setOpen] = useState<string | null>(null);
  return (
    <>
      <div className="sa-toolbar">
        <input type="search" placeholder="Search by email or name" value={q} onChange={(e) => setQ(e.target.value)} />
        <select value={filter} onChange={(e) => setFilter(e.target.value)} aria-label="Show">
          <option value="">Everyone</option>
          <option value="disabled">Disabled</option>
          <option value="unverified">Email not verified</option>
          <option value="no-org">Not in any organization</option>
        </select>
      </div>
      {error && <p className="sa-error">{error}</p>}
      <div className="sa-card flush">
        <table className="sa-table">
          <thead><tr><th>User</th><th>Status</th><th className="num">Organizations</th><th>Last seen</th><th>Joined</th></tr></thead>
          <tbody>
            {!users && !error && <tr><td colSpan={5} className="sa-muted">Loading…</td></tr>}
            {users?.length === 0 && <tr><td colSpan={5} className="sa-muted">No users found.</td></tr>}
            {users?.map((u) => (
              <tr key={u.id}>
                <td><button className="link" onClick={() => setOpen(u.id)}>{u.name || u.email}</button><div className="sa-muted">{u.email}</div></td>
                <td><Badges u={u} /></td>
                <td className="num">{u.organizations}</td>
                <td>{u.lastSeen ? ago(u.lastSeen) : <span className="sa-muted">—</span>}</td>
                <td>{date(u.createdAt)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {open && <UserDialog id={open} onClose={() => setOpen(null)} onChanged={reload} />}
    </>
  );
}

function Badges({ u }: { u: User }) {
  return (
    <span className="sa-row tight">
      {u.disabledAt && <span className="badge danger">Disabled</span>}
      {!u.emailVerified && <span className="badge warn">Unverified</span>}
      {u.mfaEnabled && <span className="badge">2FA</span>}
      {u.sso && <span className="badge">SSO</span>}
    </span>
  );
}

function UserDialog({ id, onClose, onChanged }: { id: string; onClose: () => void; onChanged: () => void }) {
  const api = useApi();
  const { data: d, error, reload } = useLoad<UserDetail>(`users/${id}`);
  const [note, setNote] = useState("");
  const [err, setErr] = useState("");
  const [confirm, setConfirm] = useState<null | "disable" | "password" | "delete">(null);
  const u = d?.user;
  const changed = () => { reload(); onChanged(); };
  const act = (action: string, done: string) => {
    setErr(""); setNote("");
    api("POST", `users/${id}/action`, { action }).then(() => { setNote(done); changed(); }).catch((e) => setErr(e.message));
  };
  return (
    <Dialog title={u ? u.name || u.email : "User"} wide onClose={onClose}>
      {!d && !error && <p className="sa-muted">Loading…</p>}
      {u && d && (
        <>
          <p className="sa-muted">{u.email} · joined {date(u.createdAt)}{u.lastSeen && <> · last seen {ago(u.lastSeen)}</>}</p>
          <Badges u={u} />
          <div className="sa-row">
            <button className="ghost small" onClick={() => setConfirm("password")}>Set password…</button>
            {!u.emailVerified && <button className="ghost small" onClick={() => act("verify-email", "Email marked as verified.")}>Mark email verified</button>}
            <button className="ghost small" onClick={() => act("logout", "Signed out everywhere.")}>Sign out everywhere</button>
            {u.mfaEnabled && <button className="ghost small" onClick={() => act("reset-2fa", "Two-factor sign-in turned off; they can set it up again.")}>Reset 2FA</button>}
            {u.disabledAt
              ? <button className="ghost small" onClick={() => act("enable", "Account enabled.")}>Enable account</button>
              : <button className="ghost small" onClick={() => setConfirm("disable")}>Disable account</button>}
            <button className="danger small" onClick={() => setConfirm("delete")}>Delete…</button>
          </div>
          {note && <p className="sa-ok">{note}</p>}
          <h3>Organizations ({d.organizations.length})</h3>
          {d.organizations.length === 0 ? <p className="sa-muted">Not in any organization.</p> : (
            <table className="sa-table compact"><tbody>
              {d.organizations.map((o) => <tr key={o.orgId}><td>{o.name} <span className="sa-muted mono">{o.slug}</span></td><td className="num"><span className="badge">{o.role}</span></td></tr>)}
            </tbody></table>
          )}
          <h3>Active sessions ({d.sessions.length})</h3>
          {d.sessions.length === 0 ? <p className="sa-muted">Not signed in anywhere.</p> : (
            <table className="sa-table compact"><tbody>
              {d.sessions.map((s, i) => <tr key={i}><td>{s.userAgent || "Unknown browser"}<div className="sa-muted mono">{s.ip}</div></td><td className="num">{ago(s.lastSeen)}</td></tr>)}
            </tbody></table>
          )}
        </>
      )}
      {(error || err) && <p className="sa-error">{error || err}</p>}
      {confirm === "disable" && u && (
        <Confirm title={`Disable ${u.email}?`} body="They're signed out everywhere, can't sign in, and their API tokens stop working. You can enable the account again."
          action="Disable" onClose={() => setConfirm(null)}
          onConfirm={async () => { await api("POST", `users/${id}/action`, { action: "disable" }); changed(); }} />
      )}
      {confirm === "password" && u && (
        <Confirm title={`Set a new password for ${u.email}`} body="They're signed out everywhere and sign in with this password from now on. Tell them the password yourself."
          newPassword code action="Set password" onClose={() => setConfirm(null)}
          onConfirm={async (v) => { await api("POST", `users/${id}/password`, { password: v.password, code: v.code }); setNote("Password changed."); changed(); }} />
      )}
      {confirm === "delete" && u && (
        <Confirm title={`Delete ${u.email}?`} body="The account is removed for good and they lose access to every organization. Refused while they're the only owner of one."
          code danger action="Delete account" onClose={() => setConfirm(null)}
          onConfirm={async (v) => { await api("POST", `users/${id}/delete`, { code: v.code }); onChanged(); onClose(); }} />
      )}
    </Dialog>
  );
}

// --- plans ----------------------------------------------------------------------------------

function PlansTab() {
  const api = useApi();
  const { data: plans, error, reload } = useLoad<Plan[]>("plans");
  const [editing, setEditing] = useState<Plan | "new" | null>(null);
  const [err, setErr] = useState("");
  const remove = (p: Plan) => {
    if (!confirm(`Delete the plan “${p.label}”?`)) return;
    api("DELETE", `plans/${p.id}`).then(reload).catch((e) => setErr(e.message));
  };
  return (
    <>
      <div className="sa-toolbar">
        <p className="sa-muted grow">Plans you create can be given to any organization. Changing a plan's limit applies to every organization on it at once.</p>
        <button onClick={() => setEditing("new")}>New plan</button>
      </div>
      {(error || err) && <p className="sa-error">{error || err}</p>}
      <div className="sa-card flush">
        <table className="sa-table">
          <thead><tr><th>Plan</th><th>Monthly limit</th><th className="num">Organizations</th><th /></tr></thead>
          <tbody>
            {plans?.map((p) => (
              <tr key={p.id}>
                <td><strong>{p.label}</strong> <span className="sa-muted mono">{p.id}</span> {!p.custom && <span className="badge">Built-in</span>}{p.note && <div className="sa-muted">{p.note}</div>}</td>
                <td>{p.quota === null ? "No limit" : `${p.quota.toLocaleString()} error events`}</td>
                <td className="num">{p.orgs}</td>
                <td className="num">
                  {p.custom && <>
                    <button className="ghost small" onClick={() => setEditing(p)}>Edit</button>{" "}
                    <button className="ghost small" onClick={() => remove(p)} disabled={p.orgs > 0} title={p.orgs ? "Move its organizations to another plan first" : ""}>Delete</button>
                  </>}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {editing && <PlanEditor plan={editing === "new" ? null : editing} onClose={() => setEditing(null)} onSaved={() => { setEditing(null); reload(); }} />}
    </>
  );
}

function PlanEditor({ plan, onClose, onSaved }: { plan: Plan | null; onClose: () => void; onSaved: () => void }) {
  const api = useApi();
  const [label, setLabel] = useState(plan?.label ?? "");
  const [unlimited, setUnlimited] = useState(plan ? plan.quota === null : false);
  const [quota, setQuota] = useState(plan?.quota?.toString() ?? "100000");
  const [note, setNote] = useState(plan?.note ?? "");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const save = async (e: React.FormEvent) => {
    e.preventDefault();
    const n = Number(quota);
    if (!unlimited && (!Number.isInteger(n) || n < 0)) { setError("Enter a whole number of events."); return; }
    setBusy(true);
    const body = { label, quota: unlimited ? null : n, note };
    try {
      if (plan) await api("PUT", `plans/${plan.id}`, body); else await api("POST", "plans", body);
      onSaved();
    } catch (err) { setError((err as Error).message); setBusy(false); }
  };
  return (
    <Dialog title={plan ? `Edit ${plan.label}` : "New plan"} onClose={onClose} onSubmit={save}>
      <label>Name<input required maxLength={60} value={label} onChange={(e) => setLabel(e.target.value)} placeholder="Team" autoFocus /></label>
      <label className="inline"><input type="checkbox" checked={unlimited} onChange={(e) => setUnlimited(e.target.checked)} /> No limit</label>
      {!unlimited && <label>Error events a month<input type="number" min={0} step={1} required value={quota} onChange={(e) => setQuota(e.target.value)} /></label>}
      <label>Description (optional)<input maxLength={200} value={note} onChange={(e) => setNote(e.target.value)} /></label>
      {plan && plan.orgs > 0 && <p className="sa-muted">{plan.orgs} organization(s) are on this plan and get the new limit at once.</p>}
      {error && <p className="sa-error">{error}</p>}
      <div className="sa-actions"><button type="button" className="ghost" onClick={onClose}>Cancel</button><button disabled={busy}>{plan ? "Save" : "Create plan"}</button></div>
    </Dialog>
  );
}

// --- jobs -----------------------------------------------------------------------------------

function JobsTab() {
  const api = useApi();
  const { data: d, error, reload } = useLoad<Jobs>("jobs");
  const [note, setNote] = useState("");
  const [err, setErr] = useState("");
  const act = (path: string, id: number, verb: string) => {
    setNote(""); setErr("");
    api<{ count: number }>("POST", path, { id }).then((r) => { setNote(`${verb} ${r.count} job(s).`); reload(); }).catch((e) => setErr(e.message));
  };
  return (
    <>
      <div className="sa-toolbar">
        <p className="sa-muted grow">Alerts, emails, uptime checks, purges and other background work. A job fails for good after its last retry.</p>
        <button className="ghost" onClick={reload}>Refresh</button>
      </div>
      {(error || err) && <p className="sa-error">{error || err}</p>}
      {note && <p className="sa-ok">{note}</p>}
      {d && (
        <>
          <div className="sa-card flush">
            <table className="sa-table">
              <thead><tr><th>Kind</th><th className="num">Waiting</th><th className="num">Running</th><th className="num">Failed</th><th>Oldest waiting</th></tr></thead>
              <tbody>
                {d.kinds.length === 0 && <tr><td colSpan={5} className="sa-muted">No jobs.</td></tr>}
                {d.kinds.map((k) => (
                  <tr key={k.kind}><td className="mono">{k.kind}</td><td className="num">{k.pending}</td><td className="num">{k.running}</td>
                    <td className={`num${k.failed ? " sa-danger" : ""}`}>{k.failed}</td><td>{k.oldestPending ? ago(k.oldestPending) : "—"}</td></tr>
                ))}
              </tbody>
            </table>
          </div>
          <div className="sa-toolbar">
            <h2 className="grow">Failed jobs</h2>
            {d.failed.length > 0 && <>
              <button className="ghost small" onClick={() => act("jobs/retry", 0, "Retrying")}>Retry all</button>
              <button className="ghost small" onClick={() => confirm("Discard every failed job?") && act("jobs/discard", 0, "Discarded")}>Discard all</button>
            </>}
          </div>
          {d.failed.length === 0 ? <p className="sa-muted">No failed jobs.</p> : (
            <div className="sa-card flush">
              <table className="sa-table">
                <thead><tr><th>Job</th><th>Error</th><th>Created</th><th /></tr></thead>
                <tbody>
                  {d.failed.map((j) => (
                    <tr key={j.id}>
                      <td><span className="mono">{j.kind}</span><div className="sa-muted">#{j.id} · {j.attempts} attempts</div></td>
                      <td className="mono sa-err-text">{j.lastError || "—"}</td>
                      <td>{ago(j.createdAt)}</td>
                      <td className="num">
                        <button className="ghost small" onClick={() => act("jobs/retry", j.id, "Retrying")}>Retry</button>{" "}
                        <button className="ghost small" onClick={() => act("jobs/discard", j.id, "Discarded")}>Discard</button>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </>
      )}
    </>
  );
}

// --- audit log ------------------------------------------------------------------------------

function AuditTab() {
  const api = useApi();
  const [q, setQ] = useState("");
  const [action, setAction] = useState("");
  const { data, error } = useLoad<AuditRow[]>(`audit${qs({ q, action })}`);
  const [extra, setExtra] = useState<AuditRow[]>([]);
  const [done, setDone] = useState(false);
  useEffect(() => { setExtra([]); setDone(false); }, [data]);
  const rows = [...(data ?? []), ...extra];
  const more = async () => {
    const last = rows[rows.length - 1];
    const r = await api<AuditRow[]>("GET", `audit${qs({ q, action, before: String(last.id) })}`);
    setExtra([...extra, ...r]);
    if (r.length < 200) setDone(true);
  };
  return (
    <>
      <div className="sa-toolbar">
        <input type="search" placeholder="Email, organization, target or IP" value={q} onChange={(e) => setQ(e.target.value)} />
        <select value={action} onChange={(e) => setAction(e.target.value)} aria-label="Action">
          <option value="">Every action</option>
          <option value="superadmin.">Admin panel changes</option>
          <option value="login">Sign-ins</option>
          <option value="org.">Organizations</option>
          <option value="member">Members</option>
          <option value="user.">Accounts</option>
          <option value="token">API tokens</option>
        </select>
      </div>
      {error && <p className="sa-error">{error}</p>}
      <div className="sa-card flush">
        <table className="sa-table">
          <thead><tr><th>When</th><th>Action</th><th>Who</th><th>Target</th><th>Organization</th><th>IP</th></tr></thead>
          <tbody>
            {!data && !error && <tr><td colSpan={6} className="sa-muted">Loading…</td></tr>}
            {data && rows.length === 0 && <tr><td colSpan={6} className="sa-muted">Nothing found.</td></tr>}
            {rows.map((a) => (
              <tr key={a.id}>
                <td title={new Date(a.createdAt).toLocaleString()}>{ago(a.createdAt)}</td>
                <td className="mono">{a.action}</td><td>{a.actor ?? "—"}</td><td>{a.target}</td>
                <td className="mono">{a.organization ?? ""}</td><td className="mono">{a.ip}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {data && data.length === 200 && !done && <button className="ghost" onClick={more}>Load more</button>}
    </>
  );
}

// --- dialogs --------------------------------------------------------------------------------

function Dialog({ title, wide, onClose, onSubmit, children }: {
  title: string; wide?: boolean; onClose: () => void; onSubmit?: (e: React.FormEvent) => void; children: React.ReactNode;
}) {
  useEffect(() => {
    const k = (e: KeyboardEvent) => { if (e.key === "Escape") onClose(); };
    addEventListener("keydown", k);
    return () => removeEventListener("keydown", k);
  }, [onClose]);
  const inner = <><div className="sa-row"><h2 className="grow">{title}</h2><button type="button" className="ghost small" onClick={onClose} aria-label="Close">✕</button></div>{children}</>;
  const cls = `sa-dialog sa-card${wide ? " wide" : ""}`;
  return (
    <div className="sa-backdrop" onMouseDown={(e) => { if (e.target === e.currentTarget) onClose(); }}>
      {onSubmit ? <form className={cls} role="dialog" aria-modal="true" aria-label={title} onSubmit={onSubmit}>{inner}</form>
        : <div className={cls} role="dialog" aria-modal="true" aria-label={title}>{inner}</div>}
    </div>
  );
}

type Values = { typed: string; code: string; reason: string; password: string };

function Confirm({ title, body, action, danger, typed, code, reason, newPassword, onClose, onConfirm }: {
  title: string; body: string; action: string; danger?: boolean; typed?: string; code?: boolean; reason?: boolean; newPassword?: boolean;
  onClose: () => void; onConfirm: (v: Values) => Promise<void>;
}) {
  const [v, setV] = useState<Values>({ typed: "", code: "", reason: "", password: "" });
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    e.stopPropagation();
    setBusy(true);
    setError("");
    try { await onConfirm(v); onClose(); } catch (err) { setError((err as Error).message); setBusy(false); }
  };
  return (
    <Dialog title={title} onClose={onClose} onSubmit={submit}>
      <p className="sa-muted">{body}</p>
      {reason && <label>Reason (only admins see it)<input maxLength={500} value={v.reason} onChange={(e) => setV({ ...v, reason: e.target.value })} /></label>}
      {newPassword && <label>New password (10 characters or more)<input type="text" required minLength={10} maxLength={256} autoComplete="off" value={v.password} onChange={(e) => setV({ ...v, password: e.target.value })} /></label>}
      {typed && <label>Type <span className="mono">{typed}</span> to confirm<input required autoComplete="off" value={v.typed} onChange={(e) => setV({ ...v, typed: e.target.value })} /></label>}
      {code && <label>Code from your authenticator app<input required inputMode="numeric" autoComplete="one-time-code" value={v.code} onChange={(e) => setV({ ...v, code: e.target.value })} /></label>}
      {error && <p className="sa-error">{error}</p>}
      <div className="sa-actions">
        <button type="button" className="ghost" onClick={onClose}>Cancel</button>
        <button className={danger ? "danger" : ""} disabled={busy || (!!typed && v.typed !== typed)}>{busy ? "Working…" : action}</button>
      </div>
    </Dialog>
  );
}
