import { useEffect, useState } from "react";
import { api, Project, StatsData } from "../api";
import { formatCount, LineChart } from "../ui";

const PERIODS = [["24h", "24 hours"], ["7d", "7 days"], ["30d", "30 days"], ["90d", "90 days"]] as const;
const OUTCOMES = [
  ["accepted", "Accepted"], ["filtered", "Filtered"], ["rate_limited", "Rate limited"], ["over_quota", "Over quota"],
  ["client_discarded", "Dropped by SDK"], ["invalid", "Invalid"],
] as const;
const CATEGORIES: Record<string, string> = {
  error: "Errors", transaction: "Transactions", span: "Spans", log: "Logs", session: "Sessions", replay: "Replays",
  profile: "Profiles", attachment: "Attachments", metric: "Metrics", feedback: "Feedback", check_in: "Check-ins",
};

type Totals = Record<string, Record<string, number>>;
function pivot(rows: { key: string; outcome: string; count: number }[]): Totals {
  const t: Totals = {};
  for (const r of rows) (t[r.key] ??= {})[r.outcome] = (t[r.key]?.[r.outcome] ?? 0) + r.count;
  return t;
}

/** Settings → Stats: what happened to everything the SDKs sent, per category and project. */
export function StatsSection({ org }: { org: string }) {
  const [period, setPeriod] = useState("30d");
  const [category, setCategory] = useState("error");
  const [project, setProject] = useState("");
  const [projects, setProjects] = useState<Project[]>([]);
  const [data, setData] = useState<StatsData | null>(null);
  const [error, setError] = useState("");
  useEffect(() => { api.projects(org).then(setProjects).catch(() => {}); }, [org]);
  useEffect(() => {
    let live = true;
    setData(null);
    api.stats(org, { period, category, project: project || undefined }).then((d) => live && setData(d)).catch((e) => live && setError(e.message));
    return () => { live = false; };
  }, [org, period, category, project]);

  const cats = data ? pivot(data.categories) : {};
  const byProject = data ? pivot(data.projects) : {};
  const series = data ? pivot(data.series) : {};
  const times = Object.keys(series).sort();
  const shown = OUTCOMES.filter(([o]) => times.some((t) => series[t]?.[o]));
  const total = (t: Record<string, number> | undefined, o: string) => t?.[o] ?? 0;
  return (
    <>
      <div className="filters">
        <div className="segmented">
          {PERIODS.map(([v, l]) => <button key={v} className={period === v ? "on" : ""} onClick={() => setPeriod(v)}>{l}</button>)}
        </div>
        <select aria-label="Project" value={project} onChange={(e) => setProject(e.target.value)}>
          <option value="">All projects</option>
          {projects.map((p) => <option key={p.id} value={p.slug}>{p.name}</option>)}
        </select>
      </div>
      {error && <p className="error">{error}</p>}
      {!data ? <p className="muted">Loading…</p> : (
        <>
          <div className="card flush table-scroll">
            <table className="kv">
              <thead><tr><th>Category</th>{OUTCOMES.map(([o, l]) => <th key={o} className="num-col">{l}</th>)}</tr></thead>
              <tbody>
                {Object.keys(CATEGORIES).filter((c) => cats[c] || c === category).map((c) => (
                  <tr key={c} className={c === category ? "selected" : ""}>
                    <td><button className="link-btn" onClick={() => setCategory(c)}>{CATEGORIES[c]}</button></td>
                    {OUTCOMES.map(([o]) => <td key={o} className="num-col">{formatCount(total(cats[c], o))}</td>)}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          <div className="card">
            <h2>{CATEGORIES[category]} per {data.bucket}</h2>
            <LineChart label={`${CATEGORIES[category]} per ${data.bucket}`} format={(n) => formatCount(Math.round(n))}
              series={(shown.length ? shown : OUTCOMES.slice(0, 1)).map(([o, l]) => ({ name: l, values: times.map((t) => series[t]?.[o] ?? 0) }))} />
          </div>
          {Object.keys(byProject).length > 0 && (
            <div className="card flush table-scroll">
              <table className="kv">
                <thead><tr><th>Project</th>{OUTCOMES.map(([o, l]) => <th key={o} className="num-col">{l}</th>)}</tr></thead>
                <tbody>
                  {Object.entries(byProject).sort((a, b) => total(b[1], "accepted") - total(a[1], "accepted")).map(([p, t]) => (
                    <tr key={p}><td>{p}</td>{OUTCOMES.map(([o]) => <td key={o} className="num-col">{formatCount(total(t, o))}</td>)}</tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
          <p className="muted small">
            Filtered: dropped by inbound filters or project settings. Rate limited: over a project, key or server limit, or spike protection.
            Dropped by SDK: discarded before sending (sampling, the SDK&apos;s own limits, network errors), as the SDK reports it.
          </p>
        </>
      )}
    </>
  );
}
