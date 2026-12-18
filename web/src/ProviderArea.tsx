import { useCallback, useEffect, useState, type FormEvent } from "react";
import ReactMarkdown from "react-markdown";
import remarkGfm from "remark-gfm";
import rehypePrism from "./highlight";
import CodeSnippet from "./CodeSnippet";
import { request, type Identity, type Tag } from "./api";

type Package = { os: string; arch: string; filename: string; sha256: string };
type Version = { version: string; tag: string; protocols: string[]; platforms: Package[]; created_at?: string };
type Provider = { host: string; namespace: string; name: string; repository: string; documentation_dir: string; versions: Version[] };
type Draft = Omit<Provider, "versions">;

const providerHash = (p: Draft) => `#providers/${[p.host, p.namespace, p.name].map(encodeURIComponent).join("/")}`;
const providerPath = (p: Draft) => `/api/v1/providers/${[p.host, p.namespace, p.name].map(encodeURIComponent).join("/")}`;
const emptyDraft = (identity: Identity): Draft => ({ host: identity.module_registry_host || "tf.registry.lan", namespace: "", name: "", repository: "", documentation_dir: "docs" });
function decode(value: string) { try { return decodeURIComponent(value); } catch { return ""; } }

export default function ProviderArea({ identity, route }: { identity: Identity; route: string }) {
  const [items, setItems] = useState<Provider[] | null>(null);
  const [error, setError] = useState("");
  const [showRegister, setShowRegister] = useState(false);
  const [draft, setDraft] = useState(() => emptyDraft(identity));
  const [busy, setBusy] = useState(false);
  const selected = items?.find((p) => route === providerHash(p) || route.startsWith(`${providerHash(p)}/`));
  const refresh = useCallback(async () => { setItems(await request<Provider[]>("/api/v1/providers")); }, []);
  useEffect(() => { let active = true; request<Provider[]>("/api/v1/providers").then((value) => { if (active) setItems(value); }).catch((err: Error) => { if (active) setError(err.message); }); return () => { active = false; }; }, []);
  async function register(event: FormEvent) {
    event.preventDefault(); setBusy(true); setError("");
    try {
      await request("/api/v1/providers", { method: "POST", body: JSON.stringify(draft) });
      await refresh(); setShowRegister(false); window.location.hash = providerHash(draft); setDraft(emptyDraft(identity));
    } catch (err) { setError(err instanceof Error ? err.message : "Could not register provider."); }
    finally { setBusy(false); }
  }
  if (!items) return <>{error ? <p className="error" role="alert">{error}</p> : <p role="status">Loading providers…</p>}</>;
  if (selected) return <ProviderDetail key={providerHash(selected)} provider={selected} identity={identity} route={route} refresh={refresh} onDeleted={() => { setItems((previous) => previous?.filter((item) => providerHash(item) !== providerHash(selected)) || null); window.location.hash = "#providers"; }} />;
  if (route !== "#providers") return <section className="empty"><h2>Provider not found</h2><p>The provider is unavailable or you do not have access.</p><a href="#providers">Back to providers</a></section>;
  return <>
    <div className="page-heading"><div><p className="eyebrow">Your infrastructure library</p><h1>Providers</h1><p className="muted">Publish trusted provider packages for Terraform.</p></div>{identity.role !== "reader" && <button className="button primary" onClick={() => setShowRegister(!showRegister)}>{showRegister ? "Cancel" : "+ Register provider"}</button>}</div>
    {error && <p className="error" role="alert">{error}</p>}
    {showRegister && <section className="publish-panel"><h2>Register a provider</h2><p className="muted">Choose its source identity and Git repository. The source hostname distinguishes a private provider from a public provider mirrored locally.</p>
      <form className="publish-form" onSubmit={(event) => void register(event)}>
        {([["host", "Source hostname", "registry.terraform.io"], ["namespace", "Namespace", "hashicorp"], ["name", "Provider name", "random"], ["repository", "Git repository URL", "https://github.com/team/provider.git"]] as const).map(([field, label, placeholder]) =>
          <label key={field} className={field === "repository" ? "full" : ""}>{label}<input required type={field === "repository" ? "url" : "text"} value={draft[field]} placeholder={placeholder} onChange={(event) => setDraft({ ...draft, [field]: event.target.value })} /></label>)}
        <label className="full">Documentation folder<input required value={draft.documentation_dir} placeholder="docs" onChange={(event) => setDraft({ ...draft, documentation_dir: event.target.value })} /><small className="muted">Path relative to the repository root. Use . for the root.</small></label>
        <div className="full"><button type="submit" className="button primary" disabled={busy}>{busy ? "Registering…" : "Register provider"}</button></div>
      </form></section>}
    <section className="library"><div className="library-heading"><div><h2>Registered providers</h2><p className="muted">Browse providers available to your account.</p></div><span className="count">{items.length} {items.length === 1 ? "provider" : "providers"}</span></div>
      {items.length === 0 ? <div className="empty"><h3>No providers yet</h3><p>Registered providers will appear here.</p></div> : <div className="module-list">{items.map((p) =>
        <a className="module-row" href={providerHash(p)} key={providerHash(p)}><span className="module-icon" aria-hidden="true">◇</span><div className="module-info"><h3>{p.name}</h3><small>{p.host}/{p.namespace}/{p.name}</small><p>{p.versions.length} published {p.versions.length === 1 ? "version" : "versions"}</p></div><span className="module-chevron" aria-hidden="true">›</span></a>)}</div>}
    </section>
  </>;
}

function ProviderDetail({ provider: p, identity, route, refresh, onDeleted }: { provider: Provider; identity: Identity; route: string; refresh: () => Promise<void>; onDeleted: () => void }) {
  const canPublish = identity.role !== "reader" && (identity.namespace === "*" || identity.namespace === p.namespace);
  const base = providerHash(p);
  const parts = route.slice(base.length).split("/").filter(Boolean);
  const requestedVersion = parts[0] && parts[0] !== "_" ? decode(parts[0]) : "";
  const page = parts[1] ? decode(parts[1]) : "";
  const [tags, setTags] = useState<Tag[]>([]);
  const [docs, setDocs] = useState<Record<string, string> | null>(null);
  const [error, setError] = useState("");
  const [tagError, setTagError] = useState("");
  const [notice, setNotice] = useState("");
  const [selectedTag, setSelectedTag] = useState("");
  const [protocols, setProtocols] = useState("");
  const [files, setFiles] = useState<File[]>([]);
  const [busy, setBusy] = useState(false);
  const versions = canPublish ? [...new Set([...p.versions.map((v) => v.version), ...tags.map((v) => v.version)])] : p.versions.map((v) => v.version);
  const version = requestedVersion || versions[0] || "";
  const published = p.versions.find((v) => v.version === version);
  const path = providerPath(p);
  const loadTags = useCallback(async () => { if (canPublish) setTags(await request<Tag[]>(`${path}/tags`)); }, [canPublish, path]);
  useEffect(() => { let active = true; if (canPublish) request<Tag[]>(`${path}/tags`).then((value) => { if (active) setTags(value); }).catch((err: Error) => { if (active) setTagError(err.message); }); return () => { active = false; }; }, [canPublish, path, p.versions]);
  useEffect(() => {
    if (!version || !versions.includes(version)) { setDocs(null); return; }
    let active = true; const controller = new AbortController(); setDocs(null); setError("");
    request<Record<string, string>>(`${path}/${encodeURIComponent(version)}/documentation`, { signal: controller.signal }).then((value) => { if (active) setDocs(value); }).catch((err: Error) => { if (active) setError(err.message); });
    return () => { active = false; controller.abort(); };
  }, [path, version, p.versions]);
  async function publish(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (fileError || files.length === 0) return;
    setBusy(true); setError(""); setNotice("");
    try {
      const body = new FormData();
      body.append("metadata", JSON.stringify({ tag: selectedTag, protocols: protocols.split(",").map((item) => item.trim()).filter(Boolean) }));
      files.forEach((file) => body.append("files", file));
      await request(`${path}/versions`, { method: "POST", body });
      await Promise.all([refresh(), loadTags()]); setFiles([]); setSelectedTag(""); setNotice("Provider version published.");
      (event.target as HTMLFormElement).reset();
    } catch (err) { setError(err instanceof Error ? err.message : "Could not publish version."); }
    finally { setBusy(false); }
  }
  async function deleteProvider() {
    if (!window.confirm(`Permanently delete ${p.host}/${p.namespace}/${p.name}? All published versions and package records will be removed. Shared cached files will remain. This cannot be undone.`)) return;
    setBusy(true); setError("");
    try {
      await request(path, { method: "DELETE" });
      onDeleted();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not delete provider.");
      setBusy(false);
    }
  }
  const docsPaths = docs ? Object.keys(docs).sort() : [];
  const start = docsPaths.find((name) => name.toLowerCase() === "docs/index.md") || docsPaths.find((name) => name.toLowerCase() === "readme.md") || docsPaths[0];
  const doc = page && page !== "versions" ? page : start;
  const link = (v: string, selectedPage: string) => `${base}/${encodeURIComponent(v)}/${encodeURIComponent(selectedPage)}`;
  const text = doc && docs?.[doc] ? docs[doc].replace(/^---\r?\n[\s\S]*?\r?\n---\r?\n/, "") : "";
  const unpublished = tags.filter((tag) => !tag.enabled && !tag.missing);
  const selectedVersion = unpublished.find((tag) => tag.name === selectedTag)?.version || "";
  const prefix = `terraform-provider-${p.name}_${selectedVersion}_`;
  const platforms = files.map((file) => {
    if (!selectedVersion || !file.name.startsWith(prefix) || !file.name.endsWith(".zip")) return null;
    const match = /^([a-z0-9]{1,32})_([a-z0-9]{1,32})$/.exec(file.name.slice(prefix.length, -4));
    return match ? `${match[1]}/${match[2]}` : null;
  });
  const fileError = files.length > 32 ? "Choose no more than 32 platform packages."
    : files.some((file) => file.size > 512 * 1024 * 1024) ? "Each ZIP must be 512 MiB or smaller."
    : files.length > 0 && platforms.some((platform) => !platform) ? "Each filename must match the selected provider version and include its OS and architecture."
    : new Set(platforms).size !== platforms.length ? "Choose only one ZIP for each OS and architecture."
    : "";
  const snippet = `terraform {\n  required_providers {\n    ${p.name.replaceAll("-", "_")} = {\n      source  = "${p.host}/${p.namespace}/${p.name}"\n      version = "${version}"\n    }\n  }\n}`;
  return <>
    <nav className="detail-breadcrumb" aria-label="Breadcrumb"><a href="#providers">Providers</a><span>/</span><span>{p.namespace}</span><span>/</span><span>{p.name}</span></nav>
    <div className="detail-title"><div className="detail-identity"><span className="module-icon detail-icon" aria-hidden="true">◇</span><div><h1>{p.name}</h1><p className="muted">{p.host}/{p.namespace}/{p.name}</p></div></div><div className="detail-controls">
      {versions.length > 0 && <><label className="visually-hidden" htmlFor="provider-version">Provider version</label><select id="provider-version" value={version} onChange={(event) => { window.location.hash = link(event.target.value, ""); }}>{versions.map((v) => <option key={v} value={v}>Version {v}{p.versions.some((item) => item.version === v) ? " · Published" : " · Unpublished"}</option>)}</select></>}
      <a className="button secondary" href={p.repository} target="_blank" rel="noopener noreferrer">View source ↗</a>{canPublish && <button className="button danger" disabled={busy} onClick={() => void deleteProvider()}>{busy ? "Working…" : "Delete provider"}</button>}</div></div>
    <div className="detail-meta"><span>Published versions: <strong>{p.versions.length}</strong></span>{published && <span>Platforms: <strong>{published.platforms.map((platform) => `${platform.os}/${platform.arch}`).join(", ")}</strong></span>}</div>
    <nav className="detail-tabs" aria-label="Provider sections"><a href={link(version || "_", "")} aria-current={page !== "versions" ? "page" : undefined}>Documentation</a><a href={link(version || "_", "versions")} aria-current={page === "versions" ? "page" : undefined}>Versions</a></nav>
    {tagError && <p className="error" role="alert">{tagError}</p>}{error && <p className="error" role="alert">{error}</p>}{notice && <p className="notice" role="status">{notice}</p>}
    {page === "versions" ? <section className="version-panel"><h2>Versions</h2><p className="muted">Published versions and packages are immutable and pinned to their original Git commits.</p>
      {p.versions.length > 0 && <ul className="published-versions">{p.versions.map((v) => <li key={v.version}><a href={link(v.version, "")}>{v.version}</a> <span className="published-badge">Published</span> {v.platforms.map((x) => `${x.os}/${x.arch}`).join(", ")}</li>)}</ul>}
      {canPublish && <form onSubmit={(event) => void publish(event)}><h3>Publish a version</h3><p className="muted">Add one release ZIP for each OS and architecture before publishing. Published packages cannot be changed.</p>
        <label htmlFor="provider-tag">Version</label><select id="provider-tag" value={selectedTag} required onChange={(event) => setSelectedTag(event.target.value)}><option value="">Select a version</option>{unpublished.map((tag) => <option key={tag.name} value={tag.name}>{tag.version}</option>)}</select>
        <label htmlFor="provider-protocols">Provider protocols, separated by commas</label><input id="provider-protocols" required value={protocols} onChange={(event) => setProtocols(event.target.value)} placeholder="For example, 5.0 or 6.0" />
        <label htmlFor="provider-files">Add platform ZIP files</label><input id="provider-files" type="file" accept=".zip,application/zip" multiple required={files.length === 0} disabled={!selectedVersion || busy} aria-describedby="provider-files-help" onChange={(event) => {
          const chosen = Array.from(event.target.files || []);
          setFiles((previous) => [...previous, ...chosen]);
          event.target.value = "";
        }} />
        <p className="muted" id="provider-files-help">Add files one at a time or together. Filename: terraform-provider-NAME_VERSION_OS_ARCH.zip</p>
        {files.length > 0 && <ul className="provider-files">{files.map((file, index) => <li key={`${file.name}-${index}`}><span><strong>{platforms[index] || "Unrecognized platform"}</strong><small>{file.name}</small></span><button type="button" className="text-button" disabled={busy} onClick={() => setFiles((previous) => previous.filter((_, position) => position !== index))} aria-label={`Remove ${file.name}`}>Remove</button></li>)}</ul>}
        {fileError && <p className="error" role="alert">{fileError}</p>}
        <button className="button primary" type="submit" disabled={busy || !unpublished.length || !!fileError}>{busy ? "Publishing…" : "Publish version"}</button>
      </form>}</section> : <div className="provider-doc-layout"><nav className="provider-doc-nav" aria-label="Provider documentation">{docsPaths.map((name) => <a key={name} href={link(version, name)} aria-current={doc === name ? "page" : undefined}>{name.replace(/^docs\//, "").replace(/\.md$/i, "").replaceAll("/", " / ").replaceAll("_", " ")}</a>)}</nav>
      <section className="detail-documentation">{!version ? <p className="muted">No versions available. Select Versions to publish a version.</p> : !versions.includes(version) ? <p className="error">This version is unavailable.</p> : !docs && !error ? <p role="status">Loading documentation…</p> : text ? <div className="markdown"><ReactMarkdown remarkPlugins={[remarkGfm]} rehypePlugins={[[rehypePrism, { ignoreMissing: true }]]} skipHtml components={{ img: ({ alt }) => <span>[Image: {alt || "image"}]</span>, a: ({ href, children }) => href && /^https?:\/\//i.test(href) ? <a href={href} target="_blank" rel="noopener noreferrer">{children}</a> : <span>{children}</span> }}>{text}</ReactMarkdown></div> : <p className="muted">No Markdown documentation is available for this version.</p>}</section>
      {published && <aside className="detail-aside"><section className="detail-box"><h2>Use this provider</h2><p>Add this configuration and run <code>terraform init</code>.</p><CodeSnippet language="hcl" code={snippet} /></section></aside>}
    </div>}
  </>;
}
