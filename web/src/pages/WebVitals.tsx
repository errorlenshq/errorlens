import { useEffect, useState } from "react";
import { api, PageLoad, Project, VitalKey, VitalMeta, VitalStat, VitalsSummary, WebVitals } from "../api";
import { linkProps, setQuery, base } from "../router";
import { Bars, Empty, TimeAgo, formatCount } from "../ui";

const PERIODS = [["24h", "24 hours"], ["7d", "7 days"], ["14d", "14 days"], ["30d", "30 days"], ["90d", "90 days"]] as const;

/** A vital's value in its unit: 1.83s, 240ms, 0.08. */
export function vitalValue(meta: VitalMeta | undefined, v: number | undefined): string {
  if (v === undefined || !meta) return "—";
  if (meta.unit === "") return v.toFixed(v < 0.1 ? 3 : 2);
  return v >= 1000 ? `${(v / 1000).toFixed(2)}s` : `${Math.round(v)}ms`;
}

function rating(meta: VitalMeta | undefined, v: number | undefined): string {
  if (v === undefined || !meta) return "";
  return v <= meta.good ? "good" : v <= meta.poor ? "meh" : "poor";
}

function scoreClass(s: number | null): string {
  if (s === null) return "";
  return s >= 90 ? "good" : s >= 50 ? "meh" : "poor";
}

function ScoreRing({ score, size = 76 }: { score: number | null; size?: number }) {
  const r = size / 2 - 6;
  const c = 2 * Math.PI * r;
  const v = score ?? 0;
  return (
    <svg className={`score-ring ${scoreClass(score)}`} width={size} height={size} viewBox={`0 0 ${size} ${size}`} role="img"
      aria-label={score === null ? "No performance score" : `Performance score ${Math.round(v)} of 100`}>
      <circle cx={size / 2} cy={size / 2} r={r} className="ring-bg" />
      {score !== null && <circle cx={size / 2} cy={size / 2} r={r} className="ring-fg" strokeDasharray={`${(v / 100) * c} ${c}`} transform={`rotate(-90 ${size / 2} ${size / 2})`} />}
      <text x="50%" y="50%" dominantBaseline="central" textAnchor="middle">{score === null ? "—" : Math.round(v)}</text>
    </svg>
  );
}

function RatingBar({ s }: { s: VitalStat }) {
  return (
    <div className="rating-bar" title={`${s.good.toFixed(0)}% good, ${s.meh.toFixed(0)}% need improvement, ${s.poor.toFixed(0)}% poor`}>
      <span className="good" style={{ width: `${s.good}%` }} />
      <span className="meh" style={{ width: `${s.meh}%` }} />
      <span className="poor" style={{ width: `${s.poor}%` }} />
    </div>
  );
}

function VitalCards({ meta, summary, selected, onSelect }: { meta: VitalMeta[]; summary: VitalsSummary; selected: VitalKey; onSelect: (k: VitalKey) => void }) {
  return (
    <div className="vitals-head">
      <div className="score-card card">
        <ScoreRing score={summary.score} />
        <div>
          <strong>Performance score</strong>
          <p className="muted small">{formatCount(summary.pageloads)} page loads. 90+ is good, below 50 is poor.</p>
        </div>
      </div>
      <div className="vital-cards">
        {meta.map((m) => {
          const s = summary.vitals[m.key];
          return (
            <button type="button" key={m.key} className={`vital-card ${selected === m.key ? "on" : ""}`} onClick={() => onSelect(m.key)} title={m.name}>
              <span className="muted small vital-key">{m.key.toUpperCase()}</span>
              <strong className={`health-${rating(m, s?.p75)}`}>{vitalValue(m, s?.p75)}</strong>
              {s ? <RatingBar s={s} /> : <span className="muted small">no data</span>}
            </button>
          );
        })}
      </div>
    </div>
  );
}

function Trend({ data, vital, meta }: { data: WebVitals; vital: VitalKey; meta?: VitalMeta }) {
  const points = data.series.map((d) => d.p75[vital] ?? 0);
  if (!meta) return null;
  return (
    <div className="card">
      <div className="chart-head">
        <h2>{meta.name} (p75 per day)</h2>
        <span className="muted small">good ≤ {vitalValue(meta, meta.good)} · poor &gt; {vitalValue(meta, meta.poor)}</span>
      </div>
      <Bars data={points} height={56} label={`${meta.name} p75 per day`} />
    </div>
  );
}

export function WebVitalsView({ org, search, projects }: { org: string; search: string; projects: Project[] }) {
  const p = new URLSearchParams(search);
  const period = p.get("period") || "14d";
  const project = p.get("project") || "";
  const environment = p.get("environment") || "";
  const page = p.get("page") || "";
  const [vital, setVital] = useState<VitalKey>("lcp");
  const [data, setData] = useState<WebVitals | null>(null);
  const [error, setError] = useState("");

  useEffect(() => {
    let live = true;
    setError("");
    api.webVitals(org, { period, project: project || undefined, environment: environment || undefined, page: page || undefined })
      .then((d) => live && setData(d)).catch((e) => live && setError(e.message));
    return () => { live = false; };
  }, [org, period, project, environment, page]);

  const meta = (k: VitalKey) => data?.vitals.find((m) => m.key === k);
  const filters = (
    <div className="filters">
      <div className="segmented">
        {PERIODS.map(([v, l]) => <button key={v} className={period === v ? "on" : ""} onClick={() => setQuery({ period: v === "14d" ? "" : v })}>{l}</button>)}
      </div>
      {!page && (
        <select aria-label="Project" value={project} onChange={(e) => setQuery({ project: e.target.value })}>
          <option value="">All projects</option>
          {projects.map((x) => <option key={x.id} value={x.slug}>{x.name}</option>)}
        </select>
      )}
      {data && data.environments.length > 0 && (
        <select aria-label="Environment" value={environment} onChange={(e) => setQuery({ environment: e.target.value })}>
          <option value="">All environments</option>
          {data.environments.map((e) => <option key={e} value={e}>{e}</option>)}
        </select>
      )}
    </div>
  );

  if (error) return <>{filters}<p className="error">{error}</p></>;
  if (!data) return <>{filters}<p className="muted">Loading…</p></>;
  if (data.overall.pageloads === 0 && !page) {
    return (
      <>
        {filters}
        <Empty title="No web vitals yet">
          Web vitals come from page loads in the browser SDK, with tracing on. <a className="link" href="https://errorlens.io/docs/web-vitals/" target="_blank" rel="noreferrer">How to turn it on</a>
        </Empty>
      </>
    );
  }

  return (
    <>
      {page && (
        <>
          <a className="back muted" {...linkProps(`${base(org)}/performance?view=vitals${project ? `&project=${encodeURIComponent(project)}` : ""}${period !== "14d" ? `&period=${period}` : ""}`)}>← All pages</a>
          <h2 className="mono page-title">{page} <span className="muted small">{project}</span></h2>
        </>
      )}
      {filters}
      <VitalCards meta={data.vitals} summary={data.overall} selected={vital} onSelect={setVital} />
      <Trend data={data} vital={vital} meta={meta(vital)} />
      {page ? <SlowPageLoads org={org} project={project} page={page} period={period} environment={environment} vital={vital} meta={data.vitals} /> : (
        <div className="card flush table-scroll">
          <table className="kv vitals-table">
            <thead>
              <tr>
                <th>Page</th><th className="num-col">Page loads</th><th className="num-col">Score</th>
                {data.vitals.map((m) => <th key={m.key} className="num-col" title={m.name}>{m.key.toUpperCase()}</th>)}
              </tr>
            </thead>
            <tbody>
              {data.pages.map((pg) => (
                <tr key={pg.project + pg.page}>
                  <td>
                    <a className="link mono" {...linkProps(`${base(org)}/performance?view=vitals&project=${encodeURIComponent(pg.project)}&page=${encodeURIComponent(pg.page)}${period !== "14d" ? `&period=${period}` : ""}`)}>{pg.page}</a>
                    {!project && <span className="muted small"> {pg.project}</span>}
                  </td>
                  <td className="num-col">{formatCount(pg.pageloads)}</td>
                  <td className="num-col"><span className={`score-pill ${scoreClass(pg.score)}`}>{pg.score === null ? "—" : Math.round(pg.score)}</span></td>
                  {data.vitals.map((m) => {
                    const v = pg.vitals[m.key]?.p75;
                    return <td key={m.key} className={`num-col health-${rating(m, v)}`}>{vitalValue(m, v)}</td>;
                  })}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      <p className="muted small">Values are the 75th percentile: three in four page loads were at least this fast. Click a vital to chart it.</p>
    </>
  );
}

function SlowPageLoads({ org, project, page, period, environment, vital, meta }: {
  org: string; project: string; page: string; period: string; environment: string; vital: VitalKey; meta: VitalMeta[];
}) {
  const sort = vital === "inp" ? "lcp" : vital; // INP isn't measured on the page load itself
  const [rows, setRows] = useState<PageLoad[] | null>(null);
  useEffect(() => {
    let live = true;
    setRows(null);
    api.pageLoads(org, { project, page, period, environment: environment || undefined, sort })
      .then((r) => live && setRows(r)).catch(() => live && setRows([]));
    return () => { live = false; };
  }, [org, project, page, period, environment, sort]);
  const m = meta.find((x) => x.key === sort);
  return (
    <div className="card flush table-scroll">
      <h2 className="card-title">Slowest page loads by {sort.toUpperCase()}</h2>
      {rows === null ? <p className="muted pad">Loading…</p> : rows.length === 0 ? <p className="muted pad">No page loads with {sort.toUpperCase()} in this period.</p> : (
        <table className="kv vitals-table">
          <thead><tr><th>When</th>{meta.filter((x) => x.key !== "inp").map((x) => <th key={x.key} className="num-col">{x.key.toUpperCase()}</th>)}<th>Release</th><th /></tr></thead>
          <tbody>
            {rows.map((r) => (
              <tr key={r.id}>
                <td className="nowrap"><TimeAgo iso={r.start} /></td>
                {meta.filter((x) => x.key !== "inp").map((x) => (
                  <td key={x.key} className={`num-col health-${rating(x, r.measurements[x.key])} ${x.key === m?.key ? "strong" : ""}`}>{vitalValue(x, r.measurements[x.key])}</td>
                ))}
                <td className="mono small">{r.release || "—"}</td>
                <td><a className="link" {...linkProps(`${base(org)}/traces/${r.traceId}`)}>View trace</a></td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </div>
  );
}
