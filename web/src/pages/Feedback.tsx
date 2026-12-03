import { useEffect, useState } from "react";
import { api, FeedbackItem } from "../api";
import { base, linkProps, setQuery } from "../router";
import { Empty, TimeAgo } from "../ui";

const STATUSES = [["new", "New"], ["resolved", "Resolved"], ["spam", "Spam"], ["all", "All"]] as const;

/** FeedbackPage lists what users wrote in feedback widgets and crash-report forms. */
export function FeedbackPage({ org, search, canEdit, isAdmin }: { org: string; search: string; canEdit: boolean; isAdmin: boolean }) {
  const params = new URLSearchParams(search);
  const status = params.get("status") || "new";
  const project = params.get("project") || "";
  const query = params.get("query") || "";
  const offset = Number(params.get("offset") || 0);
  const [data, setData] = useState<{ feedback: FeedbackItem[]; total: number } | null>(null);
  const [text, setText] = useState(query);
  const [error, setError] = useState("");
  const [reload, setReload] = useState(0);

  useEffect(() => {
    setError("");
    api.feedback(org, { status, project, query, offset }).then(setData).catch((e) => setError(e.message));
  }, [org, status, project, query, offset, reload]);
  useEffect(() => {
    const t = setTimeout(() => text !== query && setQuery({ query: text, offset: "" }), 300);
    return () => clearTimeout(t);
  }, [text, query]);

  const act = async (fn: () => Promise<unknown>) => {
    setError("");
    try { await fn(); setReload((n) => n + 1); } catch (e) { setError((e as Error).message); }
  };

  return (
    <>
      <div className="page-head"><h1>User feedback</h1></div>
      <div className="filters">
        <div className="segmented" role="tablist">
          {STATUSES.map(([v, label]) => (
            <button key={v} role="tab" aria-selected={status === v} className={status === v ? "on" : ""}
              onClick={() => setQuery({ status: v === "new" ? "" : v, offset: "" })}>{label}</button>
          ))}
        </div>
        <input className="search" type="search" aria-label="Search feedback" placeholder="Search message, name or email"
          value={text} onChange={(e) => setText(e.target.value)} />
      </div>
      {error && <p className="error">{error}</p>}
      {data === null ? <p className="muted">Loading…</p> : data.feedback.length === 0 ? (
        <Empty title={status === "new" && !query ? "No new feedback" : "No matching feedback"}>
          Add the feedback widget or the crash-report form to your app to hear from users. See the docs on user feedback.
        </Empty>
      ) : (
        <>
          <ul className="feedback-list">
            {data.feedback.map((f) => (
              <FeedbackCard key={f.id} org={org} f={f} canEdit={canEdit} isAdmin={isAdmin}
                onStatus={(s) => act(() => api.setFeedbackStatus(org, f.id, s))}
                onDelete={() => confirm("Delete this feedback for good?") && act(() => api.deleteFeedback(org, f.id))} />
            ))}
          </ul>
          {data.total > 50 && (
            <div className="pager">
              <span className="muted">{offset + 1}–{Math.min(offset + 50, data.total)} of {data.total.toLocaleString()}</span>
              <button className="ghost" disabled={offset === 0} onClick={() => setQuery({ offset: String(Math.max(0, offset - 50)) })}>Previous</button>
              <button className="ghost" disabled={offset + 50 >= data.total} onClick={() => setQuery({ offset: String(offset + 50) })}>Next</button>
            </div>
          )}
        </>
      )}
    </>
  );
}

export function FeedbackCard({ org, f, canEdit, isAdmin, onStatus, onDelete, compact }: {
  org: string; f: FeedbackItem; canEdit: boolean; isAdmin: boolean; compact?: boolean;
  onStatus?: (s: FeedbackItem["status"]) => void; onDelete?: () => void;
}) {
  const who = f.name || f.email || "Anonymous";
  return (
    <li className="card feedback-item">
      <div className="feedback-head">
        <strong>{who}</strong>
        {f.email && f.name && <span className="muted"> · {f.email}</span>}
        <span className="muted small"> · <TimeAgo iso={f.receivedAt} /> · {f.project}{f.source !== "api" ? ` · ${f.source === "widget" ? "widget" : "crash report"}` : ""}</span>
        {f.status !== "new" && <span className="badge">{f.status}</span>}
      </div>
      <p className="feedback-message">{f.message}</p>
      <div className="muted small feedback-meta">
        {f.url && <span className="mono ellipsis" title={f.url}>{f.url}</span>}
        {f.release && <span>{f.release}</span>}
        {!compact && f.issueId && f.issueTitle && (
          <a className="link" {...linkProps(`${base(org)}/issues/${f.issueId}`)}>{f.issueTitle}</a>
        )}
      </div>
      {(canEdit || isAdmin) && onStatus && (
        <div className="row">
          {canEdit && f.status !== "resolved" && <button className="ghost small" onClick={() => onStatus("resolved")}>Resolve</button>}
          {canEdit && f.status !== "spam" && <button className="ghost small" onClick={() => onStatus("spam")}>Spam</button>}
          {canEdit && f.status !== "new" && <button className="ghost small" onClick={() => onStatus("new")}>Mark new</button>}
          {isAdmin && onDelete && <button className="link-btn small" onClick={onDelete}>Delete</button>}
        </div>
      )}
    </li>
  );
}

/** IssueFeedback: what users said about this issue's errors. */
export function IssueFeedback({ org, issueId }: { org: string; issueId: number }) {
  const [list, setList] = useState<FeedbackItem[]>([]);
  useEffect(() => { api.issueFeedback(org, issueId).then(setList).catch(() => setList([])); }, [org, issueId]);
  if (list.length === 0) return null;
  return (
    <section className="card">
      <h2>User feedback ({list.length})</h2>
      <ul className="feedback-list compact">
        {list.map((f) => <FeedbackCard key={f.id} org={org} f={f} canEdit={false} isAdmin={false} compact />)}
      </ul>
    </section>
  );
}
