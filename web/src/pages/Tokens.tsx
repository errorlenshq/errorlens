import { FormEvent, useCallback, useEffect, useState } from "react";
import { api, APIToken } from "../api";
import { TimeAgo } from "../ui";

// Purposes map to a role and the narrowest scopes that do the job.
const PURPOSES: Record<string, { label: string; role: string; scopes?: string[] }> = {
  upload: { label: "Upload source maps (CI)", role: "member", scopes: ["releases:write"] },
  read: { label: "Read only", role: "viewer", scopes: ["read"] },
  triage: { label: "Triage issues (read, resolve, ignore)", role: "member", scopes: ["read", "issues:write"] },
  admin: { label: "Full access (admin)", role: "admin" },
};

function purposeOf(t: APIToken): string {
  if (!t.scopes) return t.role === "admin" ? "Full access" : `All ${t.role} actions`;
  const found = Object.values(PURPOSES).find((p) => p.scopes && p.scopes.join() === [...t.scopes!].sort().join());
  return found ? found.label : t.scopes.join(", ");
}

function expiry(t: APIToken): { text: string; expired: boolean } {
  if (!t.expiresAt) return { text: "never expires", expired: false };
  const ms = new Date(t.expiresAt).getTime() - Date.now();
  if (ms <= 0) return { text: "expired", expired: true };
  const days = Math.ceil(ms / 86400000);
  return { text: `expires in ${days} day${days === 1 ? "" : "s"}`, expired: false };
}

export function TokensSection({ org }: { org: string }) {
  const [tokens, setTokens] = useState<APIToken[]>([]);
  const [name, setName] = useState("");
  const [purpose, setPurpose] = useState("upload");
  const [days, setDays] = useState(90);
  const [created, setCreated] = useState("");
  const [error, setError] = useState("");
  const load = useCallback(() => { api.tokens(org).then(setTokens).catch((e) => setError(e.message)); }, [org]);
  useEffect(load, [load]);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError("");
    try {
      const p = PURPOSES[purpose];
      const r = await api.createToken(org, { name, role: p.role, scopes: p.scopes, expiresInDays: days });
      setCreated(r.token);
      setName("");
      load();
    } catch (err) { setError((err as Error).message); }
  };

  return (
    <section className="card">
      <h2>API tokens</h2>
      <p className="muted small">
        For CI and scripts. A token acts only within this organization, only for its purpose, never with more rights than
        the person who created it has now, and stops working if they leave.
      </p>
      <form className="row" onSubmit={submit}>
        <input aria-label="Token name" placeholder="Token name, e.g. GitHub Actions" required value={name} onChange={(e) => setName(e.target.value)} />
        <select aria-label="What the token is for" value={purpose} onChange={(e) => setPurpose(e.target.value)}>
          {Object.entries(PURPOSES).map(([k, p]) => <option key={k} value={k}>{p.label}</option>)}
        </select>
        <select aria-label="Expires" value={days} onChange={(e) => setDays(Number(e.target.value))}>
          <option value={30}>Expires in 30 days</option>
          <option value={90}>Expires in 90 days</option>
          <option value={365}>Expires in 1 year</option>
          <option value={0}>Never expires</option>
        </select>
        <button>Create token</button>
      </form>
      {created && (
        <p className="small">Copy this token now — it won't be shown again:<br /><code className="mono">{created}</code></p>
      )}
      {error && <p className="error">{error}</p>}
      <ul className="rows">
        {tokens.map((t) => (
          <li key={t.id} className="row-item">
            <strong>{t.name}</strong>
            <code className="mono muted">{t.prefix}…</code>
            <span className="badge">{purposeOf(t)}</span>
            <span className={`small ${expiry(t).expired ? "error" : "muted"}`}>{expiry(t).text}</span>
            <span className="muted small">{t.lastUsedAt ? <>used <TimeAgo iso={t.lastUsedAt} /></> : "never used"}</span>
            <span className="spacer" />
            <button className="ghost danger" onClick={async () => { await api.deleteToken(org, t.id); load(); }}>Revoke</button>
          </li>
        ))}
      </ul>
    </section>
  );
}
