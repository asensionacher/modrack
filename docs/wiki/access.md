---
layout: guide
title: Access and users
nav: access
permalink: /wiki/access/
---

# Access and users

## Roles and tokens

`REGISTRY_TOKENS` is a JSON array of grants. Each entry has a unique token of at least 32 characters, a `role` (`reader`, `publisher`, or `admin`), and a `namespace` (or `*` for all namespaces). Tokens are loaded at startup; changing or revoking them requires updating the environment and restarting the server. Configure secrets through your deployment platform rather than committing them to Git.

| Role | Current permissions |
| --- | --- |
| Reader | List permitted modules and providers, download published versions, and read state contents in the permitted namespace. |
| Publisher | Reader permissions, module and provider publication, and state creation and modification within the permitted namespace. |
| Admin | Publisher permissions. An Admin with the `*` namespace can also list and create local accounts. |

### Create local users

Sign in as an Admin with access to all namespaces and open **Users**. Provide a
username, an initial password of 12–72 bytes, a role, and a namespace (or `*`
for all namespaces). Select **Publisher (read and write)** for users who need
to publish modules and providers and modify state. Only global Admins can create
accounts, including other administrators. Share initial passwords securely.
Existing account roles cannot currently be changed, and password rotation,
recovery, and deletion are not yet available. Plan access accordingly.

Tokens provide access to registry metadata, published Git snapshots, provider packages, and state within the permitted namespace. Browser sign-in uses a separate opaque, HttpOnly, SameSite-Strict session cookie. Sessions expire after 12 hours and are revoked on sign-out. Terraform login tokens are limited to Terraform registry, mirror, Git download, and state endpoints and inherit the account's current namespace permissions. They expire after 30 days; Terraform does not refresh them automatically. To invalidate all of your Terraform login tokens and pending authorizations, select **Revoke Terraform access** in the web application. Browser sign-out and `terraform logout` do not revoke tokens on the server. Local passwords are stored as bcrypt hashes. Sign-in attempts are limited per connecting IP in each process; deployments behind a proxy need additional centralized rate limiting. The proxy must not be bypassable.
