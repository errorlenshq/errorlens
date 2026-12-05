import { FormEvent, useCallback, useEffect, useState } from "react";
import { ActivityEntry, api, Issue, IssueChange, Member, MergedIssue, Priority, SimilarIssue } from "../api";
import { base, linkProps, navigate } from "../router";
import { TimeAgo } from "../ui";

export const PRIORITIES: Priority[] = ["high", "medium", "low"];

// Archive choices: what the menu offers and the request each one sends.
const ARCHIVE: [string, IssueChange["archive"]][] = [
  ["Until it escalates", { untilEscalating: true }],
  ["For 1 hour", { forMinutes: 60 }],
  ["For 24 hours", { forMinutes: 1440 }],
  ["For 7 days", { forMinutes: 10080 }],
  ["Until 10 more events", { untilCount: 10 }],
  ["Until 100 more events", { untilCount: 100 }],
  ["Forever", {}],
];

/** statusText says what an issue's status means right now, e.g. "Archived until it escalates". */
export function statusText(i: Issue): string {
  if (i.status === "resolved") return i.resolvedInRelease ? `Resolved in the release after ${i.resolvedInRelease}` : "Resolved";
  if (i.status === "ignored") {
    const a = i.archive;
    const parts: string[] = [];
    if (a?.untilEscalating) parts.push("it escalates");
    if (a?.until) parts.push(new Date(a.until).toLocaleString());
    if (a?.untilTimesSeen != null) parts.push(`${(a.untilTimesSeen - i.count).toLocaleString()} more events`);
    return parts.length ? `Archived until ${parts.join(" or ")}` : "Archived";
  }
  return i.regressedAt ? "Unresolved (regressed)" : "Unresolved";
}

/** IssueControls: assignee, priority, resolve and archive. */
export function IssueControls({ org, issue, onChange, onError }: {
  org: string; issue: Issue; onChange: (i: Issue) => void; onError: (msg: string) => void;
}) {
  const [members, setMembers] = useState<Member[]>([]);
  useEffect(() => { api.members(org).then((m) => setMembers(m.members)).catch(() => setMembers([])); }, [org]);
  const change = async (c: IssueChange) => {
    try { onChange(await api.updateIssue(org, issue.id, c)); } catch (e) { onError((e as Error).message); }
  };

  return (
    <div className="actions issue-controls">
      <select aria-label="Assignee" value={issue.assignee?.id ?? ""} onChange={(e) => change({ assignee: e.target.value })}>
        <option value="">Unassigned</option>
        {members.map((m) => <option key={m.userId} value={m.userId}>{m.name || m.email}</option>)}
      </select>
      <select aria-label="Priority" className={`priority-select p-${issue.priority}`} value={issue.priority}
        onChange={(e) => change({ priority: e.target.value as Priority })}>
        {PRIORITIES.map((p) => <option key={p} value={p}>{p[0].toUpperCase() + p.slice(1)} priority</option>)}
      </select>
      {issue.status === "unresolved" ? (
        <>
          <button onClick={() => change({ status: "resolved" })}>Resolve</button>
          {issue.lastRelease && (
            <button className="ghost" title={`Events from ${issue.lastRelease} won't reopen it; a newer release will`}
              onClick={() => change({ status: "resolved", inNextRelease: true })}>Resolve in next release</button>
          )}
          <select aria-label="Archive" value="" onChange={(e) => {
            const choice = ARCHIVE[Number(e.target.value)];
            if (choice) change({ status: "ignored", archive: choice[1] });
          }}>
            <option value="" disabled>Archive…</option>
            {ARCHIVE.map(([label], n) => <option key={label} value={n}>{label}</option>)}
          </select>
        </>
      ) : (
        <button className="ghost" onClick={() => change({ status: "unresolved" })}>
          {issue.status === "resolved" ? "Unresolve" : "Unarchive"}
        </button>
      )}
    </div>
  );
}

/** duration: 60 -> "1 hour", 1440 -> "24 hours", 10080 -> "7 days". */
export function duration(min: number): string {
  const plural = (n: number, u: string) => `${n} ${u}${n === 1 ? "" : "s"}`;
  if (min % 1440 === 0 && min >= 2880) return plural(min / 1440, "day");
  if (min % 60 === 0) return plural(min / 60, "hour");
  return plural(min, "minute");
}

function describe(e: ActivityEntry, members: Map<string, string>): string {
  const d = e.data as Record<string, unknown>;
  switch (e.kind) {
    case "status": {
      if (d.status === "resolved" && d.inCommit) return `resolved it in commit ${String(d.inCommit).slice(0, 7)}${d.release ? ` (${d.release})` : ""}`;
      if (d.status === "resolved") return d.inNextRelease ? `resolved it in the release after ${d.inNextRelease}` : "resolved it";
      if (d.status === "unresolved") return "marked it unresolved";
      const until: string[] = [];
      if (d.untilEscalating) until.push("it escalates");
      if (d.untilCount) until.push(`${d.untilCount} more events`);
      const span = d.forMinutes ? ` for ${duration(Number(d.forMinutes))}` : "";
      if (!until.length) return `archived it${span || " for good"}`;
      return `archived it${span}${span ? ", or" : ""} until ${until.join(" or ")}`;
    }
    case "assigned":
      if (!d.assignee) return "unassigned it";
      return `assigned it to ${members.get(String(d.assignee)) ?? "a former member"}${d.rule ? ` (ownership rule, line ${d.rule})` : ""}`;
    case "priority":
      return `changed priority from ${d.from} to ${d.to}`;
    case "regression":
      return d.release ? `It came back in ${d.release}` : "It came back after being resolved";
    case "unarchived":
      return d.reason === "escalating" ? "It escalated and was unarchived"
        : d.reason === "count" ? "It reached its event count and was unarchived" : "Its archive time was up";
    case "merged": {
      const n = Number(d.count ?? 0);
      return `merged ${n === 1 ? "an issue" : `${n} issues`} into this one`;
    }
    case "linked":
      return `linked ${d.externalId || d.url}`;
    case "unmerged":
      return d.from ? `split this out of issue #${d.from}` : `split "${d.title ?? "an issue"}" back out (${d.events ?? 0} ${d.events === 1 ? "event" : "events"})`;
  }
  return e.kind;
}

/** Activity: the issue's timeline and comments. */
export function Activity({ org, issueId, canComment, me, isAdmin, refreshKey }: {
  org: string; issueId: number; canComment: boolean; me: string; isAdmin: boolean; refreshKey: unknown;
}) {
  const [entries, setEntries] = useState<ActivityEntry[] | null>(null);
  const [members, setMembers] = useState(new Map<string, string>());
  const [text, setText] = useState("");
  const [editing, setEditing] = useState<{ id: number; text: string } | null>(null);
  const [error, setError] = useState("");
  const load = useCallback(() => { api.issueActivity(org, issueId).then(setEntries).catch((e) => setError(e.message)); }, [org, issueId]);
  useEffect(load, [load, refreshKey]);
  useEffect(() => {
    api.members(org).then((m) => setMembers(new Map(m.members.map((x) => [x.userId, x.name || x.email])))).catch(() => {});
  }, [org]);

  const run = async (fn: () => Promise<unknown>) => {
    setError("");
    try { await fn(); load(); } catch (e) { setError((e as Error).message); }
  };
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (text.trim()) run(async () => { await api.addComment(org, issueId, text); setText(""); });
  };

  return (
    <section className="card activity">
      <h2>Activity</h2>
      {entries?.length === 0 && <p className="muted small">Nothing yet. Assignments, status changes, regressions and comments show up here.</p>}
      <ol className="timeline">
        {entries?.map((e) => (
          <li key={e.id} className={`timeline-item ${e.kind}`}>
            <div className="timeline-head">
              <strong>{e.user ? (e.user.name || e.user.email) : "ErrorLens"}</strong>{" "}
              {e.kind === "comment" ? <span className="muted">commented</span> : <span>{describe(e, members)}</span>}
              <span className="muted small"> · <TimeAgo iso={e.createdAt} />{e.editedAt ? " · edited" : ""}</span>
              {e.kind === "comment" && (e.user?.id === me || isAdmin) && editing?.id !== e.id && (
                <span className="timeline-actions">
                  {e.user?.id === me && <button className="link-btn small" onClick={() => setEditing({ id: e.id, text: String(e.data.text) })}>Edit</button>}
                  <button className="link-btn small" onClick={() => confirm("Delete this comment?") && run(() => api.deleteComment(org, issueId, e.id))}>Delete</button>
                </span>
              )}
            </div>
            {e.kind === "comment" && (editing?.id === e.id ? (
              <form className="comment-form" onSubmit={(ev) => { ev.preventDefault(); run(async () => { await api.editComment(org, issueId, e.id, editing.text); setEditing(null); }); }}>
                <textarea rows={3} autoFocus aria-label="Edit comment"
                  onFocus={(ev) => { const n = ev.currentTarget.value.length; ev.currentTarget.setSelectionRange(n, n); }} value={editing.text} onChange={(ev) => setEditing({ id: e.id, text: ev.target.value })} />
                <div className="row"><button className="small">Save</button><button type="button" className="ghost small" onClick={() => setEditing(null)}>Cancel</button></div>
              </form>
            ) : <p className="comment-text">{String(e.data.text)}</p>)}
          </li>
        ))}
      </ol>
      {canComment && (
        <form className="comment-form" onSubmit={submit}>
          <textarea rows={3} placeholder="Add a comment: what you found, a link to the fix…" value={text} maxLength={10000}
            onChange={(e) => setText(e.target.value)} aria-label="Comment" />
          <button disabled={!text.trim()}>Comment</button>
        </form>
      )}
      {error && <p className="error">{error}</p>}
    </section>
  );
}

/** MergedIssues: the issues merged into this one, each of which can be split back out. */
export function MergedIssues({ org, issueId, canEdit, refreshKey, onUnmerged }: {
  org: string; issueId: number; canEdit: boolean; refreshKey: unknown; onUnmerged: () => void;
}) {
  const [list, setList] = useState<MergedIssue[]>([]);
  const [error, setError] = useState("");
  const load = useCallback(() => { api.mergedIssues(org, issueId).then(setList).catch(() => setList([])); }, [org, issueId]);
  useEffect(load, [load, refreshKey]);
  if (list.length === 0) return null;

  const unmerge = async (m: MergedIssue) => {
    if (!confirm(`Split "${m.title}" back out into its own issue, with its events?`)) return;
    setError("");
    try { await api.unmergeIssue(org, issueId, m.id); load(); onUnmerged(); } catch (e) { setError((e as Error).message); }
  };
  return (
    <section className="card merged-issues">
      <h2>Merged issues</h2>
      <p className="muted small">New events of these go to this issue.</p>
      <ul>
        {list.map((m) => (
          <li key={m.id}>
            <div className="merged-title" title={m.title}>{m.title}</div>
            <div className="muted small">
              <span className="mono">{m.culprit || "—"}</span> · {m.count.toLocaleString()} {m.count === 1 ? "event" : "events"} when merged
              {canEdit && <> · <button className="link-btn small" onClick={() => unmerge(m)}>Unmerge</button></>}
            </div>
          </li>
        ))}
      </ul>
      {error && <p className="error small">{error}</p>}
    </section>
  );
}

const REASONS: Record<SimilarIssue["reasons"][number], string> = { stack: "same stack", location: "same location", type: "same error type" };

/** SimilarIssues: issues that look like this one, which can be merged into it. */
export function SimilarIssues({ org, issueId, canEdit, refreshKey }: { org: string; issueId: number; canEdit: boolean; refreshKey: unknown }) {
  const [list, setList] = useState<SimilarIssue[]>([]);
  const [error, setError] = useState("");
  useEffect(() => { api.similarIssues(org, issueId).then(setList).catch(() => setList([])); }, [org, issueId, refreshKey]);
  if (list.length === 0) return null;

  const merge = async (s: SimilarIssue) => {
    if (!confirm(`Merge "${s.title}" with this issue? Their events and comments go to the one with more events; you can unmerge later.`)) return;
    setError("");
    try {
      const r = await api.mergeIssues(org, [issueId, s.id]);
      if (r.id !== issueId) navigate(`${base(org)}/issues/${r.id}`);
      else setList((l) => l.filter((x) => x.id !== s.id));
    } catch (e) { setError((e as Error).message); }
  };
  return (
    <section className="card similar-issues">
      <h2>Similar issues</h2>
      <ul>
        {list.map((s) => (
          <li key={s.id}>
            <a className="merged-title link" title={s.title} {...linkProps(`${base(org)}/issues/${s.id}`)}>{s.title}</a>
            <div className="muted small">
              {s.reasons.map((r) => REASONS[r]).join(", ")} · {s.count.toLocaleString()} {s.count === 1 ? "event" : "events"}
              {s.status !== "unresolved" && <> · {s.status === "ignored" ? "archived" : s.status}</>}
              {canEdit && <> · <button className="link-btn small" onClick={() => merge(s)}>Merge</button></>}
            </div>
          </li>
        ))}
      </ul>
      {error && <p className="error small">{error}</p>}
    </section>
  );
}
