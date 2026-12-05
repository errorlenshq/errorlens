import { FormEvent, useCallback, useEffect, useState } from "react";
import { api, Integration, IssueLink } from "../api";

const KINDS: Record<string, string> = { github: "GitHub", gitlab: "GitLab", jira: "Jira", linear: "Linear" };

/** Settings → Integrations: issue trackers to create issues in. */
export function IntegrationsSection({ org }: { org: string }) {
  const [list, setList] = useState<Integration[]>([]);
  const [error, setError] = useState("");
  const [kind, setKind] = useState("github");
  const [name, setName] = useState("");
  const [token, setToken] = useState("");
  const [repo, setRepo] = useState("");
  const [baseUrl, setBaseUrl] = useState("");
  const [projectKey, setProjectKey] = useState("");
  const [email, setEmail] = useState("");
  const [teamId, setTeamId] = useState("");
  const load = useCallback(() => { api.integrations(org).then(setList).catch((e) => setError(e.message)); }, [org]);
  useEffect(load, [load]);
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError("");
    try {
      await api.createIntegration(org, { kind, name: name || KINDS[kind]!, token, config: { repo, baseUrl, projectKey, email, teamId } });
      setToken(""); setName("");
      load();
    } catch (err) { setError((err as Error).message); }
  };
  return (
    <section className="card">
      <h2>Issue trackers</h2>
      <p className="muted small">Create a GitHub, GitLab, Jira or Linear issue from any ErrorLens issue, with a link back. Tokens are stored encrypted and never shown again.</p>
      <ul className="rows">
        {list.map((x) => (
          <li key={x.id} className="row-item">
            <span className="badge">{KINDS[x.kind]}</span>
            <strong>{x.name}</strong>
            <span className="muted mono small grow">{x.config.repo || x.config.projectKey || x.config.teamId}{x.config.baseUrl ? ` · ${x.config.baseUrl}` : ""}</span>
            <button className="ghost danger" onClick={async () => {
              if (!confirm(`Remove ${x.name}? Existing links stay.`)) return;
              try { await api.deleteIntegration(org, x.id); load(); } catch (e) { setError((e as Error).message); }
            }}>Remove</button>
          </li>
        ))}
      </ul>
      <form className="explore-builder" onSubmit={submit}>
        <label>Tracker
          <select value={kind} onChange={(e) => setKind(e.target.value)}>
            {Object.entries(KINDS).map(([k, l]) => <option key={k} value={k}>{l}</option>)}
          </select>
        </label>
        <label>Name<input value={name} onChange={(e) => setName(e.target.value)} placeholder={KINDS[kind]} /></label>
        {(kind === "github" || kind === "gitlab") && <label>{kind === "github" ? "Repository" : "Project"}<input className="mono" required value={repo} onChange={(e) => setRepo(e.target.value)} placeholder="acme/api" /></label>}
        {(kind === "github" || kind === "gitlab" || kind === "jira") && (
          <label>{kind === "jira" ? "Site URL" : "Server URL (optional)"}
            <input className="mono" required={kind === "jira"} value={baseUrl} onChange={(e) => setBaseUrl(e.target.value)}
              placeholder={kind === "jira" ? "https://acme.atlassian.net" : kind === "github" ? "GitHub Enterprise only" : "https://gitlab.com"} />
          </label>
        )}
        {kind === "jira" && <label>Project key<input className="mono" required value={projectKey} onChange={(e) => setProjectKey(e.target.value.toUpperCase())} placeholder="OPS" /></label>}
        {kind === "jira" && <label>Account email<input type="email" required value={email} onChange={(e) => setEmail(e.target.value)} /></label>}
        {kind === "linear" && <label>Team ID<input className="mono" required value={teamId} onChange={(e) => setTeamId(e.target.value)} placeholder="team UUID" /></label>}
        <label>{kind === "github" ? "Token (issues: write)" : kind === "gitlab" ? "Access token (api)" : kind === "jira" ? "API token" : "API key"}
          <input type="password" autoComplete="off" required value={token} onChange={(e) => setToken(e.target.value)} />
        </label>
        <button>Add</button>
      </form>
      {error && <p className="error">{error}</p>}
    </section>
  );
}

/** Issue page: external issues linked to this one. */
export function IssueLinks({ org, issueId, canEdit }: { org: string; issueId: number; canEdit: boolean }) {
  const [links, setLinks] = useState<IssueLink[]>([]);
  const [integrations, setIntegrations] = useState<Integration[]>([]);
  const [chosen, setChosen] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const load = useCallback(() => { api.issueLinks(org, issueId).then(setLinks).catch(() => {}); }, [org, issueId]);
  useEffect(load, [load]);
  useEffect(() => { if (canEdit) api.integrations(org).then((l) => { setIntegrations(l); setChosen(l[0]?.id ?? ""); }).catch(() => {}); }, [org, canEdit]);
  if (links.length === 0 && (!canEdit || integrations.length === 0)) return null;
  const create = async () => {
    setBusy(true); setError("");
    try { await api.createIssueLink(org, issueId, { integrationId: chosen }); load(); } catch (e) { setError((e as Error).message); }
    setBusy(false);
  };
  return (
    <section className="card">
      <h2>Linked issues</h2>
      {links.map((l) => (
        <div key={l.url} className="small">
          <a className="link" href={/^https?:\/\//.test(l.url) ? l.url : "#"} target="_blank" rel="noreferrer noopener">{l.externalId || l.title || l.url}</a>
          <span className="muted"> · {KINDS[l.kind] ?? "link"}</span>
        </div>
      ))}
      {canEdit && integrations.length > 0 && (
        <div className="row" style={{ marginTop: 8 }}>
          <select aria-label="Tracker" value={chosen} onChange={(e) => setChosen(e.target.value)}>
            {integrations.map((x) => <option key={x.id} value={x.id}>{x.name}</option>)}
          </select>
          <button className="small" disabled={busy || !chosen} onClick={create}>{busy ? "Creating…" : "Create issue"}</button>
        </div>
      )}
      {error && <p className="error small">{error}</p>}
    </section>
  );
}

/** Settings for opt-in fix suggestions with the organization's own model. */
export function AISettingsSection({ org }: { org: string }) {
  const [cfg, setCfg] = useState<{ enabled: boolean; baseUrl: string; model: string; hasKey: boolean } | null>(null);
  const [key, setKey] = useState("");
  const [msg, setMsg] = useState("");
  const [error, setError] = useState("");
  useEffect(() => { api.aiSettings(org).then(setCfg).catch((e) => setError(e.message)); }, [org]);
  if (!cfg) return error ? <p className="error">{error}</p> : null;
  const save = async (e: FormEvent) => {
    e.preventDefault(); setError(""); setMsg("");
    try {
      await api.saveAISettings(org, { enabled: cfg.enabled, baseUrl: cfg.baseUrl, model: cfg.model, ...(key ? { apiKey: key } : {}) });
      setKey(""); setCfg(await api.aiSettings(org)); setMsg("Saved.");
    } catch (err) { setError((err as Error).message); }
  };
  return (
    <section className="card">
      <h2>Fix suggestions</h2>
      <p className="muted small">
        Off unless you turn it on. When someone asks for a suggestion on an issue, its error message and stack trace (with source lines,
        after scrubbing) go to your own model through any OpenAI-compatible chat completions API: a hosted provider with your key, or a
        local model on a self-hosted server. Users, request data, breadcrumbs and tags are never sent, and nothing is sent automatically.
      </p>
      <form onSubmit={save}>
        <label className="inline"><input type="checkbox" checked={cfg.enabled} onChange={(e) => setCfg({ ...cfg, enabled: e.target.checked })} />Turn on fix suggestions</label>
        <label>API base URL<input className="mono" placeholder="https://api.example.com/v1" value={cfg.baseUrl} onChange={(e) => setCfg({ ...cfg, baseUrl: e.target.value })} /></label>
        <label>Model<input className="mono" placeholder="the model's name at that API" value={cfg.model} onChange={(e) => setCfg({ ...cfg, model: e.target.value })} /></label>
        <label>API key {cfg.hasKey && <span className="muted small">(saved; leave empty to keep it)</span>}
          <input type="password" autoComplete="off" value={key} onChange={(e) => setKey(e.target.value)} />
        </label>
        <button>Save</button>
        {cfg.hasKey && <> <button type="button" className="ghost" onClick={async () => {
          try { await api.saveAISettings(org, { enabled: cfg.enabled, baseUrl: cfg.baseUrl, model: cfg.model, clearKey: true }); setCfg({ ...cfg, hasKey: false }); } catch (e) { setError((e as Error).message); }
        }}>Remove key</button></>}
      </form>
      {msg && <p className="ok-text small">{msg}</p>}
      {error && <p className="error small">{error}</p>}
    </section>
  );
}

/** On an issue: ask the organization's model for a likely root cause and fix. */
export function FixSuggestion({ org, issueId }: { org: string; issueId: number }) {
  const [state, setState] = useState<{ busy: boolean; text: string; model: string; error: string }>({ busy: false, text: "", model: "", error: "" });
  const ask = async () => {
    setState({ busy: true, text: "", model: "", error: "" });
    try { const r = await api.suggestFix(org, issueId); setState({ busy: false, text: r.suggestion, model: r.model, error: "" }); }
    catch (e) { setState({ busy: false, text: "", model: "", error: (e as Error).message }); }
  };
  return (
    <section className="card">
      <h2>Fix suggestion</h2>
      {!state.text && <button className="ghost small" disabled={state.busy} onClick={ask}>{state.busy ? "Thinking…" : "Suggest a fix"}</button>}
      {state.text && <>
        <div className="small" style={{ whiteSpace: "pre-wrap" }}>{state.text}</div>
        <p className="muted small">From {state.model}. Check it before you rely on it. <button className="ghost small" onClick={ask}>Ask again</button></p>
      </>}
      {state.error && <p className="error small">{state.error}</p>}
    </section>
  );
}
