import { useCallback, useEffect, useState } from "react";
import { api, Monitor, SLO, StatusPage } from "../api";

const fmt = (n: number | null, digits = 2) => n === null ? "—" : n.toFixed(digits);

/** Service level objectives with their error budgets. */
export function SLOsSection({ org, canEdit }: { org: string; canEdit: boolean }) {
  const [list, setList] = useState<SLO[] | null>(null);
  const [projects, setProjects] = useState<string[]>([]);
  const [form, setForm] = useState<Partial<SLO> | null>(null);
  const [error, setError] = useState("");
  const load = useCallback(() => { api.slos(org).then(setList).catch((e) => setError(e.message)); }, [org]);
  useEffect(() => { load(); api.projects(org).then((p) => setProjects(p.map((x) => x.slug))).catch(() => {}); }, [load, org]);
  const save = async () => {
    if (!form) return;
    setError("");
    try { await api.saveSLO(org, form.id ?? null, form); setForm(null); load(); } catch (e) { setError((e as Error).message); }
  };
  return (
    <section className="card">
      <h2>Service level objectives</h2>
      <p className="muted small">How much of your traffic must succeed (availability) or be fast enough (latency), and how much error budget is left in the window. A burn rate above 1 spends the budget faster than the window allows.</p>
      {list && list.length > 0 && (
        <table className="table">
          <thead><tr><th>Objective</th><th>Target</th><th>Current</th><th>Budget left</th><th>Burn 1h / 24h</th><th></th></tr></thead>
          <tbody>
            {list.map((s) => (
              <tr key={s.id}>
                <td><strong>{s.name}</strong><div className="muted small">{s.project}{s.transaction ? ` · ${s.transaction}` : ""} · {s.kind === "latency" ? `≤ ${s.thresholdMs} ms` : "not failed"} · {s.windowDays} days · {s.total.toLocaleString()} transactions</div></td>
                <td>{s.target}%</td>
                <td className={s.sli !== null && s.sli < s.target ? "error" : ""}>{fmt(s.sli)}%</td>
                <td className={s.budgetRemaining !== null && s.budgetRemaining < 0 ? "error" : ""}>{fmt(s.budgetRemaining, 1)}%</td>
                <td>{fmt(s.burnRate1h, 1)} / {fmt(s.burnRate24h, 1)}</td>
                <td>{canEdit && <>
                  <button className="ghost small" onClick={() => setForm(s)}>Edit</button>
                  <button className="ghost small" onClick={() => confirm(`Delete ${s.name}?`) && api.deleteSLO(org, s.id).then(load).catch((e) => setError(e.message))}>Delete</button>
                </>}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      {list && list.length === 0 && <p className="muted small">No objectives yet.</p>}
      {canEdit && !form && <button onClick={() => setForm({ kind: "availability", target: 99.9, windowDays: 30, project: projects[0] })}>New objective</button>}
      {form && (
        <form className="explore-builder" onSubmit={(e) => { e.preventDefault(); save(); }}>
          <label>Name<input required value={form.name ?? ""} onChange={(e) => setForm({ ...form, name: e.target.value })} /></label>
          <label>Project<select value={form.project} onChange={(e) => setForm({ ...form, project: e.target.value })}>{projects.map((p) => <option key={p}>{p}</option>)}</select></label>
          <label>Kind<select value={form.kind} onChange={(e) => setForm({ ...form, kind: e.target.value as SLO["kind"] })}><option value="availability">Availability</option><option value="latency">Latency</option></select></label>
          {form.kind === "latency" && <label>Threshold (ms)<input type="number" min={1} required value={form.thresholdMs || ""} onChange={(e) => setForm({ ...form, thresholdMs: Number(e.target.value) })} /></label>}
          <label>Target %<input type="number" step="0.01" min={1} max={99.999} required value={form.target} onChange={(e) => setForm({ ...form, target: Number(e.target.value) })} /></label>
          <label>Window<select value={form.windowDays} onChange={(e) => setForm({ ...form, windowDays: Number(e.target.value) })}>{[7, 14, 28, 30, 90].map((d) => <option key={d} value={d}>{d} days</option>)}</select></label>
          <label>Transaction<input placeholder="all" value={form.transaction ?? ""} onChange={(e) => setForm({ ...form, transaction: e.target.value })} /></label>
          <button>Save</button> <button type="button" className="ghost" onClick={() => setForm(null)}>Cancel</button>
        </form>
      )}
      {error && <p className="error small">{error}</p>}
    </section>
  );
}

/** Public status pages built from uptime monitors. */
export function StatusPagesSection({ org }: { org: string }) {
  const [pages, setPages] = useState<StatusPage[]>([]);
  const [monitors, setMonitors] = useState<Monitor[]>([]);
  const [form, setForm] = useState<(Omit<StatusPage, "id" | "url"> & { id: string | null }) | null>(null);
  const [error, setError] = useState("");
  const load = useCallback(() => { api.statusPages(org).then(setPages).catch((e) => setError(e.message)); }, [org]);
  useEffect(() => { load(); api.monitors(org).then((m) => setMonitors(m.filter((x) => x.kind === "uptime"))).catch(() => {}); }, [load, org]);
  const save = async () => {
    if (!form) return;
    setError("");
    try { const { id, ...b } = form; await api.saveStatusPage(org, id, b); setForm(null); load(); } catch (e) { setError((e as Error).message); }
  };
  return (
    <section className="card">
      <h2>Status pages</h2>
      <p className="muted small">A public page showing the state and 90-day uptime of chosen uptime monitors. Only their names are shown, never the URLs being checked.</p>
      <ul className="rows">
        {pages.map((p) => (
          <li key={p.id} className="row-item wrap">
            <strong>{p.title}</strong>
            <a className="mono small grow" href={p.url} target="_blank" rel="noreferrer">{p.url}</a>
            {!p.published && <span className="badge">hidden</span>}
            <button className="ghost small" onClick={() => setForm({ id: p.id, slug: p.slug, title: p.title, monitorIds: p.monitorIds, published: p.published })}>Edit</button>
            <button className="ghost small" onClick={() => confirm(`Delete the status page ${p.title}?`) && api.deleteStatusPage(org, p.id).then(load).catch((e) => setError(e.message))}>Delete</button>
          </li>
        ))}
      </ul>
      {!form && <button disabled={monitors.length === 0} onClick={() => setForm({ id: null, slug: org, title: "", monitorIds: [], published: true })}>New status page</button>}
      {monitors.length === 0 && <p className="muted small">Add an uptime monitor first.</p>}
      {form && (
        <form onSubmit={(e) => { e.preventDefault(); save(); }}>
          <label>Title<input required value={form.title} onChange={(e) => setForm({ ...form, title: e.target.value })} /></label>
          <label>Address<span className="muted small"> /status/</span><input required pattern="[a-z0-9][a-z0-9-]{1,47}" value={form.slug} onChange={(e) => setForm({ ...form, slug: e.target.value })} /></label>
          <fieldset><legend>Monitors</legend>
            {monitors.map((m) => (
              <label key={m.id} className="inline"><input type="checkbox" checked={form.monitorIds.includes(m.id)}
                onChange={() => setForm({ ...form, monitorIds: form.monitorIds.includes(m.id) ? form.monitorIds.filter((x) => x !== m.id) : [...form.monitorIds, m.id] })} />{m.name}</label>
            ))}
          </fieldset>
          <label className="inline"><input type="checkbox" checked={form.published} onChange={(e) => setForm({ ...form, published: e.target.checked })} />Published</label>
          <button>Save</button> <button type="button" className="ghost" onClick={() => setForm(null)}>Cancel</button>
        </form>
      )}
      {error && <p className="error small">{error}</p>}
    </section>
  );
}
