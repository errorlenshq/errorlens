import { useEffect, useState } from "react";
import { api, Dashboard, ExploreQuery, ExploreResult, MetricName, Widget } from "../api";
import { base, linkProps, navigate } from "../router";
import { Empty, formatCount, LineChart, TimeAgo } from "../ui";

/** What Explore can ask for, per dataset: aggregates and fields (tags as tag:name). */
export const DATASETS: Record<string, { label: string; aggregates: [string, string][]; fields: string[]; tags: boolean }> = {
  errors: { label: "Errors", aggregates: [["count", "Events"], ["users", "Users affected"], ["issues", "Issues"]],
    fields: ["project", "level", "release", "environment", "platform", "title", "issue"], tags: true },
  transactions: { label: "Transactions", aggregates: [["count", "Count"], ["avg", "Average duration"], ["p50", "p50 duration"], ["p75", "p75 duration"],
    ["p95", "p95 duration"], ["p99", "p99 duration"], ["max", "Max duration"], ["failure_rate", "Failure rate %"]],
    fields: ["project", "transaction", "op", "status", "release", "environment"], tags: true },
  spans: { label: "Spans (queries, HTTP, caches, queues, AI)", aggregates: [["count", "Count"], ["avg", "Average duration"], ["total_time", "Total time"], ["errors", "Errors"]],
    fields: ["project", "module", "group", "system", "transaction"], tags: false },
  logs: { label: "Logs", aggregates: [["count", "Count"]], fields: ["project", "severity", "release", "environment", "body"], tags: true },
};
const PERIODS = ["1h", "24h", "7d", "14d", "30d", "90d"];
const DURATION_AGGS = new Set(["avg", "p50", "p75", "p95", "p99", "max", "total_time"]);

function fmtValue(q: ExploreQuery, v: number): string {
  if (q.dataset !== "errors" && q.dataset !== "logs" && DURATION_AGGS.has(q.aggregate)) return v >= 1000 ? `${(v / 1000).toFixed(2)}s` : `${v.toFixed(v < 10 ? 1 : 0)}ms`;
  if (q.aggregate === "failure_rate") return `${v.toFixed(1)}%`;
  return formatCount(Math.round(v));
}

/** Turns a result's points into one line per group over all buckets. */
function lines(res: ExploreResult): { name: string; values: number[] }[] {
  const times = [...new Set(res.series.map((p) => p.t))].sort();
  const groups = [...new Set(res.series.map((p) => p.group))];
  const at = new Map(res.series.map((p) => [p.t + "\u0000" + p.group, p.value]));
  return groups.map((g) => ({ name: g || "All", values: times.map((t) => at.get(t + "\u0000" + g) ?? 0) }));
}

function ExploreChart({ q, res, display }: { q: ExploreQuery; res: ExploreResult; display: Widget["display"] }) {
  const fmt = (v: number) => fmtValue(q, v);
  if (display === "number") return <div className="big-number">{fmt(res.total)}</div>;
  if (display === "table" || display === "bar") {
    const max = Math.max(1, ...res.table.map((r) => r.value));
    return res.table.length === 0 ? <p className="muted small">No data in this period.</p> : (
      <table className="kv explore-table">
        <tbody>
          {res.table.slice(0, display === "bar" ? 10 : 100).map((r) => (
            <tr key={r.group}>
              <td className="mono small ellipsis">{r.group || <span className="muted">(empty)</span>}</td>
              <td className="num-col">
                {display === "bar" && <span className="hbar"><span style={{ width: `${(100 * r.value) / max}%` }} /></span>}
                {fmt(r.value)}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    );
  }
  const ls = lines(res);
  return (
    <>
      <LineChart label="Explore chart" format={fmt} series={ls} />
      {ls.length > 1 && (
        <div className="legend small">
          {ls.map((l, i) => <span key={l.name}><span className={`swatch series-${i % 10}`} />{l.name}</span>)}
        </div>
      )}
    </>
  );
}

function QueryBuilder({ q, onChange }: { q: ExploreQuery; onChange: (q: ExploreQuery) => void }) {
  const ds = DATASETS[q.dataset]!;
  const [tag, setTag] = useState("");
  const set = (p: Partial<ExploreQuery>) => onChange({ ...q, ...p });
  return (
    <div className="explore-builder">
      <label>Data
        <select value={q.dataset} onChange={(e) => onChange({ dataset: e.target.value, aggregate: "count", groupBy: "", filters: [], period: q.period })}>
          {Object.entries(DATASETS).map(([k, d]) => <option key={k} value={k}>{d.label}</option>)}
        </select>
      </label>
      <label>Show
        <select value={q.aggregate} onChange={(e) => set({ aggregate: e.target.value })}>
          {ds.aggregates.map(([k, l]) => <option key={k} value={k}>{l}</option>)}
        </select>
      </label>
      <label>Group by
        <select value={q.groupBy.startsWith("tag:") ? "tag:" : q.groupBy} onChange={(e) => set({ groupBy: e.target.value === "tag:" ? `tag:${tag || "environment"}` : e.target.value })}>
          <option value="">Nothing</option>
          {ds.fields.map((f) => <option key={f} value={f}>{f}</option>)}
          {ds.tags && <option value="tag:">a tag…</option>}
        </select>
      </label>
      {q.groupBy.startsWith("tag:") && (
        <label>Tag
          <input className="mono" value={q.groupBy.slice(4)} onChange={(e) => { setTag(e.target.value); set({ groupBy: `tag:${e.target.value}` }); }} />
        </label>
      )}
      <label>Period
        <select value={q.period} onChange={(e) => set({ period: e.target.value })}>
          {PERIODS.map((p) => <option key={p} value={p}>Last {p}</option>)}
        </select>
      </label>
      <div className="explore-filters">
        {q.filters.map((f, i) => (
          <span key={i} className="explore-filter">
            <input className="mono" aria-label="Filter field" value={f.field} list="explore-fields"
              onChange={(e) => set({ filters: q.filters.map((x, j) => (j === i ? { ...x, field: e.target.value } : x)) })} />
            <select aria-label="Filter operator" value={f.op} onChange={(e) => set({ filters: q.filters.map((x, j) => (j === i ? { ...x, op: e.target.value as "=" } : x)) })}>
              <option value="=">is</option><option value="!=">is not</option><option value="~">contains</option>
            </select>
            <input aria-label="Filter value" value={f.value} onChange={(e) => set({ filters: q.filters.map((x, j) => (j === i ? { ...x, value: e.target.value } : x)) })} />
            <button className="ghost small" aria-label="Remove filter" onClick={() => set({ filters: q.filters.filter((_, j) => j !== i) })}>✕</button>
          </span>
        ))}
        {q.filters.length < 10 && <button className="ghost small" onClick={() => set({ filters: [...q.filters, { field: ds.fields[0]!, op: "=", value: "" }] })}>+ Filter</button>}
        <datalist id="explore-fields">{ds.fields.map((f) => <option key={f} value={f} />)}{ds.tags && <option value="tag:" />}</datalist>
      </div>
    </div>
  );
}

const DEFAULT_QUERY: ExploreQuery = { dataset: "errors", aggregate: "count", groupBy: "", filters: [], period: "24h" };

function useExplore(org: string, q: ExploreQuery | null): { res: ExploreResult | null; error: string } {
  const [res, setRes] = useState<ExploreResult | null>(null);
  const [error, setError] = useState("");
  const key = JSON.stringify(q);
  useEffect(() => {
    if (!q) return;
    let live = true;
    setRes(null); setError("");
    const t = setTimeout(() => {
      api.explore(org, { ...q, filters: q.filters.filter((f) => f.field && f.value) })
        .then((r) => live && setRes(r)).catch((e) => live && setError(e.message));
    }, 250);
    return () => { live = false; clearTimeout(t); };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [org, key]);
  return { res, error };
}

/** Explore: build a query, see it charted, add it to a dashboard. */
export function ExplorePage({ org, search, canEdit }: { org: string; search: string; canEdit: boolean }) {
  const initial = (() => {
    try { const q = new URLSearchParams(search).get("q"); return q ? { ...DEFAULT_QUERY, ...JSON.parse(q) } as ExploreQuery : DEFAULT_QUERY; } catch { return DEFAULT_QUERY; }
  })();
  const [q, setQ] = useState<ExploreQuery>(initial);
  const [display, setDisplay] = useState<Widget["display"]>("line");
  const { res, error } = useExplore(org, q);
  const [dashboards, setDashboards] = useState<Dashboard[]>([]);
  const [target, setTarget] = useState("");
  const [msg, setMsg] = useState("");
  useEffect(() => { api.dashboards(org).then(setDashboards).catch(() => {}); }, [org]);
  useEffect(() => { history.replaceState(null, "", `${location.pathname}?q=${encodeURIComponent(JSON.stringify(q))}`); }, [q]);

  const add = async () => {
    setMsg("");
    const ds = DATASETS[q.dataset]!;
    const title = `${ds.aggregates.find(([k]) => k === q.aggregate)?.[1] ?? q.aggregate} of ${ds.label.split(" ")[0]!.toLowerCase()}${q.groupBy ? ` by ${q.groupBy}` : ""}`;
    const w: Widget = { title, display, source: "explore", query: q, width: 1 };
    try {
      if (target === "") {
        const name = prompt("Name of the new dashboard", "My dashboard");
        if (!name) return;
        const d = await api.saveDashboard(org, { title: name, widgets: [w] });
        navigate(`${base(org)}/dashboards/${d.id}`);
        return;
      }
      const d = await api.dashboard(org, target);
      await api.saveDashboard(org, { title: d.title, widgets: [...d.widgets, w] }, d.id);
      setMsg(`Added to ${d.title}.`);
    } catch (e) { setMsg((e as Error).message); }
  };

  return (
    <>
      <p><a className="link" {...linkProps(`${base(org)}/dashboards`)}>← Dashboards</a></p>
      <div className="page-head"><h1>Explore</h1></div>
      <div className="card"><QueryBuilder q={q} onChange={setQ} /></div>
      <div className="card">
        <div className="filters">
          <div className="segmented">
            {(["line", "bar", "table", "number"] as const).map((d) => <button key={d} className={display === d ? "on" : ""} onClick={() => setDisplay(d)}>{d}</button>)}
          </div>
          {res && <span className="muted small">Total {fmtValue(q, res.total)} · per {res.interval}</span>}
          <span className="spacer" />
          {canEdit && (
            <>
              <select aria-label="Dashboard" value={target} onChange={(e) => setTarget(e.target.value)}>
                <option value="">New dashboard…</option>
                {dashboards.map((d) => <option key={d.id} value={d.id}>{d.title}</option>)}
              </select>
              <button className="small" onClick={add}>Add to dashboard</button>
            </>
          )}
        </div>
        {msg && <p className="ok-text small">{msg}</p>}
        {error ? <p className="error">{error}</p> : !res ? <p className="muted">Loading…</p> : <ExploreChart q={q} res={res} display={display} />}
      </div>
      {res && display !== "table" && res.table.length > 1 && (
        <div className="card"><ExploreChart q={q} res={res} display="table" /></div>
      )}
    </>
  );
}

function MetricWidgetBody({ org, w }: { org: string; w: Widget }) {
  const m = w.metric!;
  const [data, setData] = useState<{ lines: { name: string; values: (number | null)[] }[]; total: number | null } | null>(null);
  const [error, setError] = useState("");
  useEffect(() => {
    api.metricQuery(org, { name: m.name, agg: m.agg || undefined, groupBy: m.groupBy || undefined, project: m.project || undefined, period: m.period || undefined })
      .then((r) => setData({ lines: r.series.map((s) => ({ name: s.group || "All", values: s.points.map((p) => p.value) })), total: r.series[0]?.value ?? null }))
      .catch((e) => setError(e.message));
  }, [org, m.name, m.agg, m.groupBy, m.project, m.period]);
  if (error) return <p className="error small">{error}</p>;
  if (!data) return <p className="muted small">Loading…</p>;
  const fmt = (v: number) => formatCount(Math.round(v * 100) / 100);
  if (w.display === "number") return <div className="big-number">{data.total === null ? "—" : fmt(data.total)}</div>;
  return <LineChart label={w.title} format={fmt} series={data.lines} />;
}

function WidgetCard({ org, w, onRemove, onMove }: { org: string; w: Widget; onRemove?: () => void; onMove?: (d: -1 | 1) => void }) {
  const { res, error } = useExplore(org, w.source === "explore" ? w.query! : null);
  const exploreLink = w.query ? `${base(org)}/dashboards/explore?q=${encodeURIComponent(JSON.stringify(w.query))}` : `${base(org)}/metrics`;
  return (
    <div className={`card widget${w.width === 2 ? " wide" : ""}`}>
      <div className="widget-head">
        <h2 className="ellipsis">{w.title || "Untitled"}</h2>
        <span className="widget-actions">
          <a className="link small" {...linkProps(exploreLink)}>Open</a>
          {onMove && <><button className="link-btn small" aria-label="Move left" onClick={() => onMove(-1)}>←</button><button className="link-btn small" aria-label="Move right" onClick={() => onMove(1)}>→</button></>}
          {onRemove && <button className="link-btn small" onClick={onRemove}>Remove</button>}
        </span>
      </div>
      {w.source === "metric" ? <MetricWidgetBody org={org} w={w} /> :
        error ? <p className="error small">{error}</p> : !res ? <p className="muted small">Loading…</p> : <ExploreChart q={w.query!} res={res} display={w.display} />}
    </div>
  );
}

function AddMetricWidget({ org, onAdd }: { org: string; onAdd: (w: Widget) => void }) {
  const [names, setNames] = useState<MetricName[]>([]);
  const [name, setName] = useState("");
  const [agg, setAgg] = useState("sum");
  useEffect(() => { api.metrics(org).then(setNames).catch(() => {}); }, [org]);
  if (names.length === 0) return null;
  return (
    <span className="row">
      <select aria-label="Metric" value={name} onChange={(e) => setName(e.target.value)}>
        <option value="">Add a metric…</option>
        {[...new Set(names.map((n) => n.name))].map((n) => <option key={n} value={n}>{n}</option>)}
      </select>
      <select aria-label="Aggregate" value={agg} onChange={(e) => setAgg(e.target.value)}>
        {["sum", "count", "avg", "min", "max", "last", "p50", "p95", "p99"].map((a) => <option key={a} value={a}>{a}</option>)}
      </select>
      <button className="ghost small" disabled={!name} onClick={() => { onAdd({ title: `${agg} of ${name}`, display: "line", source: "metric", metric: { name, agg }, width: 1 }); setName(""); }}>Add</button>
    </span>
  );
}

export function DashboardPage({ org, id, canEdit }: { org: string; id: string; canEdit: boolean }) {
  const [d, setD] = useState<Dashboard | null>(null);
  const [error, setError] = useState("");
  const [editing, setEditing] = useState(false);
  useEffect(() => { api.dashboard(org, id).then(setD).catch((e) => setError(e.message)); }, [org, id]);
  if (error && !d) return <p className="error">{error}</p>;
  if (!d) return <p className="muted">Loading…</p>;
  const save = async (next: Dashboard) => {
    setD(next);
    try { setD(await api.saveDashboard(org, { title: next.title, widgets: next.widgets }, next.id)); setError(""); } catch (e) { setError((e as Error).message); }
  };
  const move = (i: number, dir: -1 | 1) => {
    const ws = [...d.widgets];
    const j = i + dir;
    if (j < 0 || j >= ws.length) return;
    [ws[i], ws[j]] = [ws[j]!, ws[i]!];
    save({ ...d, widgets: ws });
  };
  return (
    <>
      <p><a className="link" {...linkProps(`${base(org)}/dashboards`)}>← Dashboards</a></p>
      <div className="page-head">
        <h1>{d.title}</h1>
        {canEdit && (
          <div className="row">
            {editing && <AddMetricWidget org={org} onAdd={(w) => save({ ...d, widgets: [...d.widgets, w] })} />}
            {editing && <button className="ghost small" onClick={() => { const t = prompt("Dashboard name", d.title); if (t) save({ ...d, title: t }); }}>Rename</button>}
            <a className="button ghost small" {...linkProps(`${base(org)}/dashboards/explore`)}>Add from Explore</a>
            <button className="small" onClick={() => setEditing(!editing)}>{editing ? "Done" : "Edit"}</button>
          </div>
        )}
      </div>
      {error && <p className="error">{error}</p>}
      {d.widgets.length === 0 ? <Empty title="No widgets yet">Build a query in Explore and add it here.</Empty> : (
        <div className="widget-grid">
          {d.widgets.map((w, i) => (
            <WidgetCard key={i + JSON.stringify(w)} org={org} w={w}
              onMove={editing ? (dir) => move(i, dir) : undefined}
              onRemove={editing ? () => save({ ...d, widgets: d.widgets.filter((_, j) => j !== i) }) : undefined} />
          ))}
        </div>
      )}
    </>
  );
}

export function DashboardsPage({ org, canEdit }: { org: string; canEdit: boolean }) {
  const [list, setList] = useState<Dashboard[] | null>(null);
  const [error, setError] = useState("");
  const load = () => api.dashboards(org).then(setList).catch((e) => setError(e.message));
  useEffect(() => { load(); }, [org]); // eslint-disable-line react-hooks/exhaustive-deps
  const create = async () => {
    const title = prompt("Name of the new dashboard", "My dashboard");
    if (!title) return;
    try { const d = await api.saveDashboard(org, { title, widgets: STARTER }); navigate(`${base(org)}/dashboards/${d.id}`); } catch (e) { setError((e as Error).message); }
  };
  return (
    <>
      <div className="page-head">
        <h1>Dashboards</h1>
        <div className="row">
          <a className="button ghost" {...linkProps(`${base(org)}/dashboards/explore`)}>Explore</a>
          {canEdit && <button onClick={create}>New dashboard</button>}
        </div>
      </div>
      <p className="muted">Charts of errors, transactions, spans, logs and metrics, shared with everyone in the organization. Build queries in Explore.</p>
      {error && <p className="error">{error}</p>}
      {list === null ? <p className="muted">Loading…</p> : list.length === 0 ? <Empty title="No dashboards yet">Create one: it starts with a few useful charts you can change.</Empty> : (
        <div className="card flush">
          <table className="kv">
            <thead><tr><th>Dashboard</th><th>Widgets</th><th>Updated</th>{canEdit && <th />}</tr></thead>
            <tbody>
              {list.map((d) => (
                <tr key={d.id}>
                  <td><a className="link" {...linkProps(`${base(org)}/dashboards/${d.id}`)}>{d.title}</a></td>
                  <td>{d.widgets.length}</td>
                  <td className="small"><TimeAgo iso={d.updatedAt} /></td>
                  {canEdit && <td><button className="link-btn small muted" onClick={async () => {
                    if (!confirm(`Delete the dashboard ${d.title}?`)) return;
                    try { await api.deleteDashboard(org, d.id); load(); } catch (e) { setError((e as Error).message); }
                  }}>Delete</button></td>}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </>
  );
}

const STARTER: Widget[] = [
  { title: "Errors by project", display: "line", source: "explore", width: 2, query: { dataset: "errors", aggregate: "count", groupBy: "project", filters: [], period: "7d" } },
  { title: "Users affected", display: "number", source: "explore", width: 1, query: { dataset: "errors", aggregate: "users", groupBy: "", filters: [], period: "24h" } },
  { title: "Top errors", display: "bar", source: "explore", width: 1, query: { dataset: "errors", aggregate: "count", groupBy: "title", filters: [], period: "24h" } },
  { title: "p95 by transaction", display: "table", source: "explore", width: 1, query: { dataset: "transactions", aggregate: "p95", groupBy: "transaction", filters: [], period: "24h" } },
  { title: "Failure rate", display: "line", source: "explore", width: 1, query: { dataset: "transactions", aggregate: "failure_rate", groupBy: "", filters: [], period: "7d" } },
];
