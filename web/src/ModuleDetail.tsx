import { useEffect, useState, type FormEvent } from "react";
import ReactMarkdown from "react-markdown";
import remarkGfm from "remark-gfm";
import rehypePrism from "./highlight";
import CodeSnippet from "./CodeSnippet";
import { moduleHash, modulePath, request, type DownloadStats, type Identity, type Module, type Tag } from "./api";

type Input = { name: string; description: string; type: string; default: string; required: boolean; sensitive: boolean };
type Output = { name: string; description: string; sensitive: boolean };
type Document = { readme: string; inputs: Input[]; outputs: Output[]; warnings: string[] };
type DetailVersion = { version: string; enabled: boolean; created_at?: string };
type Tab = "readme" | "inputs" | "outputs" | "versions";

function decode(value: string) {
  try { return decodeURIComponent(value); } catch { return ""; }
}

function detailHash(module: Module, version: string, tab: Tab) {
  return `${moduleHash(module)}/${encodeURIComponent(version)}/${tab}`;
}

function DocumentationContent({ tab, document }: { tab: Tab; document: Document }) {
  if (tab === "readme") {
    return document.readme ? <div className="markdown">
      <ReactMarkdown remarkPlugins={[remarkGfm]} rehypePlugins={[[rehypePrism, { ignoreMissing: true }]]} skipHtml components={{
        img: ({ alt }) => <span className="muted">[Image: {alt || "image"}]</span>,
        a: ({ href, children }) => href && /^https?:\/\//i.test(href)
          ? <a href={href} target="_blank" rel="noopener noreferrer">{children}</a>
          : <span>{children}</span>,
      }}>{document.readme}</ReactMarkdown>
    </div> : <p className="muted">This version does not contain a README in the module root.</p>;
  }
  if (tab === "inputs") {
    return document.inputs.length ? <div className="declarations">
      {document.inputs.map((input) => <article className="declaration" key={input.name}>
        <h3><code>{input.name}</code> {input.required && <span className="required-badge">Required</span>}{input.sensitive && <span className="sensitive-badge">Sensitive</span>}</h3>
        {input.description && <p>{input.description}</p>}
        <dl><div><dt>Type</dt><dd><code>{input.type}</code></dd></div>{!input.required && <div><dt>Default</dt><dd><code>{input.default}</code></dd></div>}</dl>
      </article>)}
    </div> : <p className="muted">No inputs are declared in the module root.</p>;
  }
  return document.outputs.length ? <div className="declarations">
    {document.outputs.map((output) => <article className="declaration" key={output.name}>
      <h3><code>{output.name}</code> {output.sensitive && <span className="sensitive-badge">Sensitive</span>}</h3>
      {output.description && <p>{output.description}</p>}
    </article>)}
  </div> : <p className="muted">No outputs are declared in the module root.</p>;
}

export default function ModuleDetail({ module, identity, route, onSaved, onDeleted }: { module: Module; identity: Identity; route: string; onSaved: () => Promise<void>; onDeleted: () => void }) {
  const canPublish = identity.role !== "reader" && (identity.namespace === "*" || identity.namespace === module.namespace);
  const parts = route.slice(moduleHash(module).length).split("/").filter(Boolean);
  const requestedVersion = parts[0] && parts[0] !== "_" ? decode(parts[0]) : "";
  const tab: Tab = parts[1] === "inputs" || parts[1] === "outputs" || parts[1] === "versions" ? parts[1] : "readme";
  const [tags, setTags] = useState<Tag[] | null>(null);
  const [tagError, setTagError] = useState("");
  const [reloadTags, setReloadTags] = useState(0);
  const [selectedTags, setSelectedTags] = useState<string[]>([]);
  const [saving, setSaving] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [deleteError, setDeleteError] = useState("");
  const [saveError, setSaveError] = useState("");
  const [notice, setNotice] = useState("");
  const [statsVersion, setStatsVersion] = useState("");
  const [stats, setStats] = useState<DownloadStats | null>(null);
  const [statsError, setStatsError] = useState("");
  const [document, setDocument] = useState<Document | null>(null);
  const [documentError, setDocumentError] = useState("");
  const [documentRevision, setDocumentRevision] = useState(0);
  const versions: DetailVersion[] = canPublish && tags
    ? tags.map((tag) => ({ version: tag.version, enabled: tag.enabled, created_at: module.versions.find((item) => item.version === tag.version)?.created_at }))
    : module.versions.map((item) => ({ ...item, enabled: true }));
  const defaultVersion = versions.find((item) => item.enabled) || versions[0];
  const chosen = requestedVersion ? versions.find((item) => item.version === requestedVersion) : defaultVersion;
  const selectedVersion = requestedVersion || chosen?.version || "";
  const path = modulePath(module);

  useEffect(() => {
    if (!requestedVersion && chosen) {
      window.history.replaceState(null, "", detailHash(module, chosen.version, tab));
      window.dispatchEvent(new Event("hashchange"));
    }
  }, [module, requestedVersion, chosen?.version, tab]);

  useEffect(() => {
    if (!canPublish) return;
    let active = true;
    const controller = new AbortController();
    setTags(null); setTagError("");
    request<Tag[]>(`${path}/tags`, { signal: controller.signal }).then((items) => {
      if (active) { setTags(items); setSelectedTags(items.filter((tag) => tag.enabled).map((tag) => tag.name)); }
    }).catch((err: Error) => { if (active) setTagError(err.message); });
    return () => { active = false; controller.abort(); };
  }, [canPublish, path, reloadTags, module.versions]);

  useEffect(() => {
    let active = true;
    const controller = new AbortController();
    setStats(null); setStatsError("");
    const query = statsVersion ? `?version=${encodeURIComponent(statsVersion)}` : "";
    request<DownloadStats>(`${path}/downloads${query}`, { signal: controller.signal })
      .then((result) => { if (active) setStats(result); })
      .catch((err: Error) => { if (active) setStatsError(err.message); });
    return () => { active = false; controller.abort(); };
  }, [path, statsVersion, module.downloads]);

  useEffect(() => {
    if (!selectedVersion) { setDocument(null); setDocumentError(""); return; }
    let active = true;
    const controller = new AbortController();
    setDocument(null); setDocumentError("");
    request<Document>(`${path}/${encodeURIComponent(selectedVersion)}/documentation`, { signal: controller.signal })
      .then((data) => { if (active) setDocument(data); })
      .catch((err: Error) => { if (active) setDocumentError(err.message); });
    return () => { active = false; controller.abort(); };
  }, [path, selectedVersion, documentRevision]);

  async function saveVersions(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setSaving(true); setSaveError(""); setNotice("");
    try {
      await request(`${path}/tags`, { method: "PUT", body: JSON.stringify({ tags: selectedTags }) });
      await onSaved();
      setDocumentRevision((n) => n + 1);
      setStatsVersion("");
      setNotice("Available versions updated.");
    } catch (err) {
      setSaveError(err instanceof Error ? err.message : "Could not update versions.");
    } finally { setSaving(false); }
  }

  async function deleteModule() {
    if (!window.confirm(`Permanently delete ${module.namespace}/${module.name}/${module.provider}? All versions and download statistics will be removed. Shared cached files will remain. This cannot be undone.`)) return;
    setDeleting(true); setDeleteError("");
    try {
      await request(path, { method: "DELETE" });
      onDeleted();
    } catch (err) {
      setDeleteError(err instanceof Error ? err.message : "Could not delete module.");
      setDeleting(false);
    }
  }

  const snippet = chosen?.enabled ? `module "${module.name.replaceAll("-", "_")}" {\n  source  = "${identity.module_registry_host || window.location.host}/${module.namespace}/${module.name}/${module.provider}"\n  version = "${chosen.version}"\n}` : "";
  const tabs: { id: Tab; label: string }[] = [
    { id: "readme", label: "Readme" }, { id: "inputs", label: "Inputs" }, { id: "outputs", label: "Outputs" }, { id: "versions", label: "Versions" },
  ];

  return <>
    <nav className="detail-breadcrumb" aria-label="Breadcrumb"><a href="#modules">Modules</a><span>/</span><span>{module.namespace}</span><span>/</span><span>{module.name}</span><span>/</span><span>{selectedVersion ? `v${selectedVersion}` : "No versions"}</span></nav>
    <div className="detail-title">
      <div className="detail-identity"><span className="module-icon detail-icon" aria-hidden="true">▧</span><div><h1>{module.name}</h1><p className="muted">{module.namespace}/{module.name}/{module.provider}</p></div></div>
      <div className="detail-controls">
        {versions.length > 0 && <><label className="visually-hidden" htmlFor="detail-version">Module version</label><select id="detail-version" value={chosen?.version || ""} onChange={(e) => { window.location.hash = detailHash(module, e.target.value, tab); }}>
          {!chosen && <option value="" disabled>Select a version</option>}
          {versions.map((v) => <option key={v.version} value={v.version}>Version {v.version}{v.enabled ? " · Published" : " · Unpublished"}</option>)}
        </select></>}
        <a className="button secondary" href={module.repository} target="_blank" rel="noopener noreferrer">View source ↗</a>
        {canPublish && <button className="button danger" disabled={deleting || saving} onClick={() => void deleteModule()}>{deleting ? "Deleting…" : "Delete module"}</button>}
      </div>
    </div>
    <div className="detail-meta"><span>Provider: <strong>{module.provider}</strong></span><span>Downloads: <strong>{module.downloads.toLocaleString()}</strong></span><span>Published versions: <strong>{module.versions.length}</strong></span><span>Source code: <a href={module.repository} target="_blank" rel="noopener noreferrer">{module.repository.replace(/^https:\/\//, "")}</a></span>{chosen?.created_at && <span>Published: <strong>{new Date(chosen.created_at).toLocaleDateString(undefined, { year: "numeric", month: "long", day: "numeric" })}</strong></span>}</div>
    {tagError && <p className="error" role="alert">Could not load all Git tags: {tagError} <button type="button" className="inline-button" onClick={() => setReloadTags((n) => n + 1)}>Retry</button></p>}
    {deleteError && <p className="error" role="alert">{deleteError}</p>}
    {notice && <p className="notice" role="status">{notice}</p>}
    <nav className="detail-tabs" aria-label="Module sections">{tabs.map((item) => <a key={item.id} href={selectedVersion ? detailHash(module, selectedVersion, item.id) : `${moduleHash(module)}/_/versions`} aria-current={tab === item.id ? "page" : undefined}>{item.label}{item.id === "inputs" && document ? ` (${document.inputs.length})` : ""}{item.id === "outputs" && document ? ` (${document.outputs.length})` : ""}</a>)}</nav>
    {tab === "versions" ? <section className="version-panel">
      <h2>Versions</h2>
      <p className="muted">{canPublish ? "Select the Git tags available to Terraform. Published versions remain pinned to their original commits." : "Versions available to Terraform."}</p>
      {canPublish && !tags && !tagError ? <p role="status">Loading Git tags…</p> : canPublish && tags ? <form onSubmit={saveVersions}>
        {tags.length === 0 ? <p className="muted">No semantic version tags found in this repository.</p> : <fieldset className="tag-list"><legend className="visually-hidden">Version availability</legend>{tags.map((tag) => <label key={tag.name} className="tag-row">
          <input type="checkbox" checked={selectedTags.includes(tag.name)} onChange={(e) => setSelectedTags(e.target.checked ? [...selectedTags, tag.name] : selectedTags.filter((name) => name !== tag.name))} />
          <span><strong>{tag.version}</strong> <span className={tag.enabled ? "published-badge" : "unpublished-badge"}>{tag.enabled ? "Published" : "Unpublished"}</span><small>{tag.missing ? "Tag no longer found; original commit retained" : tag.name}{tag.moved ? " · Tag moved; original commit retained" : ""}</small></span>
        </label>)}</fieldset>}
        {saveError && <p className="error" role="alert">{saveError}</p>}
        <button type="submit" className="button primary" disabled={saving || deleting}>{saving ? "Saving…" : "Save available versions"}</button>
      </form> : !canPublish && <ul className="published-versions">{versions.map((item) => <li key={item.version}><a href={detailHash(module, item.version, "readme")}>{item.version}</a> <span className="published-badge">Published</span></li>)}</ul>}
    </section> : <div className="detail-layout">
      <section className="detail-documentation">
        {!selectedVersion ? <p className="muted">{canPublish && !tags && !tagError ? "Loading versions…" : "No versions available. Select Versions to publish Git tags."}</p>
          : !chosen && (!canPublish || tags || tagError) ? <p className="error" role="alert">This version is unavailable or you do not have access.</p>
          : documentError ? <p className="error" role="alert">{documentError}</p>
          : document ? <><DocumentationContent tab={tab} document={document} />{document.warnings.length > 0 && <div className="notice" role="status">{document.warnings.map((warning) => <p key={warning}>{warning}</p>)}</div>}</>
          : <p className="muted" role="status">Loading documentation…</p>}
      </section>
      <aside className="detail-aside">
        <section className="detail-box">
          <div className="box-heading"><h2>Module downloads</h2><label className="visually-hidden" htmlFor="stats-version">Download statistics version</label><select id="stats-version" value={statsVersion} onChange={(e) => setStatsVersion(e.target.value)}><option value="">All versions</option>{versions.map((v) => <option key={v.version} value={v.version}>Version {v.version}{v.enabled ? "" : " · Unpublished"}</option>)}</select></div>
          {statsError ? <p className="muted">{statsError}</p> : stats ? <dl className="stats-list"><div><dt>Downloads this week</dt><dd>{stats.week.toLocaleString()}</dd></div><div><dt>Downloads this month</dt><dd>{stats.month.toLocaleString()}</dd></div><div><dt>Downloads this year</dt><dd>{stats.year.toLocaleString()}</dd></div><div><dt>Downloads over all time</dt><dd>{stats.total.toLocaleString()}</dd></div></dl> : <p className="muted" role="status">Loading statistics…</p>}
          <p className="stats-note">Counts successful Terraform download requests, not completed Git downloads. Periods use UTC.</p>
        </section>
        {chosen && !chosen.enabled && <p className="empty-versions">This version is unpublished and cannot be used with Terraform.</p>}
        {snippet && <section className="detail-box"><h2>Provision instructions</h2><p>Use this module in your Terraform configuration, then run <code>terraform init</code>.</p><CodeSnippet language="hcl" code={snippet} /></section>}
      </aside>
    </div>}
  </>;
}
