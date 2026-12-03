import { useEffect, useState } from "react";
import { api, Issue, IssueChange, Priority, Project } from "../api";
import { linkProps, setQuery, base } from "../router";
import { Bars, Empty, formatCount, Level, TimeAgo } from "../ui";

const STATUSES = [
  ["unresolved", "Unresolved"],
  ["resolved", "Resolved"],
  ["ignored", "Archived"],
  ["all", "All"],
] as const;

export function IssuesPage({ org, search, canEdit }: { org: string; search: string; canEdit: boolean }) {
  const params = new URLSearchParams(search);
  const status = params.get("status") || "unresolved";
  const project = params.get("project") || "";
  const sort = params.get("sort") || "last_seen";
  const query = params.get("query") || "";
  const offset = Number(params.get("offset") || 0);

  const [projects, setProjects] = useState<Project[]>([]);
  const [data, setData] = useState<{ issues: Issue[]; total: number; totalCapped?: boolean } | null>(null);
  const [error, setError] = useState("");
  const [text, setText] = useState(query);
  const [selected, setSelected] = useState(new Set<number>());
  const [reload, setReload] = useState(0);

  useEffect(() => {
    api.projects(org).then(setProjects).catch(() => {});
  }, [org]);

  useEffect(() => {
    let live = true;
    setError("");
    api
      .issues(org, { status, project, sort, query, offset })
      .then((d) => live && setData(d))
      .catch((e) => live && setError(e.message));
    return () => {
      live = false;
    };
  }, [org, status, project, sort, query, offset, reload]);
  useEffect(() => setSelected(new Set()), [org, status, project, sort, query, offset]);

  const toggle = (id: number) => setSelected((s) => {
    const n = new Set(s);
    if (n.has(id)) n.delete(id); else n.add(id);
    return n;
  });
  const bulk = async (change: IssueChange) => {
    setError("");
    try {
      await api.bulkUpdateIssues(org, [...selected], change);
      setSelected(new Set());
      setReload((n) => n + 1);
    } catch (e) { setError((e as Error).message); }
  };

  // Debounced search box.
  useEffect(() => {
    const t = setTimeout(() => text !== query && setQuery({ query: text, offset: "" }), 300);
    return () => clearTimeout(t);
  }, [text, query]);

  const pageSize = 50;
  return (
    <>
      <div className="page-head">
        <h1>Issues</h1>
      </div>

      <div className="filters">
        <div className="segmented" role="tablist">
          {STATUSES.map(([v, label]) => (
            <button key={v} role="tab" aria-selected={status === v} className={status === v ? "on" : ""}
              onClick={() => setQuery({ status: v === "unresolved" ? "" : v, offset: "" })}>
              {label}
            </button>
          ))}
        </div>
        <select aria-label="Project" value={project} onChange={(e) => setQuery({ project: e.target.value, offset: "" })}>
          <option value="">All projects</option>
          {projects.map((p) => <option key={p.id} value={p.slug}>{p.name}</option>)}
        </select>
        <select aria-label="Sort" value={sort} onChange={(e) => setQuery({ sort: e.target.value === "last_seen" ? "" : e.target.value })}>
          <option value="last_seen">Last seen</option>
          <option value="first_seen">First seen</option>
          <option value="count">Events</option>
        </select>
        <input className="search" type="search" placeholder="Search title or location" value={text} onChange={(e) => setText(e.target.value)} />
      </div>

      {error && <p className="error">{error}</p>}
      {data === null ? (
        <p className="muted">Loading issues…</p>
      ) : data.issues.length === 0 ? (
        projects.length === 0 ? (
          <Empty title="No projects yet">Create a project to get a DSN, then send your first error.</Empty>
        ) : (
          <Empty title={status === "unresolved" && !query ? "No unresolved issues 🎉" : "No matching issues"}>
            {status === "unresolved" && !query ? "Errors your apps send will show up here." : "Try a different filter."}
          </Empty>
        )
      ) : (
        <>
          {canEdit && selected.size > 0 && (
            <div className="card bulk-bar" role="toolbar" aria-label="Selected issues">
              <strong>{selected.size} selected</strong>
              <button className="small" onClick={() => bulk({ status: "resolved" })}>Resolve</button>
              <button className="ghost small" onClick={() => bulk({ status: "ignored", archive: { untilEscalating: true } })}>Archive until escalating</button>
              <button className="ghost small" onClick={() => bulk({ assignee: "me" })}>Assign to me</button>
              <select aria-label="Set priority" value="" onChange={(e) => e.target.value && bulk({ priority: e.target.value as Priority })}>
                <option value="">Set priority…</option>
                <option value="high">High</option><option value="medium">Medium</option><option value="low">Low</option>
              </select>
              <button className="link-btn small" onClick={() => setSelected(new Set())}>Clear</button>
            </div>
          )}
          <div className={`issue-list card flush${canEdit ? " selectable" : ""}`}>
            <div className="issue-row head">
              {canEdit && (
                <input type="checkbox" aria-label="Select all on this page" checked={selected.size === data.issues.length}
                  onChange={(e) => setSelected(e.target.checked ? new Set(data.issues.map((i) => i.id)) : new Set())} />
              )}
              <span>Issue</span>
              <span className="col-trend">Last 24h</span>
              <span className="col-num">Events</span>
            </div>
            {data.issues.map((is) => (
              <div key={is.id} className={`issue-row${selected.has(is.id) ? " selected" : ""}`}>
                {canEdit && <input type="checkbox" aria-label={`Select ${is.title}`} checked={selected.has(is.id)} onChange={() => toggle(is.id)} />}
              <a className="issue-link" {...linkProps(`${base(org)}/issues/${is.id}`)}>
                <div className="issue-main">
                  <div className="issue-title">
                    <Level level={is.level} />
                    <strong>{is.title}</strong>
                    {is.priority !== "medium" && <span className={`badge p-${is.priority}`}>{is.priority}</span>}
                    {is.regressedAt && is.status === "unresolved" && <span className="badge warn">Regressed</span>}
                    {is.status !== "unresolved" && <span className="badge">{is.status === "ignored" ? "archived" : is.status}</span>}
                    {is.assignee && (
                      <span className="assignee-chip" title={`Assigned to ${is.assignee.name || is.assignee.email}`}>
                        {(is.assignee.name || is.assignee.email).slice(0, 2)}
                      </span>
                    )}
                  </div>
                  <div className="issue-meta muted">
                    <span className="mono">{is.culprit || "—"}</span>
                    <span>{is.project}</span>
                    <span>Last <TimeAgo iso={is.lastSeen} /></span>
                    <span>First <TimeAgo iso={is.firstSeen} /></span>
                  </div>
                </div>
                <div className="col-trend"><Bars data={is.trend} label="Events per hour, last 24 hours" /></div>
                <div className="col-num">{formatCount(is.count)}</div>
              </a>
              </div>
            ))}
          </div>
          {data.total > pageSize && (
            <div className="pager">
              <span className="muted">{offset + 1}–{Math.min(offset + pageSize, data.total)} of {data.totalCapped ? `${data.total.toLocaleString()}+` : data.total.toLocaleString()}</span>
              <button className="ghost" disabled={offset === 0} onClick={() => setQuery({ offset: String(Math.max(0, offset - pageSize)) })}>Previous</button>
              <button className="ghost" disabled={offset + pageSize >= data.total} onClick={() => setQuery({ offset: String(offset + pageSize) })}>Next</button>
            </div>
          )}
        </>
      )}
    </>
  );
}
