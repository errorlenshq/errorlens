import { useEffect, useState } from "react";
import { api, InsightModule, Insights, Project, SpanTotals } from "../api";
import { base, linkProps, setQuery } from "../router";
import { Bars, Empty, formatCount } from "../ui";
import { ms } from "./Performance";

const PERIODS = [["1h", "1 hour"], ["24h", "24 hours"], ["7d", "7 days"], ["30d", "30 days"]] as const;

export const MODULES: { key: InsightModule; tab: string; group: string; system: string; empty: string }[] = [
  { key: "db", tab: "Queries", group: "Query", system: "Database",
    empty: "Database queries come from spans with op db (the query as their description), or OpenTelemetry spans with a db.query.text attribute." },
  { key: "http", tab: "Outgoing HTTP", group: "Request", system: "Host",
    empty: "Outgoing calls come from spans with op http.client and \"METHOD url\" as their description; ErrorLens SDKs record them automatically." },
  { key: "cache", tab: "Caches", group: "Key", system: "Cache",
    empty: "Cache operations come from spans with op cache.get or cache.put, with cache.key and cache.hit in their data." },
  { key: "queue", tab: "Queues", group: "Queue", system: "System",
    empty: "Queue messages come from spans with op queue.publish or queue.process, with messaging.destination.name in their data." },
  { key: "ai", tab: "AI calls", group: "Model", system: "Provider",
    empty: "AI calls come from spans with op gen_ai.* and the model and token usage in their data (gen_ai.request.model, gen_ai.usage.input_tokens, …)." },
];

const pct = (a: number, b: number) => (b > 0 ? `${((100 * a) / b).toFixed(1)}%` : "—");
const bytes = (n: number) => (n >= 1 << 20 ? `${(n / (1 << 20)).toFixed(1)} MB` : n >= 1024 ? `${(n / 1024).toFixed(1)} KB` : `${n} B`);
const usd = (n: number) => (n === 0 ? "—" : n < 0.01 ? `$${n.toFixed(4)}` : `$${n.toFixed(2)}`);
const rate = (n: number) => (n >= 10 ? n.toFixed(0) : n >= 0.1 ? n.toFixed(1) : n.toFixed(3));

type Col = { label: string; value: (t: SpanTotals) => string; sort?: string };

function columns(module: InsightModule): Col[] {
  const common: Col[] = [
    { label: "Per min", value: (t) => rate(t.perMinute), sort: "count" },
    { label: "Avg", value: (t) => ms(t.avgMs), sort: "avg" },
    { label: "p95", value: (t) => (t.p95 ? ms(t.p95) : "—") },
    { label: "Time spent", value: (t) => ms(t.sumMs), sort: "time" },
  ];
  switch (module) {
    case "http":
      return [...common, { label: "5xx", value: (t) => pct(t.errors, t.count), sort: "errors" }, { label: "4xx", value: (t) => pct(t.clientErrors, t.count) }];
    case "cache":
      return [...common, { label: "Miss rate", value: (t) => pct(t.reads - t.hits, t.reads) }, { label: "Avg item", value: (t) => (t.hits ? bytes(t.bytes / t.hits) : "—"), sort: "bytes" }];
    case "queue":
      return [...common, { label: "Processed", value: (t) => formatCount(t.reads) }, { label: "Published", value: (t) => formatCount(t.count - t.reads) },
        { label: "Avg wait", value: (t) => (t.reads ? ms(t.waitMs / t.reads) : "—") }, { label: "Errors", value: (t) => pct(t.errors, t.count), sort: "errors" }];
    case "ai":
      return [...common, { label: "Tokens in", value: (t) => formatCount(t.tokensIn), sort: "tokens" }, { label: "Tokens out", value: (t) => formatCount(t.tokensOut) },
        { label: "Cost", value: (t) => usd(t.cost), sort: "cost" }, { label: "Errors", value: (t) => pct(t.errors, t.count), sort: "errors" }];
    default:
      return [...common, { label: "Errors", value: (t) => pct(t.errors, t.count), sort: "errors" }];
  }
}

function Cards({ module, t }: { module: InsightModule; t: SpanTotals }) {
  const cards: [string, string][] = [["Calls", formatCount(t.count)], ["Per minute", rate(t.perMinute)], ["Avg duration", ms(t.avgMs)], ["p95", t.p95 ? ms(t.p95) : "—"]];
  if (module === "http") cards.push(["5xx responses", pct(t.errors, t.count)]);
  if (module === "cache") cards.push(["Miss rate", pct(t.reads - t.hits, t.reads)]);
  if (module === "queue") cards.push(["Avg time in queue", t.reads ? ms(t.waitMs / t.reads) : "—"]);
  if (module === "ai") cards.push(["Tokens", formatCount(t.tokensIn + t.tokensOut)], ["Cost", usd(t.cost)]);
  if (module === "db") cards.push(["Time spent", ms(t.sumMs)]);
  return (
    <div className="insight-stats">
      {cards.map(([l, v]) => <div key={l} className="stat"><span className="muted">{l}</span><strong>{v}</strong></div>)}
    </div>
  );
}

function Charts({ module, data, unit }: { module: InsightModule; data: Insights; unit: string }) {
  const s = data.series;
  const third: [string, number[]] =
    module === "cache" ? ["Miss rate (%)", s.map((p) => (p.reads ? (100 * (p.reads - p.hits)) / p.reads : 0))]
      : module === "ai" ? [`Tokens per ${unit}`, s.map((p) => p.tokensIn + p.tokensOut)]
        : module === "queue" ? ["Avg time in queue (ms)", s.map((p) => (p.reads ? p.waitMs / p.reads : 0))]
          : [`Errors per ${unit}`, s.map((p) => p.errors)];
  return (
    <div className="insight-charts">
      <div className="card"><h2 className="small">Calls per {unit}</h2><Bars data={s.map((p) => p.count)} height={56} label={`Calls per ${unit}`} /></div>
      <div className="card"><h2 className="small">Avg duration (ms)</h2><Bars data={s.map((p) => p.avgMs)} height={56} label="Average duration" /></div>
      <div className="card"><h2 className="small">{third[0]}</h2><Bars data={third[1]} height={56} label={third[0]} /></div>
    </div>
  );
}

export function InsightsView({ org, search, projects, module }: { org: string; search: string; projects: Project[]; module: InsightModule }) {
  const p = new URLSearchParams(search);
  const period = p.get("period") || "24h";
  const project = p.get("project") || "";
  const system = p.get("system") || "";
  const group = p.get("group") || "";
  const sort = p.get("sort") || "";
  const [data, setData] = useState<Insights | null>(null);
  const [error, setError] = useState("");
  const meta = MODULES.find((m) => m.key === module)!;

  useEffect(() => {
    let live = true;
    setData(null);
    setError("");
    api.insights(org, module, { period, project: project || undefined, system: system || undefined, group: group || undefined, sort: sort || undefined })
      .then((d) => live && setData(d)).catch((e) => live && setError(e.message));
    return () => { live = false; };
  }, [org, module, period, project, system, group, sort]);

  const unit = period === "30d" ? "day" : "hour";
  const cols = columns(module);
  const filters = (
    <div className="filters">
      <div className="segmented">
        {PERIODS.map(([v, l]) => <button key={v} className={period === v ? "on" : ""} onClick={() => setQuery({ period: v === "24h" ? "" : v })}>{l}</button>)}
      </div>
      <select aria-label="Project" value={project} onChange={(e) => setQuery({ project: e.target.value })}>
        <option value="">All projects</option>
        {projects.map((x) => <option key={x.id} value={x.slug}>{x.name}</option>)}
      </select>
      {data && data.systems.length > 1 && !group && (
        <select aria-label={meta.system} value={system} onChange={(e) => setQuery({ system: e.target.value })}>
          <option value="">All {meta.system.toLowerCase()}s</option>
          {data.systems.map((x) => <option key={x} value={x}>{x}</option>)}
        </select>
      )}
    </div>
  );
  const head = (label: string, c: Col) => (
    <th key={label} className="num-col">
      {c.sort ? <button className={`link-btn${(sort || "time") === c.sort ? " on" : ""}`} onClick={() => setQuery({ sort: c.sort === "time" ? "" : c.sort || "" })}>{label}</button> : label}
    </th>
  );

  if (error) return <>{filters}<p className="error">{error}</p></>;
  if (!data) return <>{filters}<p className="muted">Loading…</p></>;
  if (data.totals.count === 0 && !group && !system) {
    return <>{filters}<Empty title={`No ${meta.tab.toLowerCase()} in this period`}>{meta.empty}</Empty></>;
  }

  if (group) {
    return (
      <>
        <p><button className="link-btn" onClick={() => setQuery({ group: "", sort: "" })}>← All: {meta.tab}</button></p>
        <div className="card"><div className="muted small">{meta.group}</div><pre className="mono wrap insight-group">{group}</pre></div>
        {filters}
        <Cards module={module} t={data.totals} />
        <Charts module={module} data={data} unit={unit} />
        <div className="card">
          <h2>Transactions</h2>
          <table className="kv insight-table">
            <thead><tr><th>Transaction</th>{cols.map((c) => head(c.label, c))}<th /></tr></thead>
            <tbody>
              {data.transactions.map((t) => (
                <tr key={t.transaction}>
                  <td><a className="link" {...linkProps(`${base(org)}/performance?name=${encodeURIComponent(t.transaction)}`)}>{t.transaction}</a></td>
                  {cols.map((c) => <td key={c.label} className="num-col">{c.value(t)}</td>)}
                  <td className="nowrap">{t.sampleTrace && <a className="link small" title="The slowest example" {...linkProps(`${base(org)}/traces/${t.sampleTrace}`)}>Example trace</a>}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </>
    );
  }

  return (
    <>
      {filters}
      <Cards module={module} t={data.totals} />
      <Charts module={module} data={data} unit={unit} />
      <div className="card">
        <table className="kv insight-table">
          <thead><tr><th>{meta.group}</th><th>{meta.system}</th>{cols.map((c) => head(c.label, c))}</tr></thead>
          <tbody>
            {data.groups.map((g) => (
              <tr key={g.group}>
                <td className="insight-cell"><button className="link-btn mono small" title={g.group} onClick={() => setQuery({ group: g.group })}>{g.group}</button></td>
                <td className="muted small">{g.system || "—"}</td>
                {cols.map((c) => <td key={c.label} className="num-col">{c.value(g)}</td>)}
              </tr>
            ))}
          </tbody>
        </table>
        {data.groups.length === 100 && <p className="muted small">The 100 with the most {sort ? "by this column" : "time spent"} are shown.</p>}
      </div>
    </>
  );
}
