import { useCallback, useEffect, useState, type FormEvent } from "react";
import CodeSnippet from "./CodeSnippet";
import { request, type Identity } from "./api";

type State = { id: string; namespace: string; name: string; locked: boolean; has_state: boolean; deleted: boolean; client: string; created_by?: string; version_id?: string; updated_at: string };

function writerLabel(client: string) {
  if (client === "opentofu") return "OpenTofu (reported)";
  if (client === "terraform") return "Terraform (reported)";
  if (client === "terraform-compatible") return "Terraform-compatible (inferred)";
  return "Unknown";
}

async function stateContent(item: State) {
  const response = await fetch(`/api/v1/states/${encodeURIComponent(item.id)}/content`, { credentials: "same-origin", cache: "no-store" });
  if (!response.ok) {
    const body = await response.json().catch(() => ({})) as { error?: string };
    throw new Error(body.error || "Could not load state.");
  }
  const version = response.headers.get("X-State-Version");
  if (!version) throw new Error("Missing state version.");
  return { text: await response.text(), version };
}

export default function StateArea({ identity }: { identity: Identity }) {
  const [states, setStates] = useState<State[] | null>(null);
  const [error, setError] = useState("");
  const refresh = useCallback(async () => { setStates(await request<State[]>("/api/v1/states")); }, []);

  useEffect(() => {
    const controller = new AbortController();
    request<State[]>("/api/v1/states", { signal: controller.signal })
      .then(setStates)
      .catch((err: Error) => { if (!controller.signal.aborted) setError(err.message); });
    return () => controller.abort();
  }, []);

  return <>
    <div className="page-heading"><div><p className="eyebrow">Your infrastructure library</p><h1>States</h1><p className="muted">Remote Terraform and OpenTofu states available to your account.</p></div></div>
    {error ? <p className="error" role="alert">{error}</p> : !states ? <p role="status">Loading states…</p> :
      <section className="library">
        <div className="library-heading"><div><h2>State workspaces</h2><p className="muted">State files can contain secrets. Reported clients are not guaranteed identities.</p></div><span className="count">{states.length} {states.length === 1 ? "workspace" : "workspaces"}</span></div>
        {states.length === 0 ? <div className="empty"><h3>No states yet</h3><p>Initialize a remote backend to create a workspace.</p></div> :
          <div className="state-list">{states.map((item) => <StateRow key={item.id} item={item} identity={identity} refresh={refresh} />)}</div>}
      </section>}
  </>;
}

function StateRow({ item, identity, refresh }: { item: State; identity: Identity; refresh: () => Promise<void> }) {
  const canManage = (identity.role === "admin" || identity.role === "publisher") && (identity.namespace === "*" || identity.namespace === item.namespace);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [busy, setBusy] = useState(false);
  const [editor, setEditor] = useState<string | null>(null);
  const [editVersion, setEditVersion] = useState("");
  const path = `/api/v1/states/${encodeURIComponent(item.id)}`;
  const snippet = `terraform {\n  backend "remote" {\n    hostname     = "${identity.module_registry_host || window.location.host}"\n    organization = "${item.namespace}"\n    workspaces {\n      name = "${item.name}"\n    }\n  }\n}`;

  async function run(action: () => Promise<void>) {
    setBusy(true); setError(""); setNotice("");
    try { await action(); } catch (err) { setError(err instanceof Error ? err.message : "State operation failed."); }
    finally { setBusy(false); }
  }
  async function download() {
    const result = await stateContent(item);
    const url = URL.createObjectURL(new Blob([result.text], { type: "application/json" }));
    const link = document.createElement("a");
    link.href = url; link.download = `${item.name}.tfstate`; link.click();
    URL.revokeObjectURL(url);
  }
  async function edit() {
    const result = await stateContent(item);
    setEditor(result.text); setEditVersion(result.version);
  }
  async function save(event: FormEvent) {
    event.preventDefault();
    if (editor === null || !window.confirm("Save this state as a new version? Incorrect changes can damage your infrastructure. Download a backup first.")) return;
    await run(async () => {
      const response = await fetch(`${path}/content`, {
        method: "PUT", credentials: "same-origin", cache: "no-store",
        headers: { "Content-Type": "application/json", "X-State-Version": editVersion }, body: editor,
      });
      if (!response.ok) {
        const body = await response.json().catch(() => ({})) as { error?: string };
        throw new Error(body.error || "Could not save state.");
      }
      setEditor(null); setEditVersion(""); await refresh(); setNotice("State saved as a new version.");
    });
  }
  async function changeDeleted() {
    if (!window.confirm(item.deleted ? `Restore ${item.namespace}/${item.name}?` : `Delete ${item.namespace}/${item.name}? Its history will be retained for recovery, but clients cannot access it until restored.`)) return;
    await run(async () => {
      await request(item.deleted ? `${path}/restore` : path, { method: item.deleted ? "POST" : "DELETE" });
      setEditor(null); await refresh();
      setNotice(item.deleted ? "Workspace restored." : "Workspace deleted and retained for recovery.");
    });
  }
  async function purge() {
    if (!window.confirm(`Permanently delete ${item.namespace}/${item.name} and all its state versions from the database? This cannot be undone and does not delete infrastructure. Backups and database logs may still contain copies.`)) return;
    await run(async () => {
      await request(`${path}/purge`, { method: "DELETE" });
      await refresh();
    });
  }
  return <details className="state-row">
    <summary><span><strong>{item.name}</strong><small>{item.namespace} / {item.name}</small></span><span className="state-status"><span className={item.locked || item.deleted ? "unpublished-badge" : "published-badge"}>{item.deleted ? "Deleted" : item.locked ? "Locked" : item.has_state ? "Available" : "No state yet"}</span><span className="state-chevron" aria-hidden="true">⌄</span></span></summary>
    <div className="state-details">
      <p className="muted">Updated {new Date(item.updated_at).toLocaleString()}. {item.has_state && <>Created by: {item.created_by || "Unknown"}. Last writer: {writerLabel(item.client)}.</>}</p>
      {!item.deleted && <><p>Use this backend configuration:</p><CodeSnippet language="hcl" code={snippet} /></>}
      {canManage && <div className="state-actions">
        {!item.deleted && item.has_state && <><button className="button secondary" disabled={busy} onClick={() => void run(download)}>Download</button><button className="button secondary" disabled={busy || item.locked} onClick={() => editor === null ? void run(edit) : setEditor(null)}>{editor === null ? "Edit / upload" : "Close editor"}</button></>}
        <button className={`button ${item.deleted ? "secondary" : "danger"}`} disabled={busy || item.locked} onClick={() => void changeDeleted()}>{item.deleted ? "Restore" : "Delete"}</button>
        {item.deleted && <button className="button danger" disabled={busy || item.locked} onClick={() => void purge()}>Delete permanently</button>}
      </div>}
      {error && <p className="error" role="alert">{error}</p>}{notice && <p className="notice" role="status">{notice}</p>}
      {editor !== null && !item.deleted && <form className="state-editor" onSubmit={(event) => void save(event)}>
        <h3>Edit state JSON</h3><p className="muted">Preserve the lineage and increase the serial. State contents may contain secrets. Changes are saved as a new version.</p>
        <label>Upload a state file<input type="file" accept=".tfstate,.json,application/json" disabled={busy} onChange={(event) => {
          const file = event.target.files?.[0];
          if (!file) return;
          if (file.size > 16 * 1024 * 1024) { setError("State exceeds 16 MiB."); return; }
          void file.text().then(setEditor).catch(() => setError("Could not read the file."));
        }} /></label>
        <label>State JSON<textarea value={editor} spellCheck={false} onChange={(event) => setEditor(event.target.value)} /></label>
        <button className="button primary" disabled={busy || item.locked} type="submit">Save state</button>
      </form>}
    </div>
  </details>;
}
