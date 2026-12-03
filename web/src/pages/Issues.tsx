import { FormEvent, useEffect, useState } from "react";
import { api, Issue, IssueChange, Priority, Project, SavedSearch } from "../api";
import { linkProps, navigate, setQuery, base } from "../router";
import { Bars, Empty, formatCount, Level, TimeAgo } from "../ui";

const STATUSES = [
  ["unresolved", "Unresolved"],
  ["resolved", "Resolved"],
  ["ignored", "Archived"],
  ["all", "All"],
] as const;

const SORTS = [
  ["last_seen", "Last seen"],
  ["first_seen", "First seen"],
  ["count", "Events"],
  ["users", "Users"],
  ["priority", "Priority"],
] as const;

export function IssuesPage({ org, search, canEdit, isAdmin }: { org: string; search: string; canEdit: boolean; isAdmin: boolean }) {
  const params = new URLSearchParams(search);
  const status = params.get("status") || "unresolved";
  const project = params.get("project") || "";
  const environment = params.get("environment") || "";
  const sort = params.get("sort") || "last_seen";
  const query = params.get("query") || "";
  const offset = Number(params.get("offset") || 0);
  // a status in the search (is:resolved) wins over the tabs, so none of them is shown as chosen
  const queryStatus = /(^|\s)!?is:(\[[^\]]*)?(unresolved|resolved|archived|ignored)/i.test(query);

  const [projects, setProjects] = useState<Project[]>([]);
  const [environments, setEnvironments] = useState<string[]>([]);
  const [data, setData] = useState<{ issues: Issue[]; total: number; totalCapped?: boolean } | null>(null);
  const [error, setError] = useState("");
  const [text, setText] = useState(query);
  const [selected, setSelected] = useState(new Set<number>());
  const [reload, setReload] = useState(0);

  useEffect(() => {
    api.projects(org).then(setProjects).catch(() => {});
    api.environments(org).then(setEnvironments).catch(() => {});
  }, [org]);

  useEffect(() => {
    let live = true;
    setError("");
    api
      .issues(org, { status, project, environment, sort, query, offset })
      .then((d) => live && setData(d))
      .catch((e) => live && setError(e.message));
    return () => {
      live = false;
    };
  }, [org, status, project, environment, sort, query, offset, reload]);
  useEffect(() => setSelected(new Set()), [org, status, project, environment, sort, query, offset]);
  useEffect(() => setText(query), [query]);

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

  const merge = async () => {
    if (!confirm(`Merge these ${selected.size} issues into one? Their events and comments go to the issue with the most events; you can split them out again.`)) return;
    setError("");
    try {
      const r = await api.mergeIssues(org, [...selected]);
      setSelected(new Set());
      navigate(`${base(org)}/issues/${r.id}`);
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
            <button key={v} role="tab" aria-selected={!queryStatus && status === v} className={!queryStatus && status === v ? "on" : ""}
              title={queryStatus ? "Your search chooses the status" : undefined}
              onClick={() => setQuery({ status: v === "unresolved" ? "" : v, offset: "" })}>
              {label}
            </button>
          ))}
        </div>
        <select aria-label="Project" value={project} onChange={(e) => setQuery({ project: e.target.value, offset: "" })}>
          <option value="">All projects</option>
          {projects.map((p) => <option key={p.id} value={p.slug}>{p.name}</option>)}
        </select>
        {environments.length > 0 && (
          <select aria-label="Environment" value={environment} onChange={(e) => setQuery({ environment: e.target.value, offset: "" })}>
            <option value="">All environments</option>
            {environments.map((e) => <option key={e} value={e}>{e}</option>)}
          </select>
        )}
        <select aria-label="Sort" value={sort} onChange={(e) => setQuery({ sort: e.target.value === "last_seen" ? "" : e.target.value })}>
          {SORTS.map(([v, label]) => <option key={v} value={v}>{label}</option>)}
        </select>
        <input className="search" type="search" aria-label="Search issues" placeholder="Search: text, or level:error release:2.4.* assigned:me"
          value={text} onChange={(e) => setText(e.target.value)} />
        <SavedSearches org={org} query={query} sort={sort} isAdmin={isAdmin} />
      </div>
      <SearchHelp />

      {error && <p className="error">{error}</p>}
      {data === null ? (
        <p className="muted">Loading issues…</p>
      ) : data.issues.length === 0 ? (
        projects.length === 0 ? (
          <Empty title="No projects yet">Create a project to get a DSN, then send your first error.</Empty>
        ) : (
          <Empty title={status === "unresolved" && !query && !environment ? "No unresolved issues 🎉" : "No matching issues"}>
            {status === "unresolved" && !query && !environment ? "Errors your apps send will show up here." : "Try a different filter."}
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
              {selected.size > 1 && <button className="ghost small" onClick={merge}>Merge</button>}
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
              <span className="col-num col-users">Users</span>
            </div>
            {data.issues.map((is) => (
              <div key={is.id} className={`issue-row${selected.has(is.id) ? " selected" : ""}`}>
                {canEdit && <input type="checkbox" aria-label={`Select ${is.title}`} checked={selected.has(is.id)} onChange={() => toggle(is.id)} />}
              <a className="issue-link" {...linkProps(`${base(org)}/issues/${is.id}`)}>
                <div className="issue-main">
                  <div className="issue-title">
                    <Level level={is.level} />
                    <strong>{is.title}</strong>
                    {is.category === "performance" && <span className="badge perf" title="Found in traces: slow, not failing">Performance</span>}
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
                <div className="col-num col-users" title={`${is.userCount.toLocaleString()} users affected`}>{formatCount(is.userCount)}</div>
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

/** SavedSearches: open a saved search, save the current one, or delete one. */
function SavedSearches({ org, query, sort, isAdmin }: { org: string; query: string; sort: string; isAdmin: boolean }) {
  const [list, setList] = useState<SavedSearch[]>([]);
  const [saving, setSaving] = useState(false);
  const [name, setName] = useState("");
  const [shared, setShared] = useState(false);
  const [error, setError] = useState("");
  const load = () => api.savedSearches(org).then(setList).catch(() => setList([]));
  useEffect(() => { load(); }, [org]); // eslint-disable-line react-hooks/exhaustive-deps

  const current = list.find((s) => s.query === query && s.sort === sort);
  const open = (id: string) => {
    const s = list.find((x) => x.id === id);
    if (s) setQuery({ query: s.query, sort: s.sort === "last_seen" ? "" : s.sort, offset: "" });
  };
  const save = async (e: FormEvent) => {
    e.preventDefault();
    setError("");
    try {
      await api.saveSearch(org, { name, query, sort, shared });
      setSaving(false); setName(""); setShared(false);
      load();
    } catch (err) { setError((err as Error).message); }
  };
  const remove = async () => {
    if (!current || !confirm(`Delete the saved search "${current.name}"?`)) return;
    try { await api.deleteSavedSearch(org, current.id); load(); } catch (err) { setError((err as Error).message); }
  };

  return (
    <div className="saved-searches">
      {list.length > 0 && (
        <select aria-label="Saved searches" value={current?.id ?? ""} onChange={(e) => open(e.target.value)}>
          <option value="" disabled>Saved searches…</option>
          {list.some((s) => !s.shared) && (
            <optgroup label="Mine">{list.filter((s) => !s.shared).map((s) => <option key={s.id} value={s.id}>{s.name}</option>)}</optgroup>
          )}
          {list.some((s) => s.shared) && (
            <optgroup label="Organization">{list.filter((s) => s.shared).map((s) => <option key={s.id} value={s.id}>{s.name}</option>)}</optgroup>
          )}
        </select>
      )}
      {current && (current.mine || isAdmin) && <button className="link-btn small" onClick={remove}>Delete</button>}
      {!current && query && !saving && <button className="ghost small" onClick={() => setSaving(true)}>Save search</button>}
      {saving && (
        <form className="save-search" onSubmit={save}>
          <input aria-label="Name" placeholder="Name" value={name} maxLength={80} autoFocus onChange={(e) => setName(e.target.value)} />
          {isAdmin && (
            <label className="check small"><input type="checkbox" checked={shared} onChange={(e) => setShared(e.target.checked)} /> Share with the organization</label>
          )}
          <button className="small" disabled={!name.trim()}>Save</button>
          <button type="button" className="link-btn small" onClick={() => { setSaving(false); setError(""); }}>Cancel</button>
        </form>
      )}
      {error && <span className="error small">{error}</span>}
    </div>
  );
}

const HELP: [string, string][] = [
  ["is:unresolved", "status: unresolved, resolved, archived; also regressed, assigned, unassigned"],
  ["assigned:me", "assigned to you, to an email, or assigned:none"],
  ["level:error", "error, fatal, warning, info, debug"],
  ["priority:high", "high, medium or low"],
  ["category:performance", "slow patterns found in traces; category:error for errors"],
  ["release:2.4.*", "seen in a release; * matches anything"],
  ["environment:production", "seen in an environment (env: for short)"],
  ["browser:Chrome", "any tag, as key:value"],
  ["user.email:ann@example.com", "affected user: user.id, user.email, user.username, user.ip"],
  ["times_seen:>100", "event count, with >, <, >=, <="],
  ["users:>10", "users affected"],
  ["age:-24h", "first seen in the last 24 hours; +7d is longer ago; last_seen: too"],
  ["!level:warning", "! in front of a filter excludes it"],
  ["level:[error,fatal]", "any of a list"],
];

function SearchHelp() {
  return (
    <details className="search-help">
      <summary className="muted small">Search syntax</summary>
      <dl>
        {HELP.map(([ex, what]) => (
          <div key={ex} className="help-row">
            <dt className="mono"><button type="button" className="link-btn" onClick={() => setQuery({ query: ex, offset: "" })}>{ex}</button></dt>
            <dd className="muted">{what}</dd>
          </div>
        ))}
      </dl>
      <p className="muted small">Combine filters with spaces; words without a colon search the title and location. Quote values with spaces: release:"web 1.0".</p>
    </details>
  );
}
