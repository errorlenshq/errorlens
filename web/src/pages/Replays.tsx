import { useEffect, useRef, useState } from "react";
import { Replayer } from "@rrweb/replay";
import "@rrweb/replay/dist/style.css";
import { api, Project, Replay } from "../api";
import { base, linkProps, setQuery } from "../router";
import { Empty, TimeAgo } from "../ui";

const PERIODS = [["24h", "24 hours"], ["7d", "7 days"], ["30d", "30 days"], ["90d", "90 days"]] as const;

export function duration(msTotal: number): string {
  const s = Math.max(0, Math.round(msTotal / 1000));
  const h = Math.floor(s / 3600), m = Math.floor((s % 3600) / 60), sec = s % 60;
  return h ? `${h}:${String(m).padStart(2, "0")}:${String(sec).padStart(2, "0")}` : `${m}:${String(sec).padStart(2, "0")}`;
}

function who(r: Replay): string {
  return r.userEmail || (r.userId ? `user ${r.userId}` : r.userIp || "Anonymous");
}

function path(u: string): string {
  try { const x = new URL(u); return x.pathname + x.search; } catch { return u; }
}

export function ReplaysPage({ org, search }: { org: string; search: string }) {
  const p = new URLSearchParams(search);
  const period = p.get("period") || "7d";
  const project = p.get("project") || "";
  const query = p.get("query") || "";
  const errors = p.get("errors") || "";
  const [projects, setProjects] = useState<Project[]>([]);
  const [rows, setRows] = useState<Replay[] | null>(null);
  const [error, setError] = useState("");
  const [text, setText] = useState(query);
  useEffect(() => { api.projects(org).then(setProjects).catch(() => {}); }, [org]);
  useEffect(() => {
    let live = true;
    setRows(null);
    api.replays(org, { period, project: project || undefined, query: query || undefined, errors: errors || undefined })
      .then((r) => live && setRows(r)).catch((e) => live && setError(e.message));
    return () => { live = false; };
  }, [org, period, project, query, errors]);

  return (
    <>
      <div className="page-head"><h1>Replays</h1></div>
      <div className="filters">
        <div className="segmented">
          {PERIODS.map(([v, l]) => <button key={v} className={period === v ? "on" : ""} onClick={() => setQuery({ period: v === "7d" ? "" : v })}>{l}</button>)}
        </div>
        <select aria-label="Project" value={project} onChange={(e) => setQuery({ project: e.target.value })}>
          <option value="">All projects</option>
          {projects.map((x) => <option key={x.id} value={x.slug}>{x.name}</option>)}
        </select>
        <label className="inline small"><input type="checkbox" checked={errors === "1"} onChange={(e) => setQuery({ errors: e.target.checked ? "1" : "" })} /> With errors</label>
        <form onSubmit={(e) => { e.preventDefault(); setQuery({ query: text.trim() }); }}>
          <input aria-label="Search replays" placeholder="User or URL" value={text} onChange={(e) => setText(e.target.value)} />
        </form>
      </div>
      {error && <p className="error">{error}</p>}
      {!rows ? <p className="muted">Loading…</p> : rows.length === 0 ? (
        <Empty title="No replays">
          Replays come from the browser SDK with replay recording turned on. Text and inputs are masked in the browser before anything is sent.{" "}
          <a className="link" href="https://errorlens.io/docs/session-replay/" target="_blank" rel="noreferrer">How to turn it on</a>
        </Empty>
      ) : (
        <div className="card">
          <table className="kv">
            <thead><tr><th>Session</th><th>Started</th><th className="num-col">Duration</th><th className="num-col">Errors</th><th>Browser</th></tr></thead>
            <tbody>
              {rows.map((r) => (
                <tr key={r.id}>
                  <td>
                    <a className="link" {...linkProps(`${base(org)}/replays/${r.id}`)}>{who(r)}</a>
                    <div className="muted small mono">{r.urls[0] ? path(r.urls[0]) : ""}{r.urls.length > 1 ? ` +${r.urls.length - 1} pages` : ""}</div>
                  </td>
                  <td className="small"><TimeAgo iso={r.startedAt} /></td>
                  <td className="num-col">{duration(r.durationMs)}</td>
                  <td className="num-col">{r.errorIds.length ? <span className="badge error">{r.errorIds.length}</span> : "—"}</td>
                  <td className="small muted">{[r.browser, r.os].filter(Boolean).join(" · ")}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </>
  );
}

const SPEEDS = [1, 2, 4, 8];

export function ReplayDetailPage({ org, id }: { org: string; id: string }) {
  const [meta, setMeta] = useState<Replay | null>(null);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(true);
  const stage = useRef<HTMLDivElement>(null);
  const player = useRef<Replayer | null>(null);
  const [total, setTotal] = useState(0);
  const [time, setTime] = useState(0);
  const [playing, setPlaying] = useState(false);
  const [speed, setSpeed] = useState(1);
  const [skipIdle, setSkipIdle] = useState(true);

  const [errs, setErrs] = useState<{ eventId: string; issueId: number; title: string; level: string; timestamp: string }[]>([]);
  useEffect(() => { api.replay(org, id).then(setMeta).catch((e) => setError(e.message)); }, [org, id]);
  useEffect(() => { api.replayErrors(org, id).then(setErrs).catch(() => {}); }, [org, id]);
  useEffect(() => {
    let live = true;
    let timer: ReturnType<typeof setInterval> | undefined;
    api.replayRecording(org, id).then((events) => {
      if (!live || !stage.current) return;
      setLoading(false);
      if (events.length < 2) { setError("This recording has too few events to play."); return; }
      stage.current.replaceChildren();
      const r = new Replayer(events as never[], {
        root: stage.current, skipInactive: true, mouseTail: false, showWarning: false, UNSAFE_replayCanvas: false,
        insertStyleRules: [".rr-block { background: repeating-linear-gradient(45deg, #ccc, #ccc 6px, #ddd 6px, #ddd 12px) !important; }"],
      });
      player.current = r;
      const fit = (d: { width: number; height: number }) => {
        const el = stage.current;
        if (!el || !d.width || !d.height) return;
        const scale = Math.min(1, el.clientWidth / d.width, 600 / d.height);
        r.wrapper.style.transform = `scale(${scale})`;
        r.wrapper.style.width = `${d.width}px`;
        el.style.height = `${Math.round(d.height * scale)}px`;
      };
      r.on("resize", (d) => fit(d as { width: number; height: number }));
      setTotal(r.getMetaData().totalTime);
      r.on("finish", () => setPlaying(false));
      timer = setInterval(() => setTime(r.getCurrentTime()), 200);
      r.play(0);
      setPlaying(true);
    }).catch((e) => { setLoading(false); setError(e.message); });
    return () => {
      live = false;
      if (timer) clearInterval(timer);
      player.current?.pause();
      player.current?.destroy?.();
      player.current = null;
    };
  }, [org, id]);

  const toggle = () => {
    const r = player.current;
    if (!r) return;
    if (playing) { r.pause(); setPlaying(false); } else { r.play(time >= total ? 0 : time); setPlaying(true); }
  };
  const seek = (t: number) => {
    const r = player.current;
    if (!r) return;
    setTime(t);
    if (playing) r.play(t); else r.pause(t);
  };
  useEffect(() => { player.current?.setConfig({ speed }); }, [speed]);
  useEffect(() => { player.current?.setConfig({ skipInactive: skipIdle }); }, [skipIdle]);

  return (
    <>
      <p><a className="link" {...linkProps(`${base(org)}/replays`)}>← Replays</a></p>
      <div className="page-head">
        <h1>{meta ? who(meta) : "Replay"}</h1>
        {meta && <span className="muted"><TimeAgo iso={meta.startedAt} /> · {duration(meta.durationMs)}</span>}
      </div>
      {error && <p className="error">{error}</p>}
      <div className="replay-layout">
        <div className="card replay-card">
          {loading && <p className="muted">Loading recording…</p>}
          <div className="replay-stage" ref={stage} />
          <div className="replay-controls">
            <button className="small" onClick={toggle} disabled={!player.current}>{playing ? "Pause" : "Play"}</button>
            <span className="mono small">{duration(time)} / {duration(total)}</span>
            <input aria-label="Position" type="range" min={0} max={Math.max(total, 1)} value={Math.min(time, total)} onChange={(e) => seek(Number(e.target.value))} />
            <select aria-label="Speed" value={speed} onChange={(e) => setSpeed(Number(e.target.value))}>
              {SPEEDS.map((s) => <option key={s} value={s}>{s}×</option>)}
            </select>
            <label className="inline small"><input type="checkbox" checked={skipIdle} onChange={(e) => setSkipIdle(e.target.checked)} /> Skip idle</label>
          </div>
        </div>
        {meta && (
          <div className="card replay-side">
            <table className="kv">
              <tbody>
                <tr><th>User</th><td>{who(meta)}{meta.userIp && meta.userEmail ? <div className="muted small">{meta.userIp}</div> : null}</td></tr>
                <tr><th>Browser</th><td>{meta.browser || "—"}</td></tr>
                <tr><th>OS</th><td>{meta.os || "—"}</td></tr>
                <tr><th>Release</th><td className="mono small">{meta.release || "—"}</td></tr>
                <tr><th>Environment</th><td>{meta.environment}</td></tr>
                <tr><th>Project</th><td>{meta.project}</td></tr>
              </tbody>
            </table>
            {errs.length > 0 && (
              <>
                <h2>Errors</h2>
                <ul className="plain">
                  {errs.map((e) => (
                    <li key={e.eventId}>
                      <a className="link small" {...linkProps(`${base(org)}/issues/${e.issueId}`)}>{e.title}</a>
                      {meta && <button className="link-btn muted small" title="Jump to this moment" onClick={() => seek(Math.max(0, new Date(e.timestamp).getTime() - new Date(meta.startedAt).getTime() - 3000))}> at {duration(new Date(e.timestamp).getTime() - new Date(meta.startedAt).getTime())}</button>}
                    </li>
                  ))}
                </ul>
              </>
            )}
            {meta.traceIds.length > 0 && (
              <>
                <h2>Traces</h2>
                <ul className="plain">
                  {meta.traceIds.slice(0, 10).map((t) => <li key={t}><a className="link mono small" {...linkProps(`${base(org)}/traces/${t}`)}>{t.slice(0, 12)}…</a></li>)}
                </ul>
              </>
            )}
            <h2>Pages</h2>
            <ul className="plain small">{meta.urls.map((u) => <li key={u} className="mono">{path(u)}</li>)}</ul>
          </div>
        )}
      </div>
    </>
  );
}
