import { FormEvent, useCallback, useEffect, useState } from "react";
import { AlertChannel, AlertHistory, AlertRule, api, MetricAlert, Project } from "../api";
import { DATASETS } from "./Dashboards";
import { linkProps, base } from "../router";
import { usePaged } from "../paged";
import { Empty, TimeAgo } from "../ui";

const TRIGGERS: Record<AlertRule["trigger"], string> = {
  new_issue: "A new issue is created",
  regression: "A resolved issue happens again",
  frequency: "An issue spikes",
};

export function AlertsPage({ org }: { org: string }) {
  const [channels, setChannels] = useState<AlertChannel[]>([]);
  const [rules, setRules] = useState<AlertRule[]>([]);
  const [projects, setProjects] = useState<Project[]>([]);
  const [error, setError] = useState("");

  const load = useCallback(() => {
    Promise.all([api.channels(org), api.rules(org), api.projects(org)])
      .then(([c, r, p]) => { setChannels(c); setRules(r); setProjects(p); })
      .catch((e) => setError(e.message));
  }, [org]);
  const { items: history, pager: historyPager } = usePaged<AlertHistory>((after) => api.alertHistory(org, after?.id), [org]);
  useEffect(load, [load]);

  const run = (fn: () => Promise<unknown>) => async () => {
    setError("");
    try { await fn(); load(); } catch (e) { setError((e as Error).message); }
  };

  return (
    <>
      <div className="page-head"><h1>Alerts</h1></div>
      <p className="muted">Get notified when something breaks. Add where alerts should go, then decide when they fire.</p>
      {error && <p className="error">{error}</p>}

      <section className="card">
        <h2>Destinations</h2>
        {channels.length === 0 && <p className="muted">No destinations yet.</p>}
        <ul className="rows">
          {channels.map((c) => (
            <li key={c.id} className="row-item">
              <span className="badge">{c.kind}</span>
              <strong>{c.name}</strong>
              <span className="muted mono ellipsis">{c.target}</span>
              <span className="spacer" />
              <button className="ghost" onClick={async () => {
                setError("");
                try { await api.testChannel(org, c.id); alert("Test notification sent."); } catch (e) { setError((e as Error).message); }
              }}>Send test</button>
              <button className="ghost danger" onClick={run(() => api.deleteChannel(org, c.id))}>Delete</button>
            </li>
          ))}
        </ul>
        <ChannelForm org={org} onSaved={load} />
      </section>

      <section className="card">
        <h2>Rules</h2>
        {rules.length === 0 && <p className="muted">No rules yet.</p>}
        <ul className="rows">
          {rules.map((r) => (
            <li key={r.id} className="row-item">
              <strong>{r.name}</strong>
              <span className="muted">
                {TRIGGERS[r.trigger]}
                {r.trigger === "frequency" && ` (≥ ${r.threshold} events in ${r.windowMinutes} min)`}
                {" · "}{r.project ?? "all projects"} · {r.minLevel}+ · {r.channelIds.length} destination{r.channelIds.length === 1 ? "" : "s"}
              </span>
              <span className="spacer" />
              <label className="inline">
                <input type="checkbox" checked={r.enabled} onChange={run(() => api.saveRule(org, { ...r, project: r.project ?? "", enabled: !r.enabled }, r.id))} /> Enabled
              </label>
              <button className="ghost danger" onClick={run(() => api.deleteRule(org, r.id))}>Delete</button>
            </li>
          ))}
        </ul>
        {channels.length > 0 ? <RuleForm org={org} channels={channels} projects={projects} onSaved={load} /> : <p className="muted small">Add a destination first.</p>}
      </section>

      <MetricAlerts org={org} channels={channels} projects={projects} />

      <section className="card">
        <h2>Recent notifications</h2>
        {history === null ? <p className="muted">Loading…</p> : history.length === 0 ? <Empty title="Nothing sent yet" /> : (
          <table className="kv">
            <tbody>
              {history.map((h) => (
                <tr key={h.id}>
                  <td className="nowrap"><TimeAgo iso={h.createdAt} /></td>
                  <td>{h.issueId ? <a className="link" {...linkProps(`${base(org)}/issues/${h.issueId}`)}>{h.issueTitle}</a> : "—"}</td>
                  <td>{h.rule} → {h.channel ?? "deleted"}</td>
                  <td><span className={`badge ${h.status === "sent" ? "ok" : h.status === "failed" ? "warn" : ""}`} title={h.error}>{h.status}</span></td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
        {historyPager}
      </section>
    </>
  );
}

function ChannelForm({ org, onSaved }: { org: string; onSaved: () => void }) {
  const [kind, setKind] = useState("slack");
  const [name, setName] = useState("");
  const [target, setTarget] = useState("");
  const [secret, setSecret] = useState("");
  const [region, setRegion] = useState("");
  const [error, setError] = useState("");
  const keyOnly = kind === "pagerduty" || kind === "opsgenie";
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError("");
    try {
      await api.createChannel(org, kind === "email" ? { kind, name, emails: target.split(/[,\s]+/).filter(Boolean) }
        : kind === "telegram" ? { kind, name, secret, chatId: target }
        : keyOnly ? { kind, name, secret, region: kind === "opsgenie" ? region : undefined }
        : { kind, name, url: target, secret: kind === "webhook" ? secret : undefined });
      setName(""); setTarget(""); setSecret("");
      onSaved();
    } catch (err) { setError((err as Error).message); }
  };
  const placeholder: Record<string, string> = {
    email: "ops@example.com, dev@example.com", slack: "Slack incoming webhook URL", discord: "Discord webhook URL",
    teams: "Teams workflow or incoming webhook URL", telegram: "Chat id, e.g. -1001234567890 or @mychannel", webhook: "https://example.com/hooks/errorlens",
  };
  return (
    <form className="row subform wrap" onSubmit={submit}>
      <select aria-label="Destination type" value={kind} onChange={(e) => setKind(e.target.value)}>
        <option value="slack">Slack</option>
        <option value="teams">Microsoft Teams</option>
        <option value="discord">Discord</option>
        <option value="pagerduty">PagerDuty</option>
        <option value="opsgenie">Opsgenie</option>
        <option value="telegram">Telegram</option>
        <option value="webhook">Webhook</option>
        <option value="email">Email</option>
      </select>
      <input aria-label="Name" placeholder="Name, e.g. #oncall" required value={name} onChange={(e) => setName(e.target.value)} />
      {!keyOnly && (
        <input aria-label={kind === "email" ? "Email addresses" : kind === "telegram" ? "Chat id" : "URL"} required value={target}
          onChange={(e) => setTarget(e.target.value)} placeholder={placeholder[kind]} />
      )}
      {kind === "webhook" && <input aria-label="Signing secret" placeholder="Signing secret (optional)" value={secret} onChange={(e) => setSecret(e.target.value)} />}
      {(keyOnly || kind === "telegram") && (
        <input aria-label="Key" type="password" autoComplete="off" required value={secret} onChange={(e) => setSecret(e.target.value)}
          placeholder={kind === "pagerduty" ? "Events API v2 integration key" : kind === "opsgenie" ? "Opsgenie API integration key" : "Bot token from @BotFather"} />
      )}
      {kind === "opsgenie" && (
        <select aria-label="Region" value={region} onChange={(e) => setRegion(e.target.value)}>
          <option value="">US</option><option value="eu">EU</option>
        </select>
      )}
      <button>Add destination</button>
      {error && <p className="error">{error}</p>}
    </form>
  );
}

function RuleForm({ org, channels, projects, onSaved }: { org: string; channels: AlertChannel[]; projects: Project[]; onSaved: () => void }) {
  const [f, setF] = useState({ name: "", trigger: "new_issue" as AlertRule["trigger"], project: "", minLevel: "error", threshold: 100, windowMinutes: 60, environment: "" });
  const [chosen, setChosen] = useState<string[]>([channels[0].id]);
  const [error, setError] = useState("");
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError("");
    try {
      await api.saveRule(org, { ...f, channelIds: chosen, cooldownMinutes: 60 });
      setF({ ...f, name: "" });
      onSaved();
    } catch (err) { setError((err as Error).message); }
  };
  return (
    <form className="subform rule-form" onSubmit={submit}>
      <div className="row">
        <input aria-label="Rule name" placeholder="Rule name" required value={f.name} onChange={(e) => setF({ ...f, name: e.target.value })} />
        <select aria-label="When" value={f.trigger} onChange={(e) => setF({ ...f, trigger: e.target.value as AlertRule["trigger"] })}>
          {Object.entries(TRIGGERS).map(([v, l]) => <option key={v} value={v}>{l}</option>)}
        </select>
        {f.trigger === "frequency" && (
          <>
            <input aria-label="Event threshold" type="number" min={1} value={f.threshold} onChange={(e) => setF({ ...f, threshold: Number(e.target.value) })} className="num" />
            <span className="muted">events in</span>
            <input aria-label="Window minutes" type="number" min={1} max={1440} value={f.windowMinutes} onChange={(e) => setF({ ...f, windowMinutes: Number(e.target.value) })} className="num" />
            <span className="muted">min</span>
          </>
        )}
      </div>
      <div className="row">
        <select aria-label="Project" value={f.project} onChange={(e) => setF({ ...f, project: e.target.value })}>
          <option value="">All projects</option>
          {projects.map((p) => <option key={p.id} value={p.slug}>{p.name}</option>)}
        </select>
        <select aria-label="Minimum level" value={f.minLevel} onChange={(e) => setF({ ...f, minLevel: e.target.value })}>
          {["debug", "info", "warning", "error", "fatal"].map((l) => <option key={l} value={l}>{l} and above</option>)}
        </select>
        <input aria-label="Environment" placeholder="Environment (any)" value={f.environment} onChange={(e) => setF({ ...f, environment: e.target.value })} />
      </div>
      <div className="row">
        <span className="muted">Send to:</span>
        {channels.map((c) => (
          <label key={c.id} className="inline">
            <input type="checkbox" checked={chosen.includes(c.id)} onChange={(e) => setChosen(e.target.checked ? [...chosen, c.id] : chosen.filter((x) => x !== c.id))} /> {c.name}
          </label>
        ))}
        <span className="spacer" />
        <button disabled={chosen.length === 0}>Add rule</button>
      </div>
      {error && <p className="error">{error}</p>}
    </form>
  );
}

const WINDOWS: [number, string][] = [[5, "5 minutes"], [15, "15 minutes"], [60, "1 hour"], [240, "4 hours"], [1440, "1 day"]];

function describe(a: MetricAlert): string {
  const q = a.query as Record<string, string>;
  if (a.source === "crash_free") return `Crash-free sessions${q.project ? ` of ${q.project}` : ""}${q.environment ? ` in ${q.environment}` : ""}`;
  if (a.source === "metric") return `${q.agg || "sum"} of ${q.name}${q.project ? ` in ${q.project}` : ""}`;
  const ds = DATASETS[q.dataset ?? ""];
  const agg = ds?.aggregates.find(([k]) => k === q.aggregate)?.[1] ?? q.aggregate;
  const filters = (a.query.filters as { field: string; op: string; value: string }[] | undefined) ?? [];
  return `${agg} of ${ds?.label.split(" ")[0]?.toLowerCase() ?? q.dataset}${filters.length ? ` where ${filters.map((f) => `${f.field} ${f.op} ${f.value}`).join(", ")}` : ""}`;
}

/** Metric alerts: a value over a window against warning and critical thresholds. */
function MetricAlerts({ org, channels, projects }: { org: string; channels: AlertChannel[]; projects: Project[] }) {
  const [list, setList] = useState<MetricAlert[] | null>(null);
  const [error, setError] = useState("");
  const load = useCallback(() => { api.metricAlerts(org).then(setList).catch((e) => setError(e.message)); }, [org]);
  useEffect(load, [load]);
  const run = async (f: () => Promise<unknown>) => { setError(""); try { await f(); load(); } catch (e) { setError((e as Error).message); } };
  return (
    <section className="card">
      <h2>Metric alerts</h2>
      <p className="muted small">Checked every minute: error counts, p95 durations, failure rates, custom metrics or crash-free rates against a warning and a critical threshold. You are notified when the state changes, and again when it recovers.</p>
      {error && <p className="error">{error}</p>}
      {list && list.length > 0 && (
        <ul className="rows">
          {list.map((a) => (
            <li key={a.id} className="row-item wrap">
              <span className={`badge ${a.state === "ok" ? "ok" : "warn"}`}>{a.state}</span>
              <strong>{a.name}</strong>
              <span className="muted small grow">
                {describe(a)} over {WINDOWS.find(([m]) => m === a.windowMinutes)?.[1] ?? `${a.windowMinutes} min`} {a.comparison} {a.warning !== null ? `${a.warning} / ` : ""}{a.critical}
                {a.lastValue !== null && <> · now {Math.round(a.lastValue * 100) / 100}</>}
              </span>
              <label className="inline"><input type="checkbox" checked={a.enabled} onChange={() => run(() => api.saveMetricAlert(org, { ...a, enabled: !a.enabled }, a.id))} /> Enabled</label>
              <button className="ghost danger" onClick={() => run(() => api.deleteMetricAlert(org, a.id))}>Delete</button>
            </li>
          ))}
        </ul>
      )}
      <MetricAlertForm org={org} channels={channels} projects={projects} onSaved={load} />
    </section>
  );
}

function MetricAlertForm({ org, channels, projects, onSaved }: { org: string; channels: AlertChannel[]; projects: Project[]; onSaved: () => void }) {
  const [name, setName] = useState("");
  const [source, setSource] = useState<MetricAlert["source"]>("explore");
  const [dataset, setDataset] = useState("errors");
  const [aggregate, setAggregate] = useState("count");
  const [project, setProject] = useState("");
  const [extra, setExtra] = useState(""); // metric name, or environment
  const [agg, setAgg] = useState("sum");
  const [comparison, setComparison] = useState<"above" | "below">("above");
  const [warning, setWarning] = useState("");
  const [critical, setCritical] = useState("");
  const [windowMinutes, setWindow] = useState(60);
  const [chosen, setChosen] = useState<string[]>([]);
  const [error, setError] = useState("");
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError("");
    const query = source === "explore"
      ? { dataset, aggregate, groupBy: "", period: "", filters: project ? [{ field: "project", op: "=", value: project }] : [] }
      : source === "metric" ? { name: extra, agg, project } : { project, environment: extra };
    try {
      await api.saveMetricAlert(org, { name, source, query, comparison, warning: warning === "" ? null : Number(warning), critical: Number(critical), windowMinutes, channelIds: chosen, enabled: true });
      setName(""); setWarning(""); setCritical("");
      onSaved();
    } catch (err) { setError((err as Error).message); }
  };
  const ds = DATASETS[dataset]!;
  return (
    <form className="form metric-alert-form" onSubmit={submit}>
      <div className="explore-builder">
        <label>Name<input value={name} onChange={(e) => setName(e.target.value)} placeholder="Checkout is slow" required /></label>
        <label>Measure
          <select value={source} onChange={(e) => { const s = e.target.value as MetricAlert["source"]; setSource(s); setComparison(s === "crash_free" ? "below" : "above"); if (s === "crash_free" && windowMinutes < 60) setWindow(60); }}>
            <option value="explore">Errors, transactions, spans or logs</option>
            <option value="metric">A custom metric</option>
            <option value="crash_free">Crash-free session rate</option>
          </select>
        </label>
        {source === "explore" && (
          <>
            <label>Data
              <select value={dataset} onChange={(e) => { setDataset(e.target.value); setAggregate("count"); }}>
                {Object.entries(DATASETS).map(([k, d]) => <option key={k} value={k}>{d.label}</option>)}
              </select>
            </label>
            <label>Value
              <select value={aggregate} onChange={(e) => setAggregate(e.target.value)}>
                {ds.aggregates.map(([k, l]) => <option key={k} value={k}>{l}</option>)}
              </select>
            </label>
          </>
        )}
        {source === "metric" && (
          <>
            <label>Metric<input className="mono" value={extra} onChange={(e) => setExtra(e.target.value)} placeholder="orders.placed" required /></label>
            <label>Value
              <select value={agg} onChange={(e) => setAgg(e.target.value)}>
                {["sum", "count", "avg", "min", "max", "last", "p50", "p95", "p99"].map((a) => <option key={a} value={a}>{a}</option>)}
              </select>
            </label>
          </>
        )}
        {source === "crash_free" && <label>Environment<input value={extra} onChange={(e) => setExtra(e.target.value)} placeholder="any" /></label>}
        <label>Project
          <select value={project} onChange={(e) => setProject(e.target.value)}>
            <option value="">All projects</option>
            {projects.map((p) => <option key={p.id} value={p.slug}>{p.name}</option>)}
          </select>
        </label>
        <label>Over
          <select value={windowMinutes} onChange={(e) => setWindow(Number(e.target.value))}>
            {WINDOWS.filter(([m]) => source !== "crash_free" || m >= 60).map(([m, l]) => <option key={m} value={m}>last {l}</option>)}
          </select>
        </label>
        <label>Fire when
          <select value={comparison} onChange={(e) => setComparison(e.target.value as "above")}>
            <option value="above">above</option><option value="below">below</option>
          </select>
        </label>
        <label>Warning<input type="number" step="any" value={warning} onChange={(e) => setWarning(e.target.value)} placeholder="optional" /></label>
        <label>Critical<input type="number" step="any" value={critical} onChange={(e) => setCritical(e.target.value)} required /></label>
      </div>
      {channels.length > 0 && (
        <div className="row wrap">
          <span className="muted small">Notify:</span>
          {channels.map((c) => (
            <label key={c.id} className="inline small">
              <input type="checkbox" checked={chosen.includes(c.id)} onChange={(e) => setChosen(e.target.checked ? [...chosen, c.id] : chosen.filter((x) => x !== c.id))} /> {c.name}
            </label>
          ))}
        </div>
      )}
      <div className="row">
        <button>Add metric alert</button>
        {error && <span className="error">{error}</span>}
      </div>
    </form>
  );
}
