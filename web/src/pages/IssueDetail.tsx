import { useEffect, useState } from "react";
import { api, Attachment, EventDetail, Issue, Payload, SourceLink, SuspectCommit, TagSummary } from "../api";
import { Activity, IssueControls, MergedIssues, SimilarIssues, statusText } from "./IssueWorkflow";
import { IssueFeedback } from "./Feedback";
import { FixSuggestion, IssueLinks } from "./Integrations";
import { linkProps, base } from "../router";
import { Bars, formatCount, Level, TimeAgo } from "../ui";

export function IssueDetailPage({ org, id, role, me }: { org: string; id: number; role: string; me: string }) {
  const [issue, setIssue] = useState<Issue | null>(null);
  const [tags, setTags] = useState<TagSummary[]>([]);
  const [eventId, setEventId] = useState("latest");
  const [event, setEvent] = useState<EventDetail | null>(null);
  const [error, setError] = useState("");
  const canEdit = role !== "viewer";

  useEffect(() => {
    setIssue(null);
    setEventId("latest");
    api.issue(org, id).then((d) => {
      // a merged issue's address shows the issue it was merged into
      if (d.issue.id !== id) {
        history.replaceState(null, "", `${base(org)}/issues/${d.issue.id}`);
        window.dispatchEvent(new PopStateEvent("popstate"));
        return;
      }
      setIssue(d.issue); setTags(d.tags);
    }).catch((e) => setError(e.message));
  }, [org, id]);

  useEffect(() => {
    setEvent(null);
    api.event(org, id, eventId).then(setEvent).catch((e) => setError(e.message));
  }, [org, id, eventId]);

  const [changes, setChanges] = useState(0); // refreshes the activity after each change
  const [commits, setCommits] = useState<{ suspects: SuspectCommit[]; links: SourceLink[] }>({ suspects: [], links: [] });
  useEffect(() => {
    api.issueCommits(org, id).then(setCommits).catch(() => setCommits({ suspects: [], links: [] }));
  }, [org, id]);

  if (error && !issue) return <p className="error">{error}</p>;
  if (!issue) return <p className="muted">Loading…</p>;

  return (
    <>
      <a className="back muted" {...linkProps(`${base(org)}/issues`)}>← Issues</a>
      <div className="issue-header">
        <div className="issue-header-main">
          <h1 className="issue-h1"><Level level={issue.level} /> {issue.title}</h1>
          <div className="muted mono">{issue.culprit}</div>
        </div>
        {canEdit && (
          <IssueControls org={org} issue={issue} onError={setError}
            onChange={(i) => { setError(""); setIssue((old) => ({ ...i, trend: old?.trend ?? i.trend })); setChanges((n) => n + 1); }} />
        )}
      </div>
      {error && <p className="error">{error}</p>}

      <div className="stats">
        <Stat label="Events" value={formatCount(issue.count)} />
        <Stat label="Users" value={formatCount(issue.userCount)} />
        <Stat label="Status" value={statusText(issue)} sub={issue.assignee ? `Assigned to ${issue.assignee.name || issue.assignee.email}` : undefined} />
        <Stat label="Priority" value={issue.priority} cap />
        <Stat label="First seen" value={<TimeAgo iso={issue.firstSeen} />} sub={issue.firstRelease} />
        <Stat label="Last seen" value={<TimeAgo iso={issue.lastSeen} />} sub={issue.lastRelease} />
        <div className="stat chart">
          <span className="muted">Last 14 days</span>
          <Bars data={issue.trend} height={40} label="Events per day, last 14 days" />
        </div>
      </div>

      <div className="detail-grid">
        <div className="detail-main">
          <div className="event-nav card">
            {event ? (
              <>
                <div>
                  <strong>Event</strong> <span className="mono muted">{event.id.slice(0, 12)}</span>
                  <span className="muted"> · <TimeAgo iso={event.timestamp} /></span>
                  {event.tags.trace_id && <> · <a className="link" {...linkProps(`${base(org)}/traces/${event.tags.trace_id}`)}>View trace</a></>}
                  {replayOf(event.payload) && <> · <a className="link" {...linkProps(`${base(org)}/replays/${replayOf(event.payload)}`)}>Watch replay</a></>}
                  {event.scrubbed > 0 && (
                    <span className="badge ok" title="Values removed before storage">🔒 {event.scrubbed} values filtered</span>
                  )}
                </div>
                <div className="actions">
                  <button className="ghost" disabled={!event.prev} onClick={() => event.prev && setEventId(event.prev)}>← Older</button>
                  <button className="ghost" disabled={!event.next} onClick={() => event.next && setEventId(event.next)}>Newer →</button>
                  <button className="ghost" disabled={!event.next} onClick={() => setEventId("latest")}>Latest</button>
                </div>
              </>
            ) : (
              <span className="muted">Loading event…</span>
            )}
          </div>
          {event && <EventBody payload={event.payload} org={org} links={commits.links} />}
          {event && event.attachments?.length > 0 && <Attachments org={org} list={event.attachments} />}
          <IssueFeedback org={org} issueId={issue.id} />
          <Activity org={org} issueId={issue.id} canComment={canEdit} me={me} isAdmin={role === "owner" || role === "admin"} refreshKey={changes} />
        </div>

        <aside className="detail-side">
          {commits.suspects.length > 0 && <SuspectCommits list={commits.suspects} />}
          <IssueLinks org={org} issueId={issue.id} canEdit={canEdit} />
          {canEdit && <FixSuggestion org={org} issueId={issue.id} />}
          <section className="card">
            <h2>Tags</h2>
            {tags.length === 0 && <p className="muted">No tags.</p>}
            {tags.map((t) => (
              <div key={t.key} className="tag-summary">
                <div className="tag-key">{t.key}</div>
                {t.values.map((v) => (
                  <div key={v.value} className="tag-bar" title={`${v.value}: ${v.count}`}>
                    <span className="fill" style={{ width: `${(v.count / t.total) * 100}%` }} />
                    <span className="tag-val">{v.value}</span>
                    <span className="tag-pct">{Math.round((v.count / t.total) * 100)}%</span>
                  </div>
                ))}
              </div>
            ))}
          </section>
          <SimilarIssues org={org} issueId={issue.id} canEdit={canEdit} refreshKey={changes} />
          <MergedIssues org={org} issueId={issue.id} canEdit={canEdit} refreshKey={changes}
            onUnmerged={() => { api.issue(org, id).then((d) => { setIssue(d.issue); setTags(d.tags); }); setChanges((n) => n + 1); }} />
        </aside>
      </div>
    </>
  );
}

function Stat({ label, value, sub, cap }: { label: string; value: React.ReactNode; sub?: string; cap?: boolean }) {
  return (
    <div className="stat">
      <span className="muted">{label}</span>
      <strong className={cap ? "cap" : undefined}>{value}</strong>
      {sub && <span className="muted mono small">{sub}</span>}
    </div>
  );
}

// --- event body -------------------------------------------------------------

type Frame = Payload;
type ExceptionValue = { type?: string; value?: string; module?: string; stacktrace?: { frames?: Frame[] }; mechanism?: Payload };

function exceptionsOf(p: Payload): ExceptionValue[] {
  const ex = p.exception;
  const vals: ExceptionValue[] = Array.isArray(ex) ? ex : ex?.values ?? [];
  if (vals.length) return [...vals].reverse(); // outermost first
  const st = p.stacktrace ?? p.threads?.values?.find((t: Payload) => t.stacktrace)?.stacktrace;
  return st ? [{ stacktrace: st }] : [];
}

function SuspectCommits({ list }: { list: SuspectCommit[] }) {
  return (
    <section className="card suspects">
      <h2>Suspect commits</h2>
      {list.map((c) => (
        <div key={c.sha} className="suspect">
          <div className="suspect-msg">{c.message.split("\n")[0] || "(no message)"}</div>
          <div className="muted small">
            {c.url ? <a className="link mono" href={c.url} target="_blank" rel="noreferrer noopener">{c.sha.slice(0, 7)}</a> : <span className="mono">{c.sha.slice(0, 7)}</span>}
            {" "}by {c.authorName || c.authorEmail || "unknown"}{c.timestamp && <> · <TimeAgo iso={c.timestamp} /></>}
          </div>
          <div className="muted small mono" title="The changed file in this issue's stack trace">{c.reason} · {c.release}</div>
        </div>
      ))}
    </section>
  );
}

/** Strips URL schemes and bundler prefixes, as the server does when it matches frames to commits. */
function normalizePath(p: string): string {
  p = p.replace(/\\/g, "/");
  const i = p.indexOf("://");
  if (i >= 0) {
    p = p.slice(i + 3);
    if (p.startsWith("/")) p = p.slice(1);
    else {
      const j = p.indexOf("/");
      if (j >= 0 && p.slice(0, j).includes(".")) p = p.slice(j + 1);
    }
  }
  if (p.startsWith("~/")) p = p.slice(2);
  while (p.startsWith("./")) p = p.slice(2);
  p = p.split(/[?#]/)[0]!;
  return p.replace(/^\/+/, "");
}

/** The link to a frame's file in its repository, from the project's code mappings. */
export function sourceURL(f: Frame, links: SourceLink[]): string {
  if (!links.length || f.in_app === false) return "";
  const path = normalizePath(String(f.abs_path || f.filename || ""));
  if (!path) return "";
  for (const l of links) {
    const root = normalizePath(l.stackRoot);
    if (root && !path.startsWith(root)) continue;
    const rel = path.slice(root.length).replace(/^\/+/, "");
    const src = l.sourceRoot ? l.sourceRoot.replace(/\/*$/, "/") : "";
    const full = (src + rel).split("/").filter((x) => x && x !== "." && x !== "..").map(encodeURIComponent).join("/");
    if (!full || !/^https:\/\//.test(l.baseUrl)) continue;
    return l.baseUrl + full + (typeof f.lineno === "number" ? `${l.lineAnchor}${f.lineno}` : "");
  }
  return "";
}

function EventBody({ payload, org, links }: { payload: Payload; org: string; links: SourceLink[] }) {
  const exceptions = exceptionsOf(payload);
  const perf: Payload | undefined = payload.contexts?.performance;
  const message = typeof payload.message === "string" ? payload.message : payload.logentry?.formatted ?? payload.message?.formatted ?? payload.logentry?.message;
  const crumbs: Payload[] = payload.breadcrumbs?.values ?? [];
  return (
    <>
      {perf && <PerformanceProblem perf={perf} traceId={payload.contexts?.trace?.trace_id} org={org} />}
      {message && !perf && (
        <section className="card">
          <h2>Message</h2>
          <pre className="message">{message}</pre>
        </section>
      )}
      {exceptions.map((ex, i) => (
        <section className="card" key={i}>
          <h2>{i === 0 ? "Exception" : "Caused by"}</h2>
          {(ex.type || ex.value) && (
            <p className="exc-title"><strong>{ex.type}</strong>{ex.value ? `: ${ex.value}` : ""}</p>
          )}
          {ex.mechanism && ex.mechanism.handled === false && <span className="badge warn">Unhandled</span>}
          <StackTrace frames={ex.stacktrace?.frames ?? []} links={links} />
        </section>
      ))}
      {crumbs.length > 0 && <Breadcrumbs crumbs={crumbs} />}
      {payload.request && <RequestSection req={payload.request} />}
      <KeyValueSection title="User" data={payload.user} />
      <KeyValueSection title="Tags" data={payload.tags && !Array.isArray(payload.tags) ? payload.tags : Object.fromEntries(payload.tags ?? [])} />
      {payload.contexts && Object.entries(payload.contexts as Record<string, Payload>).filter(([k]) => k !== "performance").map(([k, v]) => (
        <KeyValueSection key={k} title={`Context: ${k}`} data={v} />
      ))}
      <KeyValueSection title="Additional data" data={payload.extra} />
      <KeyValueSection title="SDK" data={payload.sdk ? { name: payload.sdk.name, version: payload.sdk.version } : undefined} />
    </>
  );
}

/** A performance problem found in a trace: what is slow, why it matters, and the spans involved. */
function PerformanceProblem({ perf, traceId, org }: { perf: Payload; traceId?: string; org: string }) {
  const spans: Payload[] = Array.isArray(perf.spans) ? perf.spans : [];
  const msf = (n: unknown) => (typeof n === "number" ? (n >= 1000 ? `${(n / 1000).toFixed(2)}s` : `${n.toFixed(n < 10 ? 1 : 0)}ms`) : "—");
  const max = Math.max(1, ...spans.map((s) => (typeof s.duration_ms === "number" ? s.start_ms + s.duration_ms : 0)));
  return (
    <section className="card perf-problem">
      <h2>{String(perf.title ?? "Performance problem")}</h2>
      <pre className="message">{String(perf.subject ?? "")}</pre>
      <p>{String(perf.detail ?? "")}</p>
      <p className="muted small">
        In <span className="mono">{String(perf.transaction ?? "")}</span>: {msf(perf.problem_ms)} of {msf(perf.transaction_ms)}
        {traceId && <> · <a className="link" {...linkProps(`${base(org)}/traces/${encodeURIComponent(String(traceId))}`)}>View trace</a></>}
      </p>
      {spans.length > 0 && (
        <div className="waterfall">
          {spans.map((s, i) => (
            <div key={i} className="wf-row span" title={String(s.description ?? "")}>
              <span className="wf-label mono"><span className="muted">{String(s.op ?? "")}</span> {String(s.description ?? "")}</span>
              <span className="wf-track"><span className="wf-bar span-bar" style={{ left: `${(Number(s.start_ms) / max) * 100}%`, width: `${Math.max(0.3, (Number(s.duration_ms) / max) * 100)}%` }} /></span>
              <span className="wf-dur">{msf(s.duration_ms)}</span>
            </div>
          ))}
        </div>
      )}
    </section>
  );
}

function StackTrace({ frames, links }: { frames: Frame[]; links: SourceLink[] }) {
  const ordered = [...frames].reverse(); // most recent call first
  const hasInApp = ordered.some((f) => f.in_app);
  const [showAll, setShowAll] = useState(!hasInApp);
  const visible = showAll ? ordered : ordered.filter((f) => f.in_app);
  if (!frames.length) return <p className="muted">No stack trace.</p>;
  return (
    <div className="stack">
      {hasInApp && (
        <label className="toggle">
          <input type="checkbox" checked={showAll} onChange={(e) => setShowAll(e.target.checked)} /> Show library frames ({frames.length})
        </label>
      )}
      {visible.map((f, i) => <FrameRow key={i} frame={f} open={i === 0} source={sourceURL(f, links)} />)}
    </div>
  );
}

function FrameRow({ frame: f, open, source }: { frame: Frame; open: boolean; source: string }) {
  const [expanded, setExpanded] = useState(open);
  const hasContext = Boolean(f.context_line);
  const file = f.filename || f.abs_path || f.module || "<unknown>";
  return (
    <div className={`frame ${f.in_app ? "in-app" : ""}`}>
      <button className="frame-head" onClick={() => hasContext && setExpanded(!expanded)} aria-expanded={expanded} disabled={!hasContext}>
        <span className="mono">
          <strong>{file}</strong>
          {f.function && <> in <strong>{f.function}</strong></>}
          {f.lineno != null && <span className="muted"> at line {f.lineno}{f.colno != null ? `:${f.colno}` : ""}</span>}
        </span>
        {f.in_app && <span className="badge">In app</span>}
      </button>
      {source && <a className="link small frame-source" href={source} target="_blank" rel="noreferrer noopener">Open in repository</a>}
      {expanded && hasContext && (
        <div className="frame-body">
          <ol className="context mono" start={(f.lineno ?? 1) - (f.pre_context?.length ?? 0)}>
            {(f.pre_context ?? []).map((l: string, i: number) => <li key={`a${i}`}>{l || " "}</li>)}
            <li className="current">{f.context_line}</li>
            {(f.post_context ?? []).map((l: string, i: number) => <li key={`b${i}`}>{l || " "}</li>)}
          </ol>
          {f.vars && Object.keys(f.vars).length > 0 && (
            <table className="kv">
              <tbody>
                {Object.entries(f.vars).map(([k, v]) => (
                  <tr key={k}><th className="mono">{k}</th><td className="mono">{fmt(v)}</td></tr>
                ))}
              </tbody>
            </table>
          )}
        </div>
      )}
    </div>
  );
}

function Breadcrumbs({ crumbs }: { crumbs: Payload[] }) {
  const [all, setAll] = useState(false);
  const shown = all ? crumbs : crumbs.slice(-10);
  return (
    <section className="card">
      <h2>Breadcrumbs</h2>
      <table className="crumbs">
        <thead><tr><th>Type</th><th>Category</th><th>Description</th><th>Level</th><th>Time</th></tr></thead>
        <tbody>
          {[...shown].reverse().map((c, i) => (
            <tr key={i}>
              <td>{c.type ?? "default"}</td>
              <td className="mono">{c.category ?? ""}</td>
              <td className="mono crumb-msg">{c.message ?? (c.data ? fmt(c.data) : "")}</td>
              <td>{c.level ?? "info"}</td>
              <td className="muted">{crumbTime(c.timestamp)}</td>
            </tr>
          ))}
        </tbody>
      </table>
      {crumbs.length > 10 && (
        <button className="ghost small-btn" onClick={() => setAll(!all)}>{all ? "Show last 10" : `Show all ${crumbs.length}`}</button>
      )}
    </section>
  );
}

function crumbTime(ts: unknown): string {
  const d = typeof ts === "number" ? new Date(ts * 1000) : typeof ts === "string" ? new Date(ts) : null;
  return d && !isNaN(d.getTime()) ? d.toLocaleTimeString() : "";
}

function RequestSection({ req }: { req: Payload }) {
  const headers: [string, string][] = Array.isArray(req.headers) ? req.headers : Object.entries(req.headers ?? {});
  return (
    <section className="card">
      <h2>Request</h2>
      <p className="mono"><strong>{req.method ?? "GET"}</strong> {req.url}</p>
      <table className="kv">
        <tbody>
          {req.query_string && <tr><th>Query</th><td className="mono">{fmt(req.query_string)}</td></tr>}
          {req.data && <tr><th>Body</th><td className="mono">{fmt(req.data)}</td></tr>}
          {req.cookies && <tr><th>Cookies</th><td className="mono">{fmt(req.cookies)}</td></tr>}
          {headers.map(([k, v]) => <tr key={k}><th className="mono">{k}</th><td className="mono">{fmt(v)}</td></tr>)}
        </tbody>
      </table>
    </section>
  );
}

function KeyValueSection({ title, data }: { title: string; data?: Payload }) {
  if (!data || typeof data !== "object" || Object.keys(data).length === 0) return null;
  return (
    <section className="card">
      <h2>{title}</h2>
      <table className="kv">
        <tbody>
          {Object.entries(data).map(([k, v]) => (
            <tr key={k}><th className="mono">{k}</th><td className="mono">{fmt(v)}</td></tr>
          ))}
        </tbody>
      </table>
    </section>
  );
}

function fmt(v: unknown): string {
  if (v === null || v === undefined) return "null";
  if (typeof v === "string") return v;
  return JSON.stringify(v, null, 2);
}

const formatBytes = (n: number) => n < 1024 ? `${n} B` : n < 1 << 20 ? `${(n / 1024).toFixed(1)} KB` : `${(n / (1 << 20)).toFixed(1)} MB`;
const previewable = (a: Attachment) => a.size <= 256 * 1024 && (/^text\//.test(a.contentType) || /json|xml|yaml|csv|log/.test(a.contentType) || /\.(log|txt|json|csv|ya?ml)$/i.test(a.name));

/** Attachments: files the SDK sent with the event. Downloaded as files; small text files can be previewed (as text). */
function Attachments({ org, list }: { org: string; list: Attachment[] }) {
  const [open, setOpen] = useState<{ id: string; text: string } | null>(null);
  const [error, setError] = useState("");
  const preview = async (a: Attachment) => {
    if (open?.id === a.id) { setOpen(null); return; }
    setError("");
    try { setOpen({ id: a.id, text: await api.attachmentText(org, a.id) }); } catch (e) { setError((e as Error).message); }
  };
  return (
    <section className="card">
      <h2>Attachments</h2>
      <ul className="rows">
        {list.map((a) => (
          <li key={a.id} className="attachment">
            <div className="row-item wrap">
              <span className="mono grow ellipsis" title={a.name}>{a.name}</span>
              <span className="muted small">{a.contentType} · {formatBytes(a.size)}</span>
              {previewable(a) && <button className="link-btn small" onClick={() => preview(a)}>{open?.id === a.id ? "Hide" : "Preview"}</button>}
              <a className="link small" href={api.attachmentURL(org, a.id)} download={a.name}>Download</a>
            </div>
            {open?.id === a.id && <pre className="attachment-preview">{open.text}</pre>}
          </li>
        ))}
      </ul>
      {error && <p className="error small">{error}</p>}
    </section>
  );
}

/** The replay an event happened in (the browser SDK sets contexts.replay.replay_id), if any. */
function replayOf(payload: unknown): string {
  const id = (payload as { contexts?: { replay?: { replay_id?: unknown } } } | undefined)?.contexts?.replay?.replay_id;
  return typeof id === "string" && /^[0-9a-f]{32}$/.test(id) ? id : "";
}
