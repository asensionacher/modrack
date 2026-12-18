import { useEffect, useState } from "react";
import CodeSnippet from "./CodeSnippet";
import { request, type Identity } from "./api";

type State = { id: string; namespace: string; name: string; locked: boolean; has_state: boolean; updated_at: string };

export default function StateArea({ identity }: { identity: Identity }) {
  const [states, setStates] = useState<State[] | null>(null);
  const [error, setError] = useState("");

  useEffect(() => {
    const controller = new AbortController();
    request<State[]>("/api/v1/states", { signal: controller.signal })
      .then(setStates)
      .catch((err: Error) => { if (!controller.signal.aborted) setError(err.message); });
    return () => controller.abort();
  }, []);

  return <>
    <div className="page-heading"><div><p className="eyebrow">Your infrastructure library</p><h1>States</h1><p className="muted">Remote Terraform states available to your account.</p></div></div>
    {error ? <p className="error" role="alert">{error}</p> : !states ? <p role="status">Loading states…</p> :
      <section className="library">
        <div className="library-heading"><div><h2>State workspaces</h2><p className="muted">Terraform creates a workspace when you initialize its remote backend.</p></div><span className="count">{states.length} {states.length === 1 ? "workspace" : "workspaces"}</span></div>
        {states.length === 0 ? <div className="empty"><h3>No states yet</h3><p>Initialize a Terraform remote backend to create a workspace.</p></div> :
          <div className="state-list">{states.map((item) => {
            const snippet = `terraform {\n  backend "remote" {\n    hostname     = "${identity.module_registry_host || window.location.host}"\n    organization = "${item.namespace}"\n    workspaces {\n      name = "${item.name}"\n    }\n  }\n}`;
            return <details className="state-row" key={item.id}>
              <summary><span><strong>{item.name}</strong><small>{item.namespace} / {item.name}</small></span><span className="state-status"><span className={item.locked ? "unpublished-badge" : "published-badge"}>{item.locked ? "Locked" : item.has_state ? "Available" : "No state yet"}</span><span className="state-chevron" aria-hidden="true">⌄</span></span></summary>
              <div className="state-details"><p className="muted">Updated {new Date(item.updated_at).toLocaleString()}. State contents can include secrets.</p><p>Use this backend configuration:</p><CodeSnippet language="hcl" code={snippet} /></div>
            </details>;
          })}</div>}
      </section>}
  </>;
}
