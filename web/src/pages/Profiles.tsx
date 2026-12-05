import { useEffect, useMemo, useState } from "react";
import { api, FlameNode, Project, ProfileFunction, ProfileRow } from "../api";
import { base, linkProps, setQuery } from "../router";
import { Empty, TimeAgo } from "../ui";
import { ms } from "./Performance";

const PERIODS = [["24h", "24 hours"], ["7d", "7 days"], ["30d", "30 days"]] as const;
const ROW = 20;

type Box = { node: FlameNode; depth: number; x: number; w: number; path: string };

/** Lays the tree out as an icicle: the root on top, children under their parent, widths by time. */
function layout(root: FlameNode, minShare: number): { boxes: Box[]; depth: number } {
  const boxes: Box[] = [];
  let maxDepth = 0;
  const walk = (n: FlameNode, depth: number, x: number, w: number, path: string) => {
    if (w < minShare) return;
    boxes.push({ node: n, depth, x, w, path });
    maxDepth = Math.max(maxDepth, depth);
    let cx = x;
    for (const [i, c] of (n.children || []).entries()) {
      const cw = n.totalMs > 0 ? (c.totalMs / n.totalMs) * w : 0;
      walk(c, depth + 1, cx, cw, `${path}/${i}`);
      cx += cw;
    }
  };
  walk(root, 0, 0, 1, "");
  return { boxes, depth: maxDepth + 1 };
}

function find(root: FlameNode, path: string): FlameNode {
  let n = root;
  for (const i of path.split("/").filter(Boolean)) n = n.children?.[Number(i)] || n;
  return n;
}

export function FlameGraph({ tree }: { tree: FlameNode }) {
  const [focus, setFocus] = useState("");
  const [hover, setHover] = useState<FlameNode | null>(null);
  const [search, setSearch] = useState("");
  const root = useMemo(() => find(tree, focus), [tree, focus]);
  const { boxes, depth } = useMemo(() => layout(root, 0.002), [root]);
  const match = search.trim().toLowerCase();
  const total = tree.totalMs;
  const shown = hover || root;
  return (
    <div className="flame">
      <div className="filters">
        {focus && <button className="small ghost" onClick={() => setFocus("")}>Reset zoom</button>}
        <input aria-label="Highlight functions" placeholder="Highlight function…" value={search} onChange={(e) => setSearch(e.target.value)} />
        <span className="muted small flame-info">
          <strong className="mono">{shown.name}</strong>{shown.package ? <span className="mono"> · {shown.package}{shown.line ? `:${shown.line}` : ""}</span> : null}
          {" "}— {ms(shown.totalMs)} ({total ? ((100 * shown.totalMs) / total).toFixed(1) : 0}%), own time {ms(shown.selfMs)}
        </span>
      </div>
      <div className="flame-canvas" style={{ height: depth * ROW }} onMouseLeave={() => setHover(null)}>
        {boxes.map((b) => {
          const hit = match && b.node.name.toLowerCase().includes(match);
          return (
            <button key={b.path} className={`flame-box${b.node.inApp ? " app" : ""}${hit ? " hit" : ""}${match && !hit ? " dim" : ""}`}
              style={{ left: `${b.x * 100}%`, width: `${b.w * 100}%`, top: b.depth * ROW }}
              title={`${b.node.name}${b.node.package ? ` (${b.node.package})` : ""} — ${ms(b.node.totalMs)}`}
              onMouseEnter={() => setHover(b.node)}
              onClick={() => setFocus(focus + b.path)}>
              {b.w > 0.03 ? b.node.name : ""}
            </button>
          );
        })}
      </div>
      <p className="muted small">Wider boxes took more time. Your code is highlighted; click a box to zoom in.</p>
    </div>
  );
}

export function ProfileDetailPage({ org, id }: { org: string; id: string }) {
  const [data, setData] = useState<{ profile: ProfileRow; tree: FlameNode } | null>(null);
  const [error, setError] = useState("");
  useEffect(() => { api.profile(org, id).then(setData).catch((e) => setError(e.message)); }, [org, id]);
  if (error) return <p className="error">{error}</p>;
  if (!data) return <p className="muted">Loading…</p>;
  const p = data.profile;
  return (
    <>
      <p><a className="link" {...linkProps(`${base(org)}/performance?view=profiles`)}>← Profiles</a></p>
      <div className="page-head">
        <h1>{p.transaction || "Profile"}</h1>
        <span className="muted"><TimeAgo iso={p.start} /> · {ms(p.durationMs)} · {p.samples} samples · {p.platform}</span>
      </div>
      <p className="muted small">
        {p.release && <>Release <span className="mono">{p.release}</span> · </>}{p.environment} · {p.project}
        {p.traceId && <> · <a className="link" {...linkProps(`${base(org)}/traces/${p.traceId}`)}>View trace</a></>}
      </p>
      <div className="card"><FlameGraph tree={data.tree} /></div>
    </>
  );
}

/** Performance → Profiles: the functions that take the most time, and recent profiles. */
export function ProfilesView({ org, search, projects }: { org: string; search: string; projects: Project[] }) {
  const p = new URLSearchParams(search);
  const period = p.get("period") || "7d";
  const project = p.get("project") || "";
  const transaction = p.get("transaction") || "";
  const all = p.get("all") === "1";
  const [fns, setFns] = useState<ProfileFunction[] | null>(null);
  const [rows, setRows] = useState<ProfileRow[] | null>(null);
  const [error, setError] = useState("");
  useEffect(() => {
    let live = true;
    setFns(null);
    setRows(null);
    const f = { period, project: project || undefined, transaction: transaction || undefined };
    Promise.all([api.profileFunctions(org, { ...f, inApp: all ? undefined : "1" }), api.profiles(org, f)])
      .then(([a, b]) => { if (live) { setFns(a); setRows(b); } }).catch((e) => live && setError(e.message));
    return () => { live = false; };
  }, [org, period, project, transaction, all]);

  const filters = (
    <div className="filters">
      <div className="segmented">
        {PERIODS.map(([v, l]) => <button key={v} className={period === v ? "on" : ""} onClick={() => setQuery({ period: v === "7d" ? "" : v })}>{l}</button>)}
      </div>
      <select aria-label="Project" value={project} onChange={(e) => setQuery({ project: e.target.value })}>
        <option value="">All projects</option>
        {projects.map((x) => <option key={x.id} value={x.slug}>{x.name}</option>)}
      </select>
      {transaction && <button className="small ghost" onClick={() => setQuery({ transaction: "" })}>{transaction} ✕</button>}
      <label className="inline small"><input type="checkbox" checked={all} onChange={(e) => setQuery({ all: e.target.checked ? "1" : "" })} /> Include libraries</label>
    </div>
  );
  if (error) return <>{filters}<p className="error">{error}</p></>;
  if (!fns || !rows) return <>{filters}<p className="muted">Loading…</p></>;
  if (rows.length === 0 && fns.length === 0) {
    return (
      <>
        {filters}
        <Empty title="No profiles yet">
          Profiles come from SDKs with profiling on, for example <code>errorlens.init(..., traces_sample_rate=0.1, profiles_sample_rate=1.0)</code> in Python.{" "}
          <a className="link" href="https://errorlens.io/docs/profiling/" target="_blank" rel="noreferrer">How to turn it on</a>
        </Empty>
      </>
    );
  }
  return (
    <>
      {filters}
      <div className="card">
        <h2>Slowest functions</h2>
        <table className="kv">
          <thead><tr><th>Function</th><th className="num-col">Own time</th><th className="num-col">Per profile</th><th className="num-col">Total time</th><th className="num-col">Profiles</th><th /></tr></thead>
          <tbody>
            {fns.map((f) => (
              <tr key={f.function + "\u0000" + f.package}>
                <td><span className="mono">{f.function}</span><div className="muted small mono">{f.package}{f.inApp ? "" : " (library)"}</div></td>
                <td className="num-col">{ms(f.selfMs)}</td>
                <td className="num-col">{ms(f.avgSelfMs)}</td>
                <td className="num-col">{ms(f.totalMs)}</td>
                <td className="num-col">{f.profiles}</td>
                <td>{f.worstProfile && <a className="link small" {...linkProps(`${base(org)}/profiles/${f.worstProfile}`)}>Slowest</a>}</td>
              </tr>
            ))}
          </tbody>
        </table>
        <p className="muted small">Own time is time spent in the function itself, not in what it calls.</p>
      </div>
      <div className="card">
        <h2>Recent profiles</h2>
        <table className="kv">
          <thead><tr><th>Transaction</th><th>When</th><th className="num-col">Duration</th><th>Release</th></tr></thead>
          <tbody>
            {rows.map((r) => (
              <tr key={r.id}>
                <td>
                  <a className="link" {...linkProps(`${base(org)}/profiles/${r.id}`)}>{r.transaction || "(no transaction)"}</a>
                  {!transaction && r.transaction && <button className="link-btn muted small" onClick={() => setQuery({ transaction: r.transaction })}> only this</button>}
                </td>
                <td className="small"><TimeAgo iso={r.start} /></td>
                <td className="num-col">{ms(r.durationMs)}</td>
                <td className="mono small">{r.release || "—"}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </>
  );
}
