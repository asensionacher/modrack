import { useEffect, useState, type FormEvent } from "react";
import { request } from "./api";

type PersonalToken = { id: string; name: string; created_at: string; expires_at: string };
type CreatedToken = PersonalToken & { token: string };

export default function TokensArea() {
  const [tokens, setTokens] = useState<PersonalToken[] | null>(null);
  const [name, setName] = useState("");
  const [days, setDays] = useState(30);
  const [secret, setSecret] = useState("");
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    let active = true;
    request<PersonalToken[]>("/api/v1/personal-tokens")
      .then((items) => { if (active) setTokens(items); })
      .catch((err: Error) => { if (active) setError(err.message); });
    return () => { active = false; };
  }, []);

  async function create(event: FormEvent) {
    event.preventDefault();
    setBusy(true); setError(""); setNotice("");
    try {
      const created = await request<CreatedToken>("/api/v1/personal-tokens", {
        method: "POST", body: JSON.stringify({ name, expires_in_days: days }),
      });
      setSecret(created.token);
      setTokens((items) => [{ id: created.id, name: created.name, created_at: created.created_at, expires_at: created.expires_at }, ...(items || [])]);
      setName(""); setDays(30);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not create token.");
    } finally { setBusy(false); }
  }

  async function revoke(token: PersonalToken) {
    if (!window.confirm(`Revoke token "${token.name}"? Applications using it will lose access immediately.`)) return;
    setBusy(true); setError(""); setNotice("");
    try {
      await request(`/api/v1/personal-tokens/${encodeURIComponent(token.id)}`, { method: "DELETE" });
      setTokens((items) => items?.filter((item) => item.id !== token.id) || []);
      setNotice("Token revoked.");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not revoke token.");
    } finally { setBusy(false); }
  }

  async function copySecret() {
    try { await navigator.clipboard.writeText(secret); setNotice("Token copied."); }
    catch { setError("Could not copy token; select and copy it manually."); }
  }

  return <>
    <div className="page-heading"><div><h1>Access tokens</h1><p className="muted">Create tokens for non-interactive Terraform, OpenTofu and API access.</p></div></div>
    <section className="publish-panel">
      <h2>Create a personal token</h2><p className="muted">Tokens inherit your current role and namespace. Store them securely; they are shown only once.</p>
      <form className="publish-form" onSubmit={(event) => void create(event)}>
        <label>Token name<input required maxLength={64} autoComplete="off" value={name} onChange={(event) => setName(event.target.value)} placeholder="CI pipeline" /></label>
        <label>Expires in days<input type="number" min={1} max={365} required value={days} onChange={(event) => setDays(Number(event.target.value))} /></label>
        <div className="full"><button type="submit" className="button primary" disabled={busy || !tokens || !!secret}>{busy ? "Creating…" : "Create token"}</button></div>
      </form>
      {secret && <div className="token-secret" role="status"><strong>Copy this token now. It will not be shown again.</strong><label>New token<input readOnly value={secret} autoComplete="off" spellCheck={false} onFocus={(event) => event.target.select()} /></label><div className="state-actions"><button type="button" className="button secondary" onClick={() => void copySecret()}>Copy token</button><button type="button" className="button secondary" onClick={() => { setSecret(""); setNotice(""); }}>I have saved it</button></div></div>}
      {error && <p className="error" role="alert">{error}</p>}{notice && <p className="notice" role="status">{notice}</p>}
    </section>
    <section className="library"><div className="library-heading"><div><h2>Your tokens</h2><p className="muted">Revocation takes effect immediately.</p></div></div>
      {!tokens ? <p className="user-loading" role="status">{error ? "Tokens could not be loaded." : "Loading tokens…"}</p> : tokens.length === 0 ? <p className="user-loading">No personal tokens yet.</p> :
        <div className="token-list">{tokens.map((token) => <div className="token-row" key={token.id}><span><strong>{token.name}</strong><small>Created {new Date(token.created_at).toLocaleDateString()} · {new Date(token.expires_at).getTime() <= Date.now() ? "Expired" : "Expires"} {new Date(token.expires_at).toLocaleDateString()}</small></span><button type="button" className="button danger" disabled={busy} onClick={() => void revoke(token)}>Revoke</button></div>)}</div>}
    </section>
  </>;
}
