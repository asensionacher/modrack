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

## Personal tokens for automation

Personal tokens let Terraform, OpenTofu, and API clients authenticate without
an interactive CLI login. A user creates the token once in the web interface;
subsequent CI jobs do not need a browser or the user's password.

1. Sign in to ModRack and open **Access tokens**.
2. Enter a name, such as `CI pipeline`, and an expiry of 1–365 days. The
   default is 30 days.
3. Select **Create token** and copy the secret immediately. It is shown only
   once; ModRack stores only its hash. If it is lost, create a new token.
4. Save the secret in your CI system's secret manager and expose it to the job
   as `MODRACK_TOKEN`. Avoid logging it, enabling shell command tracing, or
   committing it to a repository.

The token inherits its owner's **current** role and namespace, including
management API permissions. Use an account with only the access the job needs.
The token is associated with its owner; when it saves the first version of a
new state, that user is recorded as the state creator.

### Configure a CI job

For the default hostname, set the following environment variable in the job.
`MODRACK_TOKEN` represents the secret supplied by the CI system; it is not a
literal token to put in the script:

```sh
export TF_TOKEN_tf_registry_lan="$MODRACK_TOKEN"
```

Run the client in a directory with a ModRack module, provider, or remote-state
configuration:

<!-- client:terraform -->
### Terraform

```sh
terraform init -input=false
terraform plan -input=false
```

<!-- client:opentofu -->
### OpenTofu

```sh
tofu init -input=false
tofu plan -input=false
```

<!-- client:end -->

Neither command needs `terraform login` or `tofu login` when the token is
provided this way. The job must be able to resolve and reach the registry and
trust its HTTPS certificate. The environment variable takes precedence over
saved login credentials for that host. Use the variable name corresponding to
your configured registry hostname; the example above is specific to
`tf.registry.lan`.

Downloading modules additionally requires the
[Git credential helper]({{ '/wiki/modules/#use-a-module' | relative_url }}) or
another configured Git helper; registry authentication alone does not configure
Git. A nonstandard port requires separate Git credential handling, as described
in that guide. Provider installation and remote state do not need the Git helper
unless the configuration also downloads modules.

The same personal token can authenticate management API requests with a Bearer
authorization header, subject to the owner's permissions. Token creation and
revocation themselves require a browser session.

### Rotate or revoke a token

Create a replacement, update the CI secret, and then revoke the old token from
**Access tokens**. Revocation or expiration blocks new requests immediately,
including requests using previously issued provider download URLs; a download
already in progress may continue. Expired tokens cannot be renewed: create a
new one. If a token is revoked while holding a state lock, use another authorized
token to recover the lock as described in [Remote state]({{ '/wiki/remote-state/' | relative_url }}).

## Interactive sessions and CLI login

Browser sign-in uses a separate opaque, HttpOnly, SameSite-Strict session cookie. Sessions expire after 12 hours and are revoked on sign-out. Terraform/OpenTofu login tokens are limited to registry, mirror, Git download, and state endpoints and inherit the account's current namespace permissions. They expire after 30 days and are not refreshed automatically. To invalidate all interactive login tokens and pending authorizations, select **Revoke Terraform access** in the web application. This does not revoke personal tokens. Browser sign-out and CLI logout do not revoke tokens on the server. Local passwords are stored as bcrypt hashes. Sign-in attempts are limited per connecting IP in each process; deployments behind a proxy need additional centralized rate limiting. The proxy must not be bypassable.
