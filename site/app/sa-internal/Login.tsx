"use client";
import { useState } from "react";

export function Login({ base }: { base: string }) {
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [code, setCode] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError("");
    const res = await fetch(`${base}/api/login/`, {
      method: "POST", credentials: "same-origin", headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ email, password, code }),
    }).catch(() => null);
    if (res?.ok) { location.reload(); return; }
    const data = await res?.json().catch(() => ({}));
    setError(data?.error ?? "Couldn't reach the server.");
    setCode("");
    setBusy(false);
  };

  return (
    <main className="sa-login">
      <form className="sa-card" onSubmit={submit}>
        <h1>ErrorLens admin</h1>
        <label>Email<input type="email" required autoComplete="username" value={email} onChange={(e) => setEmail(e.target.value)} autoFocus /></label>
        <label>Password<input type="password" required autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} /></label>
        <label>Authenticator code
          <input inputMode="numeric" pattern="[0-9 ]{6,7}" required autoComplete="one-time-code" value={code} onChange={(e) => setCode(e.target.value)} />
        </label>
        {error && <p className="sa-error">{error}</p>}
        <button disabled={busy}>{busy ? "Signing in…" : "Sign in"}</button>
      </form>
    </main>
  );
}
