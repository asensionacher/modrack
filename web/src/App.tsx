import { lazy, Suspense, useCallback, useEffect, useState, type FormEvent } from "react";
import { ApiError, moduleHash, request, type Identity, type Module } from "./api";
import "./provider.css";

const ModuleDetail = lazy(() => import("./ModuleDetail"));
const ProviderArea = lazy(() => import("./ProviderArea"));
const StateArea = lazy(() => import("./StateArea"));
const UsersArea = lazy(() => import("./UsersArea"));
const TokensArea = lazy(() => import("./TokensArea"));
const emptyModule: Pick<Module, "namespace" | "name" | "provider" | "repository"> = {
  namespace: "", name: "", provider: "", repository: "",
};

function App() {
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [loading, setLoading] = useState(true);
  const [identity, setIdentity] = useState<Identity | null>(null);
  const [modules, setModules] = useState<Module[]>([]);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [showPublish, setShowPublish] = useState(false);
  const [form, setForm] = useState(emptyModule);
  const [busy, setBusy] = useState(false);
  const [route, setRoute] = useState(window.location.hash || "#modules");
  const activeModule = modules.find((m) => route === moduleHash(m) || route.startsWith(`${moduleHash(m)}/`));
  const providerRoute = route === "#providers" || route.startsWith("#providers/");
  const stateRoute = route === "#states";
  const usersRoute = route === "#users";
  const tokensRoute = route === "#tokens";
  const canManageUsers = identity?.role === "admin" && identity.namespace === "*";
  const terraformAuthorization = new URLSearchParams(window.location.search).get("terraform_authorize") === "1";

  useEffect(() => {
    function onRouteChange() {
      setRoute(window.location.hash || "#modules");
      setError(""); setNotice("");
    }
    window.addEventListener("hashchange", onRouteChange);
    return () => window.removeEventListener("hashchange", onRouteChange);
  }, []);

  const refresh = useCallback(async () => {
    const [user, items] = await Promise.all([
      request<Identity>("/api/v1/me"),
      request<Module[]>("/api/v1/modules"),
    ]);
    setIdentity(user);
    setModules(items);
  }, []);

  useEffect(() => {
    let active = true;
    Promise.all([
      request<Identity>("/api/v1/me"),
      request<Module[]>("/api/v1/modules"),
    ]).then(([user, items]) => {
      if (active) { setIdentity(user); setModules(items); setError(""); }
    }).catch((err: Error) => {
      if (active && (!(err instanceof ApiError) || err.status !== 401)) setError(err.message);
    }).finally(() => { if (active) setLoading(false); });
    return () => { active = false; };
  }, []);

  async function signIn(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setBusy(true); setError("");
    try {
      await request("/api/v1/session", { method: "POST", body: JSON.stringify({ username, password }) });
      setPassword("");
      await refresh();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not sign in.");
    } finally { setBusy(false); }
  }

  async function signOut() {
    setBusy(true);
    try {
      await request("/api/v1/session", { method: "DELETE" });
      setUsername(""); setPassword(""); setIdentity(null); setModules([]); setError(""); setNotice("");
      setShowPublish(false); setForm(emptyModule);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not sign out.");
    } finally { setBusy(false); }
  }

  async function authorizeTerraform() {
    setBusy(true); setError("");
    try {
      const result = await request<{ redirect_uri: string }>("/api/v1/terraform/authorize", {
        method: "POST", body: JSON.stringify({ query: window.location.search.slice(1) }),
      });
      window.location.assign(result.redirect_uri);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not authorize Terraform.");
      setBusy(false);
    }
  }

  async function revokeTerraformAccess() {
    if (!window.confirm("Revoke Terraform access on all your devices?")) return;
    setBusy(true); setError(""); setNotice("");
    try {
      await request("/api/v1/terraform/tokens", { method: "DELETE" });
      setNotice("Terraform access revoked. Run terraform login again to reconnect.");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not revoke Terraform access.");
    } finally { setBusy(false); }
  }

  async function publish(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setBusy(true); setError(""); setNotice("");
    try {
      await request("/api/v1/modules", { method: "POST", body: JSON.stringify(form) });
      setShowPublish(false); setForm(emptyModule);
      await refresh();
      window.location.hash = moduleHash({ ...form, versions: [], downloads: 0 });
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) setIdentity(null);
      setError(err instanceof Error ? err.message : "The request could not be completed.");
    } finally { setBusy(false); }
  }

  if (loading) return <main className="login-panel"><p role="status">Loading your workspace…</p></main>;

  if (!identity) {
    return (
      <main className="login-layout">
        <section className="login-panel">
          <div className="login-box">
            <div className="login-brand">
              <div className="brand"><span className="brand-mark" aria-hidden="true">M</span><span>ModRack<span className="brand-dot">.</span></span></div>
              <p>Your infrastructure, together.</p>
            </div>
            <form className="login-form" onSubmit={signIn}>
              <h1>Welcome back</h1>
              <p className="muted">{terraformAuthorization ? "Sign in to authorize Terraform CLI." : "Sign in to your infrastructure workspace."}</p>
              <label htmlFor="username">Username</label>
              <input id="username" autoComplete="username" required maxLength={128} value={username} onChange={(e) => setUsername(e.target.value)} />
              <label className="password-label" htmlFor="password">Password</label>
              <input id="password" type="password" autoComplete="current-password" required maxLength={72} value={password} onChange={(e) => setPassword(e.target.value)} />
              {error && <p className="error" role="alert">{error}</p>}
              <button className="button primary wide" type="submit" disabled={busy}>{busy ? "Signing in…" : "Sign in"}</button>
            </form>
            <p className="login-footer">Private modules. Trusted providers. Shared state.<br />Access is restricted to authorized users.</p>
          </div>
        </section>
      </main>
    );
  }

  if (terraformAuthorization) {
    return (
      <main className="login-panel">
        <section className="login-box">
          <div className="brand"><span className="brand-mark" aria-hidden="true">M</span><span>ModRack<span className="brand-dot">.</span></span></div>
          <h1 className="authorization-heading">Authorize Terraform CLI</h1>
          <p className="muted">Allow Terraform CLI to access registry modules, providers, and states as <strong>{identity.username || identity.role}</strong>.</p>
          <p className="login-note">Access follows your account's namespace permissions and expires after 30 days.</p>
          {error && <p className="error" role="alert">{error}</p>}
          <button className="button primary wide" type="button" disabled={busy} onClick={() => void authorizeTerraform()}>{busy ? "Authorizing…" : "Authorize Terraform"}</button>
          <a className="authorization-cancel" href="/">Cancel</a>
        </section>
      </main>
    );
  }

  return (
    <div className="shell">
      <a className="skip-link" href="#main-content">Skip to content</a>
      <aside className="sidebar">
        <div className="brand"><span className="brand-mark" aria-hidden="true">M</span><span>ModRack<span className="brand-dot">.</span><small>Your infrastructure, together</small></span></div>
        <div className="workspace-label">Workspace</div>
        <nav className="workspace-nav" aria-label="Main navigation">
        <a className={!providerRoute && !stateRoute && !usersRoute && !tokensRoute ? "nav-active" : "nav-link"} href="#modules"><span aria-hidden="true">▦</span> Modules</a>
        <a className={providerRoute ? "nav-active" : "nav-link"} href="#providers"><span aria-hidden="true">◇</span> Providers</a>
        <a className={stateRoute ? "nav-active" : "nav-link"} href="#states"><span aria-hidden="true">▤</span> States</a>
        {identity.username && <a className={tokensRoute ? "nav-active" : "nav-link"} href="#tokens"><span aria-hidden="true">◇</span> Access tokens</a>}
        {canManageUsers && <a className={usersRoute ? "nav-active" : "nav-link"} href="#users"><span aria-hidden="true">♙</span> Users</a>}
        </nav>
        <div className="sidebar-bottom">
          <div className="identity"><span className="avatar">{(identity.username || identity.role)[0].toUpperCase()}</span><div><strong>{identity.username || identity.role}</strong><small>{identity.role} · {identity.namespace === "*" ? "All namespaces" : identity.namespace}</small></div></div>
          <button className="text-button" aria-label="Revoke Terraform access" onClick={() => void revokeTerraformAccess()} disabled={busy}><span className="revoke-label">Revoke Terraform access</span><span className="revoke-short" aria-hidden="true">Revoke</span></button>
          <button className="text-button" onClick={() => void signOut()} disabled={busy}>Sign out</button>
        </div>
      </aside>
      <main className="main" id="main-content" tabIndex={-1}>
        <header className="topbar"><span>Workspace <span className="crumb">/</span> {usersRoute ? "Users" : tokensRoute ? "Access tokens" : stateRoute ? "States" : providerRoute ? "Providers" : "Modules"}</span><span className="private-badge"><span className="status-dot" /> Private registry</span></header>
        <div className="content" id="modules">
          {usersRoute ? canManageUsers ? <Suspense fallback={<p role="status">Loading users…</p>}><UsersArea /></Suspense> : <p className="error" role="alert">Only global administrators can manage users.</p> : tokensRoute ? <Suspense fallback={<p role="status">Loading tokens…</p>}><TokensArea /></Suspense> : stateRoute ? <Suspense fallback={<p role="status">Loading states…</p>}><StateArea identity={identity} /></Suspense> : providerRoute ? <Suspense fallback={<p role="status">Loading providers…</p>}><ProviderArea identity={identity} route={route} /></Suspense> : <>
          {!activeModule && route === "#modules" && <div className="page-heading">
            <div><p className="eyebrow">Your infrastructure library</p><h1>Modules</h1><p className="muted">A shared place for the building blocks your team trusts.</p></div>
            {identity.role !== "reader" && <button className="button primary" onClick={() => { setShowPublish(!showPublish); setError(""); }}>{showPublish ? "Cancel" : "+ Register module"}</button>}
          </div>}
          {error && <p className="error" role="alert">{error}</p>}
          {notice && <p className="notice" role="status">{notice}</p>}
          {showPublish && !activeModule && route === "#modules" && (
            <section className="publish-panel">
              <div><h2>Register a module</h2><p className="muted">Add an HTTPS Git repository, then choose which tags are available as versions.</p></div>
              <form className="publish-form" onSubmit={publish}>
                {([
                  ["namespace", "Namespace", "platform"], ["name", "Module name", "network"],
                  ["provider", "Provider", "aws"],
                  ["repository", "Git repository URL", "https://github.com/team/repository.git"],
                ] as const).map(([field, label, placeholder]) => (
                  <label key={field} className={field === "repository" ? "full" : ""}>
                    {label}<input required type={field === "repository" ? "url" : "text"} list={field === "namespace" ? "namespace-options" : field === "provider" ? "provider-options" : undefined} value={form[field] || ""} placeholder={placeholder} onChange={(e) => setForm({ ...form, [field]: e.target.value })} />
                  </label>
                ))}
                <datalist id="namespace-options">{[...new Set(modules.map((m) => m.namespace))].sort().map((value) => <option key={value} value={value} />)}</datalist>
                <datalist id="provider-options">{[...new Set(modules.map((m) => m.provider))].sort().map((value) => <option key={value} value={value} />)}</datalist>
                <div className="full"><button type="submit" className="button primary" disabled={busy}>{busy ? "Registering…" : "Register module"}</button></div>
              </form>
            </section>
          )}
          {activeModule && <Suspense fallback={<p role="status">Loading module…</p>}><ModuleDetail key={moduleHash(activeModule)} module={activeModule} identity={identity} route={route} onSaved={refresh} onDeleted={() => { setModules((previous) => previous.filter((item) => moduleHash(item) !== moduleHash(activeModule))); window.location.hash = "#modules"; }} /></Suspense>}
          {!activeModule && route !== "#modules" && <section className="empty"><h2>Module not found</h2><p>The module is unavailable or you do not have access.</p><a className="button secondary" href="#modules">Back to modules</a></section>}
          {!activeModule && route === "#modules" && <section className="library">
            <div className="library-heading"><div><h2>Registered modules</h2><p className="muted">Browse modules available to your account.</p></div><span className="count">{modules.length} {modules.length === 1 ? "module" : "modules"}</span></div>
            {modules.length === 0 ? (
              <div className="empty"><div className="empty-icon" aria-hidden="true">▦</div><h3>No modules yet</h3><p>Registered modules will appear here.</p>{identity.role !== "reader" && <button className="button secondary" onClick={() => setShowPublish(true)}>Register your first module</button>}</div>
            ) : (
              <div className="module-list">
                {modules.map((m) => (
                  <a className="module-row" href={moduleHash(m)} key={`${m.namespace}/${m.name}/${m.provider}`}>
                    <span className="module-icon" aria-hidden="true">▧</span>
                    <div className="module-info"><h3>{m.name} <span className="provider">{m.provider}</span></h3><small>{m.namespace} / {m.name} / {m.provider}</small>
                      {m.versions.length === 0 ? <p>No versions published yet.</p> : <p>{m.versions.length} {m.versions.length === 1 ? "version" : "versions"} · {m.downloads.toLocaleString()} downloads</p>}
                    </div>
                    <span className="module-chevron" aria-hidden="true">›</span>
                  </a>
                ))}
              </div>
            )}
          </section>}
          <p className="footnote">Published versions are pinned to Git commits and downloaded from this registry.</p>
          </>}
        </div>
      </main>
    </div>
  );
}

export default App;
