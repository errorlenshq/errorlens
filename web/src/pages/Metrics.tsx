import { useEffect, useState } from "react";
import { api, MetricName, MetricResult, Project } from "../api";
import { setQuery } from "../router";
import { Empty, LineChart } from "../ui";

const PERIODS = [["1h", "1 hour"], ["24h", "24 hours"], ["7d", "7 days"], ["30d", "30 days"], ["90d", "90 days"]] as const;
const TYPES: Record<string, string> = { c: "counter", g: "gauge", d: "distribution" };
const AGGS: Record<string, [string, string][]> = {
  c: [["sum", "Sum"], ["count", "Number of updates"]],
  g: [["last", "Last"], ["avg", "Average"], ["min", "Min"], ["max", "Max"]],
  d: [["avg", "Average"], ["p50", "p50"], ["p75", "p75"], ["p90", "p90"], ["p95", "p95"], ["p99", "p99"], ["min", "Min"], ["max", "Max"], ["sum", "Sum"], ["count", "Count"]],
};

export function formatMetric(v: number, unit: string): string {
  const abs = Math.abs(v);
  const num = abs >= 1e9 ? `${(v / 1e9).toFixed(1)}B` : abs >= 1e6 ? `${(v / 1e6).toFixed(1)}M` : abs >= 1e4 ? `${(v / 1e3).toFixed(1)}k`
    : abs >= 100 || Number.isInteger(v) ? v.toFixed(0) : abs >= 1 ? v.toFixed(2) : v.toPrecision(3);
  const short: Record<string, string> = { millisecond: "ms", second: "s", byte: "B", kilobyte: "KB", megabyte: "MB", percent: "%" };
  return unit && unit !== "none" ? `${num} ${short[unit] || unit}` : num;
}

export function MetricsPage({ org, search }: { org: string; search: string }) {
  const p = new URLSearchParams(search);
  const name = p.get("name") || "";
  const period = p.get("period") || "24h";
  const project = p.get("project") || "";
  const groupBy = p.get("groupBy") || "";
  const filter = p.get("filter") || "";
  const [projects, setProjects] = useState<Project[]>([]);
  const [names, setNames] = useState<MetricName[] | null>(null);
  const [data, setData] = useState<MetricResult | null>(null);
  const [error, setError] = useState("");
  const [filterText, setFilterText] = useState(filter);
  const meta = names?.find((m) => m.name === name);
  const aggs = AGGS[meta?.type || "c"];
  const agg = aggs.some(([k]) => k === p.get("agg")) ? p.get("agg")! : aggs[0][0];

  useEffect(() => { api.projects(org).then(setProjects).catch(() => {}); }, [org]);
  useEffect(() => {
    api.metrics(org, project || undefined).then(setNames).catch((e) => setError(e.message));
  }, [org, project]);
  useEffect(() => {
    if (!name) { setData(null); return; }
    let live = true;
    setError("");
    api.metricQuery(org, { name, agg, groupBy: groupBy || undefined, filter: filter || undefined, project: project || undefined, period })
      .then((d) => live && setData(d)).catch((e) => live && setError(e.message));
    return () => { live = false; };
  }, [org, name, agg, groupBy, filter, project, period]);
  useEffect(() => setFilterText(filter), [filter]);

  const unique = names ? [...new Map(names.map((m) => [m.name, m])).values()] : [];
  if (names && unique.length === 0) {
    return (
      <>
        <div className="page-head"><h1>Metrics</h1></div>
        <Empty title="No metrics yet">
          Send counters, gauges and distributions from your code, for example <code>errorlens.metrics.increment("orders.placed", tags=&#123;"plan": "pro"&#125;)</code>.{" "}
          <a className="link" href="https://errorlens.io/docs/metrics/" target="_blank" rel="noreferrer">How to send metrics</a>
        </Empty>
      </>
    );
  }
  const unit = data?.unit || meta?.unit || "";
  const fmt = (v: number) => formatMetric(v, unit);
  const times = data?.series[0]?.points.map((pt) => pt.time) || [];

  return (
    <>
      <div className="page-head"><h1>Metrics</h1></div>
      <div className="filters">
        <div className="segmented">
          {PERIODS.map(([v, l]) => <button key={v} className={period === v ? "on" : ""} onClick={() => setQuery({ period: v === "24h" ? "" : v })}>{l}</button>)}
        </div>
        <select aria-label="Project" value={project} onChange={(e) => setQuery({ project: e.target.value })}>
          <option value="">All projects</option>
          {projects.map((x) => <option key={x.id} value={x.slug}>{x.name}</option>)}
        </select>
      </div>
      {error && <p className="error">{error}</p>}
      <div className="metrics-layout">
        <div className="card metrics-list" role="list">
          {!names && <p className="muted">Loading…</p>}
          {unique.map((m) => (
            <button key={m.name} role="listitem" className={`link-btn${m.name === name ? " on" : ""}`}
              onClick={() => setQuery({ name: m.name, agg: "", groupBy: "", filter: "" })}>
              <span className="mono small">{m.name}</span><span className="muted type">{TYPES[m.type]}</span>
            </button>
          ))}
        </div>
        <div>
          {!name ? <p className="muted">Pick a metric.</p> : (
            <div className="card">
              <div className="filters">
                <select aria-label="Aggregate" value={agg} onChange={(e) => setQuery({ agg: e.target.value })}>
                  {aggs.map(([k, l]) => <option key={k} value={k}>{l}</option>)}
                </select>
                <select aria-label="Group by" value={groupBy} onChange={(e) => setQuery({ groupBy: e.target.value })}>
                  <option value="">No grouping</option>
                  {(data?.tagKeys || []).map((k) => <option key={k} value={k}>By {k}</option>)}
                </select>
                <form onSubmit={(e) => { e.preventDefault(); setQuery({ filter: filterText.trim() }); }}>
                  <input aria-label="Filter" placeholder="tag:value" value={filterText} onChange={(e) => setFilterText(e.target.value)} />
                </form>
              </div>
              <h2 className="mono">{name} <span className="muted small">{TYPES[meta?.type || ""]}{unit && unit !== "none" ? ` · ${unit}` : ""}</span></h2>
              {!data ? <p className="muted">Loading…</p> : (
                <>
                  <LineChart series={data.series.map((s) => ({ name: s.group, values: s.points.map((pt) => pt.value) }))} label={`${name} ${agg}`} format={fmt} />
                  {times.length > 1 && (
                    <div className="muted small" style={{ display: "flex", justifyContent: "space-between" }}>
                      <span>{new Date(times[0]).toLocaleString()}</span><span>{new Date(times[times.length - 1]).toLocaleString()}</span>
                    </div>
                  )}
                  <table className="kv">
                    <tbody>
                      {data.series.map((s, i) => (
                        <tr key={s.group}>
                          <td><span className={`swatch series-${i % 10}`} />{groupBy ? (s.group || <span className="muted">(no {groupBy})</span>) : "All"}</td>
                          <td className="num-col">{s.value === null ? "—" : fmt(s.value)}</td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                  {groupBy && data.series.length === 10 && <p className="muted small">The 10 largest groups are shown.</p>}
                </>
              )}
            </div>
          )}
        </div>
      </div>
    </>
  );
}
