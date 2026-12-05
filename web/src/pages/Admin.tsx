import { useCallback, useEffect, useState } from "react";
import {
  AdminAuditEntry, AdminJobs, AdminOrg, AdminOrgDetail, AdminOverview, AdminPlan, AdminUser, AdminUserDetail, PlanInput, api,
} from "../api";
import { goToOrg } from "../router";
import { Bars, formatCount, timeAgo } from "../ui";

const capitalize = (s: string) => s.charAt(0).toUpperCase() + s.slice(1).replace(/-/g, " ");
const fullDate = (iso: string) => new Date(iso).toLocaleDateString(undefined, { year: "numeric", month: "short", day: "numeric" });
const bytes = (n: number) => {
  const u = ["B", "KB", "MB", "GB", "TB"];
  let i = 0;
  while (n >= 1024 && i < u.length - 1) { n /= 1024; i++; }
  return `${n >= 10 || i === 0 ? Math.round(n) : n.toFixed(1)} ${u[i]}`;
};
const limit = (q: number | null) => (q === null ? "No limit" : `${q.toLocaleString()} error events a month`);

const tabs = [
  ["overview", "Overview"], ["organizations", "Organizations"], ["users", "Users"], ["plans", "Plans"],
  ["jobs", "Background jobs"], ["audit", "Audit log"], ["email", "Email"],
] as const;
type Tab = (typeof tabs)[number][0];

export function AdminPage({ me }: { me: string }) {
  const initial = (location.hash.slice(1) as Tab) || "overview";
  const [tab, setTab] = useState<Tab>(tabs.some(([t]) => t === initial) ? initial : "overview");
  const choose = (t: Tab) => { setTab(t); history.replaceState(null, "", `#${t}`); };
  return (
    <>
      <div className="page-head"><h1>Instance admin</h1></div>
      <p className="muted admin-intro">
        Everything on this server: organizations, accounts, plans and background work. Only instance administrators
        can see this page, and every change here is written to the audit log.
      </p>
      <div className="segmented admin-tabs" role="tablist">
        {tabs.map(([t, label]) => (
          <button key={t} role="tab" aria-selected={tab === t} className={tab === t ? "on" : ""} onClick={() => choose(t)}>{label}</button>
        ))}
      </div>
      {tab === "overview" && <OverviewTab />}
      {tab === "organizations" && <OrgsTab />}
      {tab === "users" && <UsersTab me={me} />}
      {tab === "plans" && <PlansTab />}
      {tab === "jobs" && <JobsTab />}
      {tab === "audit" && <AuditTab />}
      {tab === "email" && <EmailCard />}
    </>
  );
}

// --- overview ------------------------------------------------------------------------------

function OverviewTab() {
  const [data, setData] = useState<AdminOverview | null>(null);
  const [error, setError] = useState("");
  useEffect(() => { api.adminOverview().then(setData).catch((e) => setError(e.message)); }, []);
  if (error) return <p className="error">{error}</p>;
  if (!data) return <p className="muted">Loading…</p>;
  const c = data.counts;
  const sv = data.server;
  const stat = (label: string, value: number, sub?: string) => (
    <div className="stat"><span className="muted">{label}</span><strong>{formatCount(value)}</strong>{sub && <span className="muted small">{sub}</span>}</div>
  );
  return (
    <>
      <div className="admin-stats">
        {stat("Organizations", c.organizations, [c.suspendedOrganizations && `${c.suspendedOrganizations} suspended`, c.deletingOrganizations && `${c.deletingOrganizations} being deleted`].filter(Boolean).join(" · "))}
        {stat("Users", c.users, `${c.newUsers7d} new this week${c.disabledUsers ? ` · ${c.disabledUsers} disabled` : ""}`)}
        {stat("Projects", c.projects)}
        {stat("Signed in today", c.activeSessions, "active sessions")}
        {stat("Error events today", c.eventsToday)}
        {stat("Error events this month", c.eventsThisMonth, c.droppedThisMonth ? `${formatCount(c.droppedThisMonth)} dropped` : undefined)}
        {stat("Jobs waiting", c.jobsPending, `${c.jobsRunning} running`)}
        <div className="stat">
          <span className="muted">Failed jobs</span>
          <strong className={c.jobsFailed ? "danger-text" : ""}>{formatCount(c.jobsFailed)}</strong>
        </div>
      </div>

      <section className="card">
        <h2>Error events, last 30 days</h2>
        <Bars data={data.days.map((d) => d.accepted)} height={60} label="Error events accepted per day, last 30 days" />
        <div className="row muted small admin-axis"><span>{data.days[0]?.day}</span><span>{data.days[data.days.length - 1]?.day}</span></div>
        {data.days.some((d) => d.dropped > 0) && (
          <>
            <h3 className="small">Dropped (over a limit or rate-limited)</h3>
            <Bars data={data.days.map((d) => d.dropped)} height={30} label="Events dropped per day" />
          </>
        )}
      </section>

      <div className="admin-grid">
        <section className="card">
          <h2>Server</h2>
          <dl className="admin-dl">
            <dt>Version</dt><dd className="mono">{sv.version} {sv.commit && <span className="muted">({sv.commit.slice(0, 7)})</span>}</dd>
            <dt>Address</dt><dd className="mono">{sv.publicUrl}</dd>
            <dt>Mode</dt><dd>{sv.hosted ? "Hosted service" : "Self-hosted"}{sv.tenantDomain && <> · organizations on <span className="mono">*.{sv.tenantDomain}</span></>}</dd>
            <dt>Public sign-up</dt><dd>{onOff(sv.signupEnabled)}</dd>
            <dt>Email</dt><dd>{sv.email ? <>On ({sv.emailProvider})</> : <span className="warn-text">Off</span>}</dd>
            <dt>Billing</dt><dd>{onOff(sv.billing)}</dd>
            <dt>Single sign-on</dt><dd>{sv.sso || "Off"}</dd>
          </dl>
          <p className="muted small">These come from the server's environment settings and change on restart.</p>
        </section>
        <section className="card">
          <h2>Database · {bytes(data.database.bytes)}</h2>
          <table className="admin-orgs compact">
            <tbody>
              {data.database.tables.map((t) => (
                <tr key={t.name}><td className="mono">{t.name}</td><td className="num">{bytes(t.bytes)}</td></tr>
              ))}
            </tbody>
          </table>
        </section>
      </div>
    </>
  );
}

const onOff = (v: boolean) => (v ? "On" : "Off");

// --- organizations -------------------------------------------------------------------------

function OrgsTab() {
  const [orgs, setOrgs] = useState<AdminOrg[] | null>(null);
  const [q, setQ] = useState("");
  const [error, setError] = useState("");
  const [editing, setEditing] = useState<AdminOrg | null>(null);
  const [open, setOpen] = useState<string | null>(null);
  const [catalog, setCatalog] = useState<{ hosted: boolean; plans: AdminPlan[] } | null>(null);
  const load = useCallback(() => { api.adminOrgs(q).then(setOrgs).catch((e) => setError(e.message)); }, [q]);
  useEffect(() => { api.adminPlans().then(setCatalog).catch((e) => setError(e.message)); }, []);
  useEffect(() => { const t = setTimeout(load, 250); return () => clearTimeout(t); }, [load]);
  const planLabel = (id: string) => catalog?.plans.find((p) => p.id === id)?.label ?? capitalize(id);

  return (
    <>
      <div className="row admin-toolbar">
        <input type="search" placeholder="Search by name or slug" aria-label="Search organizations" value={q} onChange={(e) => setQ(e.target.value)} />
      </div>
      {error && <p className="error">{error}</p>}
      <div className="card flush admin-orgs-wrap">
        <table className="admin-orgs">
          <thead>
            <tr>
              <th>Organization</th>
              <th>Plan</th>
              <th title="Error events accepted since the 1st of this month (UTC). Traces and logs don't count.">Error events this month</th>
              <th className="num">Members</th>
              <th className="num">Projects</th>
              <th>Created</th>
              <th aria-label="Actions" />
            </tr>
          </thead>
          <tbody>
            {orgs === null && !error && <tr><td colSpan={7} className="muted">Loading…</td></tr>}
            {orgs?.length === 0 && <tr><td colSpan={7} className="muted">No organizations found.</td></tr>}
            {orgs?.map((o) => {
              const share = o.quota ? Math.min(1, o.usedThisMonth / o.quota) : 0;
              const gone = !!o.deletedAt;
              return (
                <tr key={o.id} className={gone ? "muted" : ""}>
                  <td data-label="Organization">
                    {gone
                      ? <span className="org-name">{o.name}</span>
                      : <button className="link-btn org-name" onClick={() => setOpen(o.id)} title="Details and actions">{o.name}</button>}
                    <span className="muted mono small">{o.slug}</span>
                    {o.suspendedAt && !gone && <span className="badge danger" title={o.suspendedReason}>Suspended</span>}
                    {gone && <span className="badge">Being deleted</span>}
                  </td>
                  <td data-label="Plan">
                    <span className="badge plan-badge">{planLabel(o.plan)}</span>
                    {o.billingStatus && <span className="muted small"> {o.billingStatus}</span>}
                  </td>
                  <td data-label="Error events this month">
                    <div>
                      <strong>{formatCount(o.usedThisMonth)}</strong>
                      <span className="muted"> {o.quota === null ? "· no limit" : `of ${formatCount(o.quota)}`}</span>
                    </div>
                    {o.quota !== null && (
                      <div className={`quota-bar${share >= 1 ? " full" : share >= 0.8 ? " high" : ""}`} title={`${Math.round(share * 100)}% of the monthly quota`}>
                        <span style={{ width: `${Math.max(2, share * 100)}%` }} />
                      </div>
                    )}
                  </td>
                  <td className="num" data-label="Members">{o.members}</td>
                  <td className="num" data-label="Projects">{o.projects}</td>
                  <td data-label="Created"><span title={new Date(o.createdAt).toLocaleString()}>{fullDate(o.createdAt)}</span><div className="muted small">{timeAgo(o.createdAt)}</div></td>
                  <td className="row-actions">
                    {!gone && catalog && <button className="ghost small" onClick={() => setEditing(o)}>Change plan</button>}
                  </td>
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>

      {editing && catalog && (
        <PlanDialog org={editing} plans={catalog.plans} onClose={() => setEditing(null)} onSaved={() => { setEditing(null); load(); }} />
      )}
      {open && (
        <OrgDialog
          id={open}
          planLabel={planLabel}
          onClose={() => setOpen(null)}
          onChanged={load}
          onChangePlan={(o) => { setOpen(null); setEditing(o); }}
        />
      )}
    </>
  );
}

function OrgDialog({ id, planLabel, onClose, onChanged, onChangePlan }: {
  id: string; planLabel: (id: string) => string; onClose: () => void; onChanged: () => void; onChangePlan: (o: AdminOrg) => void;
}) {
  const [d, setD] = useState<AdminOrgDetail | null>(null);
  const [error, setError] = useState("");
  const [confirm, setConfirm] = useState<null | "suspend" | "delete">(null);
  const load = useCallback(() => { api.adminOrg(id).then(setD).catch((e) => setError(e.message)); }, [id]);
  useEffect(load, [load]);
  const o = d?.organization;

  const unsuspend = async () => {
    try { await api.adminSuspendOrg(id, false); load(); onChanged(); } catch (e) { setError((e as Error).message); }
  };

  return (
    <Dialog title={o ? o.name : "Organization"} wide onClose={onClose}>
      {error && <p className="error">{error}</p>}
      {!d && !error && <p className="muted">Loading…</p>}
      {o && d && (
        <>
          <p className="muted small">
            <span className="mono">{o.slug}</span> · {planLabel(o.plan)} ({limit(o.quota)}) · created {fullDate(o.createdAt)}
          </p>
          {o.suspendedAt && (
            <p className="error">Suspended {timeAgo(o.suspendedAt)}{o.suspendedReason && <>: {o.suspendedReason}</>}. Nobody can open it and its SDK keys are refused.</p>
          )}
          <div className="row wrap">
            <button className="small" onClick={() => goToOrg(o.slug)} disabled={!!o.suspendedAt}>Open dashboard</button>
            <button className="ghost small" onClick={() => onChangePlan(o)}>Change plan</button>
            {o.suspendedAt
              ? <button className="ghost small" onClick={unsuspend}>Lift suspension</button>
              : <button className="ghost small" onClick={() => setConfirm("suspend")}>Suspend</button>}
            <button className="danger small" onClick={() => setConfirm("delete")}>Delete…</button>
          </div>

          <h3>Error events, last 30 days</h3>
          <Bars data={d.days.map((x) => x.accepted)} height={40} label="Error events per day" />

          <h3>Members ({d.members.length})</h3>
          <table className="admin-orgs compact">
            <tbody>
              {d.members.map((m) => (
                <tr key={m.userId}>
                  <td>{m.name || m.email} {m.name && <span className="muted small">{m.email}</span>} {m.disabled && <span className="badge danger">Disabled</span>}</td>
                  <td className="num"><span className="badge">{m.role}</span></td>
                </tr>
              ))}
            </tbody>
          </table>

          <h3>Projects ({d.projects.length})</h3>
          {d.projects.length === 0 ? <p className="muted small">No projects.</p> : (
            <table className="admin-orgs compact">
              <tbody>
                {d.projects.map((p) => (
                  <tr key={p.id}><td>{p.name} <span className="muted mono small">{p.slug}</span></td><td className="num muted small">{p.platform}</td></tr>
                ))}
              </tbody>
            </table>
          )}
        </>
      )}
      {confirm === "suspend" && o && (
        <ConfirmDialog
          title={`Suspend ${o.name}?`}
          body="Members can't open it and its SDK keys are refused until you lift the suspension. Nothing is deleted."
          reason
          action="Suspend"
          onClose={() => setConfirm(null)}
          onConfirm={async ({ reason }) => { await api.adminSuspendOrg(id, true, reason); load(); onChanged(); }}
        />
      )}
      {confirm === "delete" && o && (
        <ConfirmDialog
          title={`Delete ${o.name}?`}
          body="It closes at once for everyone, and all of its data is removed a couple of minutes later. This can't be undone."
          typed={o.slug}
          password
          action="Delete organization"
          danger
          onClose={() => setConfirm(null)}
          onConfirm={async ({ typed, password }) => { await api.adminDeleteOrg(id, typed, password); onChanged(); onClose(); }}
        />
      )}
    </Dialog>
  );
}

function PlanDialog({ org, plans, onClose, onSaved }: { org: AdminOrg; plans: AdminPlan[]; onClose: () => void; onSaved: () => void }) {
  const current = plans.find((p) => p.id === org.plan);
  // an org on a plan that can't be chosen here has nothing preselected, so a quick Save never changes its limit by accident
  const [plan, setPlan] = useState(current?.id ?? "");
  const [error, setError] = useState("");
  const [saving, setSaving] = useState(false);

  const save = async (e: React.FormEvent) => {
    e.preventDefault();
    setSaving(true);
    try {
      await api.adminUpdateOrg(org.id, plan);
      onSaved();
    } catch (err) {
      setError((err as Error).message);
      setSaving(false);
    }
  };

  return (
    <Dialog title={`Change plan for ${org.name}`} onClose={onClose} onSubmit={save}>
      {!current && (
        <p className="muted small">
          Currently on “{org.plan}”{org.quota === null ? " with no limit" : ""}, which can't be chosen here. Pick a plan to move it.
        </p>
      )}
      <div className="plan-options" role="radiogroup" aria-label="Plan">
        {plans.map((p) => (
          <label key={p.id} className={`plan-option${plan === p.id ? " selected" : ""}`}>
            <input type="radio" name="plan" value={p.id} checked={plan === p.id} onChange={() => setPlan(p.id)} />
            <span>
              <strong>{p.label}</strong>
              <span className="plan-limit">{limit(p.quota)}</span>
              {p.note && <span className="muted small">{p.note}</span>}
            </span>
          </label>
        ))}
      </div>
      <p className="muted small">
        Only error events count. At the limit, new errors pause until the 1st of next month; performance data and logs keep
        arriving. New plans are made under Plans.
      </p>
      {error && <p className="error">{error}</p>}
      <div className="dialog-actions">
        <button type="button" className="ghost" onClick={onClose}>Cancel</button>
        <button type="submit" disabled={saving || !plan || plan === org.plan}>{saving ? "Saving…" : "Save"}</button>
      </div>
    </Dialog>
  );
}

// --- users ---------------------------------------------------------------------------------

function UsersTab({ me }: { me: string }) {
  const [users, setUsers] = useState<AdminUser[] | null>(null);
  const [q, setQ] = useState("");
  const [filter, setFilter] = useState("");
  const [error, setError] = useState("");
  const [open, setOpen] = useState<string | null>(null);
  const load = useCallback(() => { api.adminUsers(q, filter).then(setUsers).catch((e) => setError(e.message)); }, [q, filter]);
  useEffect(() => { const t = setTimeout(load, 250); return () => clearTimeout(t); }, [load]);

  return (
    <>
      <div className="row admin-toolbar">
        <input type="search" placeholder="Search by email or name" aria-label="Search users" value={q} onChange={(e) => setQ(e.target.value)} />
        <select aria-label="Show" value={filter} onChange={(e) => setFilter(e.target.value)}>
          <option value="">Everyone</option>
          <option value="superusers">Instance administrators</option>
          <option value="disabled">Disabled</option>
          <option value="unverified">Email not verified</option>
        </select>
      </div>
      {error && <p className="error">{error}</p>}
      <div className="card flush admin-orgs-wrap">
        <table className="admin-orgs">
          <thead>
            <tr><th>User</th><th>Status</th><th className="num">Organizations</th><th>Last seen</th><th>Joined</th></tr>
          </thead>
          <tbody>
            {users === null && !error && <tr><td colSpan={5} className="muted">Loading…</td></tr>}
            {users?.length === 0 && <tr><td colSpan={5} className="muted">No users found.</td></tr>}
            {users?.map((u) => (
              <tr key={u.id}>
                <td data-label="User">
                  <button className="link-btn org-name" onClick={() => setOpen(u.id)}>{u.name || u.email}</button>
                  <span className="muted small">{u.email}</span>
                </td>
                <td data-label="Status"><UserBadges u={u} /></td>
                <td className="num" data-label="Organizations">{u.organizations}</td>
                <td data-label="Last seen">{u.lastSeen ? timeAgo(u.lastSeen) : <span className="muted">—</span>}</td>
                <td data-label="Joined">{fullDate(u.createdAt)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {open && <UserDialog id={open} me={me} onClose={() => setOpen(null)} onChanged={load} />}
    </>
  );
}

function UserBadges({ u }: { u: AdminUser }) {
  return (
    <span className="row wrap tight">
      {u.disabledAt && <span className="badge danger">Disabled</span>}
      {u.isSuperuser && <span className="badge plan-badge">Admin</span>}
      {!u.emailVerified && <span className="badge warn">Unverified</span>}
      {u.mfaEnabled && <span className="badge">2FA</span>}
      {u.sso && <span className="badge">SSO</span>}
    </span>
  );
}

function UserDialog({ id, me, onClose, onChanged }: { id: string; me: string; onClose: () => void; onChanged: () => void }) {
  const [d, setD] = useState<AdminUserDetail | null>(null);
  const [error, setError] = useState("");
  const [note, setNote] = useState("");
  const [confirm, setConfirm] = useState<null | "grant" | "delete" | "disable">(null);
  const load = useCallback(() => { api.adminUser(id).then(setD).catch((e) => setError(e.message)); }, [id]);
  useEffect(load, [load]);
  const self = id === me;

  const run = async (fn: () => Promise<unknown>, done: string) => {
    setError(""); setNote("");
    try { await fn(); setNote(done); load(); onChanged(); } catch (e) { setError((e as Error).message); }
  };
  const u = d?.user;

  return (
    <Dialog title={u ? u.name || u.email : "User"} wide onClose={onClose}>
      {!d && !error && <p className="muted">Loading…</p>}
      {u && d && (
        <>
          <p className="muted small">{u.email} · joined {fullDate(u.createdAt)}{u.lastSeen && <> · last seen {timeAgo(u.lastSeen)}</>}</p>
          <UserBadges u={u} />
          {self && <p className="muted small">This is you: you can't disable yourself or remove your own administrator access here.</p>}
          <div className="row wrap">
            {!u.emailVerified && <button className="ghost small" onClick={() => run(() => api.adminUpdateUser(id, { emailVerified: true }), "Email marked as verified.")}>Mark email verified</button>}
            <button className="ghost small" onClick={() => run(() => api.adminLogoutUser(id), "Signed out everywhere.")}>Sign out everywhere</button>
            {u.mfaEnabled && <button className="ghost small" onClick={() => run(() => api.adminResetUser2FA(id), "Two-factor authentication turned off; they set it up again on next sign-in.")}>Reset 2FA</button>}
            {!self && (u.isSuperuser
              ? <button className="ghost small" onClick={() => run(() => api.adminUpdateUser(id, { isSuperuser: false }), "No longer an instance administrator.")}>Remove admin access</button>
              : <button className="ghost small" onClick={() => setConfirm("grant")}>Make instance admin…</button>)}
            {!self && (u.disabledAt
              ? <button className="ghost small" onClick={() => run(() => api.adminUpdateUser(id, { disabled: false }), "Account enabled.")}>Enable account</button>
              : <button className="ghost small" onClick={() => setConfirm("disable")}>Disable account</button>)}
            {!self && <button className="danger small" onClick={() => setConfirm("delete")}>Delete…</button>}
          </div>
          {note && <p className="success">{note}</p>}

          <h3>Organizations ({d.organizations.length})</h3>
          {d.organizations.length === 0 ? <p className="muted small">Not in any organization.</p> : (
            <table className="admin-orgs compact">
              <tbody>
                {d.organizations.map((o) => (
                  <tr key={o.orgId}><td>{o.name} <span className="muted mono small">{o.slug}</span></td><td className="num"><span className="badge">{o.role}</span></td></tr>
                ))}
              </tbody>
            </table>
          )}

          <h3>Active sessions ({d.sessions.length})</h3>
          {d.sessions.length === 0 ? <p className="muted small">Not signed in anywhere.</p> : (
            <table className="admin-orgs compact">
              <tbody>
                {d.sessions.map((s, i) => (
                  <tr key={i}>
                    <td className="small">{s.userAgent || "Unknown browser"}<div className="muted mono">{s.ip}</div></td>
                    <td className="num small">{timeAgo(s.lastSeen)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
        </>
      )}
      {error && <p className="error">{error}</p>}
      {confirm === "disable" && u && (
        <ConfirmDialog
          title={`Disable ${u.email}?`}
          body="They're signed out everywhere, can't sign in, and their API tokens stop working. You can enable the account again later."
          action="Disable"
          onClose={() => setConfirm(null)}
          onConfirm={async () => { await api.adminUpdateUser(id, { disabled: true }); load(); onChanged(); }}
        />
      )}
      {confirm === "grant" && u && (
        <ConfirmDialog
          title={`Make ${u.email} an instance administrator?`}
          body="They'll see and change every organization and account on this server, including this page."
          password
          action="Make admin"
          onClose={() => setConfirm(null)}
          onConfirm={async ({ password }) => { await api.adminUpdateUser(id, { isSuperuser: true, password }); load(); onChanged(); }}
        />
      )}
      {confirm === "delete" && u && (
        <ConfirmDialog
          title={`Delete ${u.email}?`}
          body="The account is removed for good and they lose access to every organization. Refused while they're the only owner of one."
          password
          danger
          action="Delete account"
          onClose={() => setConfirm(null)}
          onConfirm={async ({ password }) => { await api.adminDeleteUser(id, password); onChanged(); onClose(); }}
        />
      )}
    </Dialog>
  );
}

// --- plans ---------------------------------------------------------------------------------

function PlansTab() {
  const [catalog, setCatalog] = useState<{ hosted: boolean; plans: AdminPlan[] } | null>(null);
  const [error, setError] = useState("");
  const [editing, setEditing] = useState<AdminPlan | "new" | null>(null);
  const load = useCallback(() => { api.adminPlans().then(setCatalog).catch((e) => setError(e.message)); }, []);
  useEffect(load, [load]);

  const remove = async (p: AdminPlan) => {
    if (!confirm(`Delete the plan “${p.label}”?`)) return;
    try { await api.adminDeletePlan(p.id); load(); } catch (e) { setError((e as Error).message); }
  };

  return (
    <>
      <div className="row admin-toolbar">
        <p className="muted grow">
          Built-in plans come from the server's settings{catalog?.hosted ? " and billing" : ""}. Plans you create here can be given
          to any organization; changing a plan's limit applies to every organization on it at once.
        </p>
        <button onClick={() => setEditing("new")}>New plan</button>
      </div>
      {error && <p className="error">{error}</p>}
      <div className="card flush admin-orgs-wrap">
        <table className="admin-orgs">
          <thead><tr><th>Plan</th><th>Monthly limit</th><th className="num">Organizations</th><th aria-label="Actions" /></tr></thead>
          <tbody>
            {catalog?.plans.map((p) => (
              <tr key={p.id}>
                <td>
                  <strong>{p.label}</strong> <span className="muted mono small">{p.id}</span>
                  {!p.custom && <span className="badge">Built-in</span>}
                  {p.note && <div className="muted small">{p.note}</div>}
                </td>
                <td>{p.quota === null ? "No limit" : `${p.quota.toLocaleString()} error events`}</td>
                <td className="num">{p.orgs}</td>
                <td className="row-actions">
                  {p.custom && (
                    <>
                      <button className="ghost small" onClick={() => setEditing(p)}>Edit</button>{" "}
                      <button className="ghost small" onClick={() => remove(p)} disabled={p.orgs > 0} title={p.orgs > 0 ? "Move its organizations to another plan first" : ""}>Delete</button>
                    </>
                  )}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {editing && (
        <PlanEditor plan={editing === "new" ? null : editing} onClose={() => setEditing(null)} onSaved={() => { setEditing(null); load(); }} />
      )}
    </>
  );
}

function PlanEditor({ plan, onClose, onSaved }: { plan: AdminPlan | null; onClose: () => void; onSaved: () => void }) {
  const [label, setLabel] = useState(plan?.label ?? "");
  const [unlimited, setUnlimited] = useState(plan ? plan.quota === null : false);
  const [quota, setQuota] = useState(plan?.quota?.toString() ?? "100000");
  const [note, setNote] = useState(plan?.note ?? "");
  const [error, setError] = useState("");
  const [saving, setSaving] = useState(false);

  const save = async (e: React.FormEvent) => {
    e.preventDefault();
    const n = Number(quota);
    if (!unlimited && (!Number.isInteger(n) || n < 0)) { setError("Enter a whole number of events."); return; }
    const body: PlanInput = { label, quota: unlimited ? null : n, note };
    setSaving(true);
    try {
      if (plan) await api.adminUpdatePlan(plan.id, body); else await api.adminCreatePlan(body);
      onSaved();
    } catch (err) {
      setError((err as Error).message);
      setSaving(false);
    }
  };

  return (
    <Dialog title={plan ? `Edit ${plan.label}` : "New plan"} onClose={onClose} onSubmit={save}>
      <label>Name<input required maxLength={60} value={label} onChange={(e) => setLabel(e.target.value)} placeholder="Team" autoFocus /></label>
      <label className="row tight"><input type="checkbox" checked={unlimited} onChange={(e) => setUnlimited(e.target.checked)} /> No limit</label>
      {!unlimited && (
        <label>Error events a month<input type="number" min={0} step={1} required value={quota} onChange={(e) => setQuota(e.target.value)} /></label>
      )}
      <label>Description <span className="muted small">(optional)</span><input maxLength={200} value={note} onChange={(e) => setNote(e.target.value)} placeholder="For agencies, billed yearly" /></label>
      {plan && plan.orgs > 0 && <p className="muted small">{plan.orgs} organization(s) are on this plan and get the new limit at once.</p>}
      {error && <p className="error">{error}</p>}
      <div className="dialog-actions">
        <button type="button" className="ghost" onClick={onClose}>Cancel</button>
        <button type="submit" disabled={saving}>{saving ? "Saving…" : plan ? "Save" : "Create plan"}</button>
      </div>
    </Dialog>
  );
}

// --- jobs ----------------------------------------------------------------------------------

function JobsTab() {
  const [d, setD] = useState<AdminJobs | null>(null);
  const [error, setError] = useState("");
  const [note, setNote] = useState("");
  const load = useCallback(() => { api.adminJobs().then(setD).catch((e) => setError(e.message)); }, []);
  useEffect(load, [load]);
  const act = async (fn: () => Promise<{ count: number }>, verb: string) => {
    setError(""); setNote("");
    try { const r = await fn(); setNote(`${verb} ${r.count} job(s).`); load(); } catch (e) { setError((e as Error).message); }
  };

  return (
    <>
      <div className="row admin-toolbar">
        <p className="muted grow">Alerts, emails, uptime checks, purges and other background work. A job fails for good after its last retry.</p>
        <button className="ghost" onClick={load}>Refresh</button>
      </div>
      {error && <p className="error">{error}</p>}
      {note && <p className="success">{note}</p>}
      {d && (
        <>
          <div className="card flush admin-orgs-wrap">
            <table className="admin-orgs">
              <thead><tr><th>Kind</th><th className="num">Waiting</th><th className="num">Running</th><th className="num">Failed</th><th>Oldest waiting</th></tr></thead>
              <tbody>
                {d.kinds.length === 0 && <tr><td colSpan={5} className="muted">No jobs.</td></tr>}
                {d.kinds.map((k) => (
                  <tr key={k.kind}>
                    <td className="mono">{k.kind}</td>
                    <td className="num">{k.pending}</td>
                    <td className="num">{k.running}</td>
                    <td className={`num${k.failed ? " danger-text" : ""}`}>{k.failed}</td>
                    <td>{k.oldestPending ? timeAgo(k.oldestPending) : "—"}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>

          <div className="row admin-toolbar">
            <h2 className="grow">Failed jobs</h2>
            {d.failed.length > 0 && (
              <>
                <button className="ghost small" onClick={() => act(() => api.adminRetryJobs(), "Retrying")}>Retry all</button>
                <button className="ghost small" onClick={() => confirm("Discard every failed job?") && act(() => api.adminDiscardJobs(), "Discarded")}>Discard all</button>
              </>
            )}
          </div>
          {d.failed.length === 0 ? <p className="muted">No failed jobs.</p> : (
            <div className="card flush admin-orgs-wrap">
              <table className="admin-orgs">
                <thead><tr><th>Job</th><th>Error</th><th>Created</th><th aria-label="Actions" /></tr></thead>
                <tbody>
                  {d.failed.map((j) => (
                    <tr key={j.id}>
                      <td><span className="mono">{j.kind}</span><div className="muted small">#{j.id} · {j.attempts} attempts</div></td>
                      <td className="small mono admin-error">{j.lastError || "—"}</td>
                      <td>{timeAgo(j.createdAt)}</td>
                      <td className="row-actions">
                        <button className="ghost small" onClick={() => act(() => api.adminRetryJobs(j.id), "Retrying")}>Retry</button>{" "}
                        <button className="ghost small" onClick={() => act(() => api.adminDiscardJobs(j.id), "Discarded")}>Discard</button>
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

// --- audit log -----------------------------------------------------------------------------

function AuditTab() {
  const [rows, setRows] = useState<AdminAuditEntry[] | null>(null);
  const [q, setQ] = useState("");
  const [action, setAction] = useState("");
  const [more, setMore] = useState(false);
  const [error, setError] = useState("");
  useEffect(() => {
    const t = setTimeout(() => {
      api.adminAudit(q, action).then((r) => { setRows(r); setMore(r.length === 200); }).catch((e) => setError(e.message));
    }, 250);
    return () => clearTimeout(t);
  }, [q, action]);
  const loadMore = async () => {
    if (!rows?.length) return;
    const r = await api.adminAudit(q, action, rows[rows.length - 1].id);
    setRows([...rows, ...r]);
    setMore(r.length === 200);
  };

  return (
    <>
      <div className="row admin-toolbar">
        <input type="search" placeholder="Email, organization, target or IP" aria-label="Search the audit log" value={q} onChange={(e) => setQ(e.target.value)} />
        <select aria-label="Action" value={action} onChange={(e) => setAction(e.target.value)}>
          <option value="">Every action</option>
          <option value="admin.">Instance admin changes</option>
          <option value="login">Sign-ins</option>
          <option value="org.">Organizations</option>
          <option value="member">Members</option>
          <option value="user.">Accounts</option>
          <option value="token">API tokens</option>
        </select>
      </div>
      {error && <p className="error">{error}</p>}
      <div className="card flush admin-orgs-wrap">
        <table className="admin-orgs">
          <thead><tr><th>When</th><th>Action</th><th>Who</th><th>Target</th><th>Organization</th><th>IP</th></tr></thead>
          <tbody>
            {rows === null && !error && <tr><td colSpan={6} className="muted">Loading…</td></tr>}
            {rows?.length === 0 && <tr><td colSpan={6} className="muted">Nothing found.</td></tr>}
            {rows?.map((a) => (
              <tr key={a.id}>
                <td title={new Date(a.createdAt).toLocaleString()}>{timeAgo(a.createdAt)}</td>
                <td className="mono small">{a.action}</td>
                <td className="small">{a.actor ?? <span className="muted">—</span>}</td>
                <td className="small">{a.target}</td>
                <td className="mono small">{a.organization ?? ""}</td>
                <td className="mono small">{a.ip}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {more && <button className="ghost" onClick={loadMore}>Load more</button>}
    </>
  );
}

// --- email ---------------------------------------------------------------------------------

const providerNames: Record<string, string> = {
  smtp: "SMTP", sendgrid: "SendGrid", resend: "Resend", ses: "Amazon SES", postmark: "Postmark", mailgun: "Mailgun", brevo: "Brevo",
};

// EmailCard shows how this server sends email and sends a test message.
function EmailCard() {
  const [info, setInfo] = useState<{ enabled: boolean; provider: string; from: string } | null>(null);
  const [to, setTo] = useState("");
  const [busy, setBusy] = useState(false);
  const [result, setResult] = useState<{ ok: boolean; text: string } | null>(null);
  useEffect(() => { api.adminEmail().then(setInfo).catch(() => setInfo(null)); }, []);
  if (!info) return null;

  const send = async (e: React.FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setResult(null);
    try {
      const r = await api.adminEmailTest(to);
      setResult({ ok: true, text: `Sent to ${r.to}. Check the inbox and the spam folder.` });
    } catch (err) {
      setResult({ ok: false, text: (err as Error).message });
    } finally {
      setBusy(false);
    }
  };

  return (
    <section className="card admin-email">
      <h2>Email</h2>
      {info.enabled ? (
        <p className="muted">
          Sending with <strong>{providerNames[info.provider] ?? info.provider}</strong> as <span className="mono">{info.from}</span>.
          Invitations, sign-up confirmations, password resets and email alerts use it.
        </p>
      ) : (
        <p className="muted">
          Email is off: invitations show a link to share, and password resets need an administrator. Set
          <span className="mono"> ERRORLENS_EMAIL_PROVIDER</span> (SMTP, SendGrid, Resend, Amazon SES, Postmark, Mailgun or Brevo).
        </p>
      )}
      {info.enabled && (
        <form className="row" onSubmit={send}>
          <input type="email" required aria-label="Send a test email to" placeholder="you@example.com" value={to} onChange={(e) => setTo(e.target.value)} />
          <button disabled={busy}>{busy ? "Sending…" : "Send test email"}</button>
        </form>
      )}
      {result && <p className={result.ok ? "success" : "error"}>{result.text}</p>}
    </section>
  );
}

// --- dialogs -------------------------------------------------------------------------------

function Dialog({ title, wide, onClose, onSubmit, children }: {
  title: string; wide?: boolean; onClose: () => void; onSubmit?: (e: React.FormEvent) => void; children: React.ReactNode;
}) {
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => { if (e.key === "Escape") onClose(); };
    addEventListener("keydown", onKey);
    return () => removeEventListener("keydown", onKey);
  }, [onClose]);
  const inner = (
    <>
      <div className="row"><h2 className="grow">{title}</h2>{!onSubmit && <button type="button" className="ghost small" onClick={onClose} aria-label="Close">✕</button>}</div>
      {children}
    </>
  );
  return (
    <div className="dialog-backdrop" onMouseDown={(e) => { if (e.target === e.currentTarget) onClose(); }}>
      {onSubmit
        ? <form className={`dialog card${wide ? " wide" : ""}`} role="dialog" aria-modal="true" aria-label={title} onSubmit={onSubmit}>{inner}</form>
        : <div className={`dialog card${wide ? " wide" : ""}`} role="dialog" aria-modal="true" aria-label={title}>{inner}</div>}
    </div>
  );
}

type ConfirmValues = { typed: string; password: string; reason: string };

function ConfirmDialog({ title, body, action, danger, typed, password, reason, onClose, onConfirm }: {
  title: string; body: string; action: string; danger?: boolean; typed?: string; password?: boolean; reason?: boolean;
  onClose: () => void; onConfirm: (v: ConfirmValues) => Promise<void>;
}) {
  const [v, setV] = useState<ConfirmValues>({ typed: "", password: "", reason: "" });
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
      <p className="muted">{body}</p>
      {reason && <label>Reason <span className="muted small">(shown to administrators only)</span><input maxLength={500} value={v.reason} onChange={(e) => setV({ ...v, reason: e.target.value })} /></label>}
      {typed && <label>Type <span className="mono">{typed}</span> to confirm<input required value={v.typed} onChange={(e) => setV({ ...v, typed: e.target.value })} autoComplete="off" /></label>}
      {password && (
        <label>Your password <span className="muted small">(not needed if you signed in within the last 15 minutes)</span>
          <input type="password" value={v.password} onChange={(e) => setV({ ...v, password: e.target.value })} autoComplete="current-password" />
        </label>
      )}
      {error && <p className="error">{error}</p>}
      <div className="dialog-actions">
        <button type="button" className="ghost" onClick={onClose}>Cancel</button>
        <button type="submit" className={danger ? "danger" : ""} disabled={busy || (!!typed && v.typed !== typed)}>{busy ? "Working…" : action}</button>
      </div>
    </Dialog>
  );
}
