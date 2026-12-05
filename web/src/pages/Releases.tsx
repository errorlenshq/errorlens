import { useEffect, useRef, useState } from "react";
import { usePaged } from "../paged";
import { api, Commit, Deploy, HealthPeriod, Release, ReleaseHealth } from "../api";
import { linkProps, base, PAGE_SIZE } from "../router";
import { Bars, Empty, TimeAgo, formatCount } from "../ui";

/** A percentage like 99.52%, or a dash when there is nothing to measure. */
function pct(v: number | null, digits = 2): string {
  if (v === null) return "—";
  if (v >= 100) return "100%";
  return `${v.toFixed(digits)}%`;
}

/** Health class for a crash-free rate: good from 99.5%, poor below 98%. */
function health(v: number | null): string {
  if (v === null) return "";
  return v >= 99.5 ? "good" : v >= 98 ? "fair" : "poor";
}

function releaseLink(org: string, project: string, version: string): string {
  return `${base(org)}/releases/${encodeURIComponent(project)}/${encodeURIComponent(version)}`;
}

function newIssuesLink(org: string, project: string, version: string): string {
  const query = `first_release:"${version.replace(/["\\]/g, "")}"`;
  return `${base(org)}/issues?project=${encodeURIComponent(project)}&status=all&query=${encodeURIComponent(query)}`;
}

export function ReleasesPage({ org, project }: { org: string; project?: string }) {
  const offset = useRef(0);
  const { items: releases, error, pager } = usePaged<Release>(async (after) => {
    offset.current = after ? offset.current + PAGE_SIZE : 0;
    return api.releases(org, project || undefined, offset.current || undefined);
  }, [org, project]);
  const anyHealth = (releases ?? []).some((r) => r.sessions > 0);
  return (
    <>
      <div className="page-head"><h1>Releases</h1></div>
      <p className="muted">
        Releases appear automatically when your SDK sets <code className="mono">release</code>. Upload source maps per release with <code className="mono">errorlens sourcemaps upload</code>; send its commits and deploys with <code className="mono">errorlens releases</code>.
        {!anyHealth && <> Crash-free rates appear once your SDK reports <a className="link" href="https://errorlens.io/docs/release-health/" target="_blank" rel="noreferrer">sessions</a>.</>}
      </p>
      {error && <p className="error">{error}</p>}
      {releases === null ? <p className="muted">Loading…</p> : releases.length === 0 ? <Empty title="No releases yet" /> : (
        <div className="card flush table-scroll">
          <table className="kv release-table">
            <thead>
              <tr>
                <th>Version</th><th>Project</th>
                <th title="Sessions that did not end in a crash">Crash-free sessions</th>
                <th title="Users who had no crash in this release">Crash-free users</th>
                <th title="Share of the project's sessions in the last 24 hours">Adoption</th>
                <th>New issues</th><th>Commits</th><th>Deployed</th><th>Source files</th><th>Last event</th>
              </tr>
            </thead>
            <tbody>
              {releases.map((r) => (
                <tr key={r.project + r.version}>
                  <td className="mono"><a className="link" {...linkProps(releaseLink(org, r.project, r.version))}><strong>{r.version}</strong></a></td>
                  <td>{r.project}</td>
                  <td><span className={`health ${health(r.crashFreeSessions)}`}>{pct(r.crashFreeSessions)}</span></td>
                  <td><span className={`health ${health(r.crashFreeUsers)}`}>{pct(r.crashFreeUsers)}</span></td>
                  <td>{r.adoption === null ? "—" : <Adoption value={r.adoption} />}</td>
                  <td>{r.newIssues > 0 ? <a className="link" {...linkProps(newIssuesLink(org, r.project, r.version))}>{r.newIssues}</a> : 0}</td>
                  <td>{r.commits}</td>
                  <td>{r.deployEnv ? <>{r.deployEnv} <span className="muted small">{r.deployedAt && <TimeAgo iso={r.deployedAt} />}</span></> : "—"}</td>
                  <td>{r.files}</td>
                  <td>{r.lastEvent ? <TimeAgo iso={r.lastEvent} /> : "—"}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {pager}
    </>
  );
}

function Adoption({ value }: { value: number }) {
  return (
    <span className="adoption" title={`${value.toFixed(1)}% of sessions in the last 24 hours`}>
      <span className="adoption-bar"><span style={{ width: `${Math.min(100, Math.max(0, value))}%` }} /></span>
      {value.toFixed(value < 10 ? 1 : 0)}%
    </span>
  );
}

const PERIODS: HealthPeriod[] = ["24h", "7d", "14d", "30d", "90d"];

export function ReleaseDetailPage({ org, project, version }: { org: string; project: string; version: string }) {
  const [period, setPeriod] = useState<HealthPeriod>("14d");
  const [environment, setEnvironment] = useState("");
  const [envs, setEnvs] = useState<string[]>([]);
  const [data, setData] = useState<ReleaseHealth | null>(null);
  const [error, setError] = useState("");
  const [files, setFiles] = useState<number | null>(null);

  useEffect(() => {
    let live = true;
    setError("");
    api.releaseHealth(org, project, version, period, environment || undefined)
      .then((h) => {
        if (!live) return;
        setData(h);
        // the environment list comes from the unfiltered view, so a choice can be undone
        if (!environment) setEnvs(h.environments.map((e) => e.environment));
      })
      .catch((e) => live && setError(e instanceof Error ? e.message : String(e)));
    return () => { live = false; };
  }, [org, project, version, period, environment]);

  useEffect(() => {
    api.releases(org, project).then((list) => {
      const r = list.find((x) => x.version === version);
      setFiles(r ? r.files : null);
    }).catch(() => setFiles(null));
  }, [org, project, version]);

  const t = data?.totals;
  const unit = period === "24h" ? "hour" : "day";
  return (
    <>
      <a className="back muted" {...linkProps(`${base(org)}/releases`)}>← Releases</a>
      <div className="page-head">
        <h1 className="mono release-title">{version}</h1>
        <div className="row">
          {envs.length > 0 && (
            <select aria-label="Environment" value={environment} onChange={(e) => setEnvironment(e.target.value)}>
              <option value="">All environments</option>
              {envs.map((e) => <option key={e} value={e}>{e}</option>)}
            </select>
          )}
          <select aria-label="Period" value={period} onChange={(e) => setPeriod(e.target.value as HealthPeriod)}>
            {PERIODS.map((p) => <option key={p} value={p}>Last {p}</option>)}
          </select>
        </div>
      </div>
      {error && <p className="error">{error}</p>}
      {!data ? (!error && <p className="muted">Loading…</p>) : (
        <>
          <p className="muted">
            {project} · {data.firstEvent ? <>First event <TimeAgo iso={data.firstEvent} /></> : <>Created <TimeAgo iso={data.createdAt} /></>}
            {data.lastEvent && <> · last event <TimeAgo iso={data.lastEvent} /></>}
            {files !== null && <> · {files} source {files === 1 ? "file" : "files"}</>}
          </p>
          <div className="stats release-stats">
            <div className="stat">
              <span className="muted">Crash-free sessions</span>
              <strong className={`health ${health(t!.crashFreeSessions)}`}>{pct(t!.crashFreeSessions)}</strong>
              <span className="muted small">{formatCount(t!.crashed)} of {formatCount(t!.sessions)} crashed</span>
            </div>
            <div className="stat">
              <span className="muted">Crash-free users</span>
              <strong className={`health ${health(t!.crashFreeUsers)}`}>{pct(t!.crashFreeUsers)}</strong>
              <span className="muted small">{t!.users > 0 ? `${formatCount(t!.crashedUsers)} of ${formatCount(t!.users)} users` : "SDK sends no user ids"}</span>
            </div>
            <div className="stat">
              <span className="muted">Adoption (24h)</span>
              <strong>{pct(t!.adoption, 1)}</strong>
              <span className="muted small">of {environment || "all"} sessions</span>
            </div>
            <div className="stat">
              <span className="muted">New issues</span>
              <strong>{data.newIssues > 0 ? <a className="link" {...linkProps(newIssuesLink(org, project, version))}>{formatCount(data.newIssues)}</a> : 0}</strong>
              <span className="muted small">first seen in this release</span>
            </div>
          </div>
          {t!.sessions === 0 ? (
            <Empty title="No sessions in this period">
              <p className="muted">Release health needs an SDK that reports sessions. <a className="link" href="https://errorlens.io/docs/release-health/" target="_blank" rel="noreferrer">How to turn it on</a></p>
            </Empty>
          ) : (
            <>
              <div className="card health-charts">
                <ChartRow title={`Sessions per ${unit}`} data={data.series.map((p) => p.sessions)} />
                <ChartRow title={`Crashed sessions per ${unit}`} data={data.series.map((p) => p.crashed)} crashed />
                <p className="muted small">
                  {formatCount(t!.sessions)} sessions: {formatCount(t!.sessions - t!.errored)} healthy, {formatCount(Math.max(0, t!.errored - t!.crashed - t!.abnormal))} with handled errors,
                  {" "}{formatCount(t!.abnormal)} abnormal, {formatCount(t!.crashed)} crashed.
                </p>
              </div>
              {data.environments.length > 1 && !environment && (
                <div className="card flush">
                  <table className="kv">
                    <thead><tr><th>Environment</th><th>Sessions</th><th>Crashed</th><th>Crash-free sessions</th></tr></thead>
                    <tbody>
                      {data.environments.map((e) => (
                        <tr key={e.environment}>
                          <td><button type="button" className="ghost small" onClick={() => setEnvironment(e.environment)}>{e.environment}</button></td>
                          <td>{formatCount(e.sessions)}</td>
                          <td>{formatCount(e.crashed)}</td>
                          <td><span className={`health ${health(e.crashFreeSessions)}`}>{pct(e.crashFreeSessions)}</span></td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )}
            </>
          )}
        </>
      )}
      <ReleaseCommits org={org} project={project} version={version} />
    </>
  );
}

function ReleaseCommits({ org, project, version }: { org: string; project: string; version: string }) {
  const [commits, setCommits] = useState<Commit[] | null>(null);
  const [deploys, setDeploys] = useState<Deploy[]>([]);
  useEffect(() => {
    api.releaseCommits(org, project, version).then(setCommits).catch(() => setCommits([]));
    api.deploys(org, project, version).then(setDeploys).catch(() => setDeploys([]));
  }, [org, project, version]);
  return (
    <>
      {deploys.length > 0 && (
        <div className="card flush">
          <table className="kv">
            <thead><tr><th>Deployed to</th><th>When</th><th>Name</th></tr></thead>
            <tbody>
              {deploys.map((d) => (
                <tr key={d.id}>
                  <td>{d.environment}</td>
                  <td><TimeAgo iso={d.finishedAt} /></td>
                  <td>{d.url && /^https?:\/\//.test(d.url) ? <a className="link" href={d.url} target="_blank" rel="noreferrer noopener">{d.name || d.url}</a> : d.name || "—"}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      <div className="card commit-list">
        <h2>Commits</h2>
        {commits === null ? <p className="muted">Loading…</p> : commits.length === 0 ? (
          <p className="muted small">No commits for this release. Send them from CI with <code className="mono">errorlens releases set-commits</code> to see suspect commits on issues.</p>
        ) : (
          <table className="kv">
            <tbody>
              {commits.map((c) => (
                <tr key={c.sha}>
                  <td className="mono small">{c.url ? <a className="link" href={c.url} target="_blank" rel="noreferrer noopener">{c.sha.slice(0, 7)}</a> : c.sha.slice(0, 7)}</td>
                  <td className="commit-msg">{c.message.split("\n")[0]}<div className="muted small">{c.authorName || c.authorEmail}{c.repository && <> · {c.repository}</>} · {c.files.length} {c.files.length === 1 ? "file" : "files"}</div></td>
                  <td className="small muted">{c.timestamp && <TimeAgo iso={c.timestamp} />}</td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </div>
    </>
  );
}

function ChartRow({ title, data, crashed }: { title: string; data: number[]; crashed?: boolean }) {
  const peak = Math.max(0, ...data);
  return (
    <div className={crashed ? "chart-row bars-crashed" : "chart-row"}>
      <div className="chart-head"><h2>{title}</h2><span className="muted small">peak {formatCount(peak)}</span></div>
      <Bars data={data} height={crashed ? 36 : 64} label={`${title}, peak ${peak}`} />
    </div>
  );
}
