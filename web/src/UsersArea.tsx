import { useEffect, useState, type FormEvent } from "react";
import { request, type Identity } from "./api";

type User = Required<Pick<Identity, "username" | "role" | "namespace">>;
const emptyUser = { username: "", password: "", role: "reader", namespace: "" };

export default function UsersArea() {
  const [users, setUsers] = useState<User[] | null>(null);
  const [form, setForm] = useState(emptyUser);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");

  useEffect(() => {
    let active = true;
    request<User[]>("/api/v1/users").then((value) => {
      if (active) setUsers(value);
    }).catch((err: Error) => {
      if (active) setError(err.message);
    });
    return () => { active = false; };
  }, []);

  async function createUser(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setBusy(true); setError(""); setNotice("");
    try {
      const user = await request<User>("/api/v1/users", { method: "POST", body: JSON.stringify(form) });
      setUsers((previous) => [...(previous || []), user].sort((a, b) => a.username.localeCompare(b.username)));
      setForm(emptyUser);
      setNotice(`Account ${user.username} created.`);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not create user.");
    } finally { setBusy(false); }
  }

  return <>
    <div className="page-heading"><div><h1>Users</h1><p className="muted">Create local accounts and assign namespace access.</p></div></div>
    <section className="publish-panel">
      <h2>Create a user</h2>
      <p className="muted">Passwords must be 12–72 bytes. Share them securely; password changes and recovery are not yet available.</p>
      <form className="publish-form" onSubmit={createUser}>
        <label>Username<input name="username" required maxLength={128} autoComplete="off" spellCheck={false} value={form.username} onChange={(e) => setForm({ ...form, username: e.target.value })} /></label>
        <label>Initial password<input name="password" type="password" required minLength={12} maxLength={72} autoComplete="new-password" value={form.password} onChange={(e) => setForm({ ...form, password: e.target.value })} /></label>
        <label>Role<select name="role" className="user-select" value={form.role} onChange={(e) => setForm({ ...form, role: e.target.value })}><option value="reader">Reader</option><option value="publisher">Publisher (read and write)</option><option value="admin">Admin</option></select></label>
        <label>Namespace<input name="namespace" required maxLength={64} autoComplete="off" spellCheck={false} placeholder="team or * for all namespaces" value={form.namespace} onChange={(e) => setForm({ ...form, namespace: e.target.value })} /></label>
        <div className="full"><button type="submit" className="button primary" disabled={busy || !users}>{busy ? "Creating…" : "Create user"}</button></div>
      </form>
      {error && <p className="error" role="alert">{error}</p>}
      {notice && <p className="notice" role="status">{notice}</p>}
    </section>
    <section className="library"><div className="library-heading"><div><h2>Accounts</h2><p className="muted">Only global administrators can manage users.</p></div></div>
      {!users ? <p className="user-loading" role="status">{error ? "Accounts could not be loaded." : "Loading users…"}</p> : users.length === 0 ? <p className="user-loading">No accounts found.</p> : <div className="user-list">{users.map((user) => <div className="user-row" key={user.username}><strong>{user.username}</strong><span>{user.role}</span><span>{user.namespace === "*" ? "All namespaces" : user.namespace}</span></div>)}</div>}
    </section>
  </>;
}
