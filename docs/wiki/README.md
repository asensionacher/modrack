---
layout: guide
title: ModRack documentation
permalink: /wiki/
---

# ModRack documentation

## Current scope

This initial increment supports Terraform modules, providers, and remote state. The web interface supports local username/password accounts; Terraform CLI can sign in through the web application, and CI can use static bearer tokens. External identity providers such as Microsoft Entra ID are not implemented. Compose includes a local HTTPS proxy, bound only to loopback and intended for development.

The examples distinguish Terraform and OpenTofu where their commands or configuration differ. Integration tests cover Terraform 1.17.3 and OpenTofu 1.13.12 for module downloads, provider installation, and local execution with remote state. OpenTofu interactive login has not been tested; use a static token as described below.

## Local quickstart

1. Copy `.env.example` to `.env`. Set a unique database password, registry token and administrator password. Generate random values with `openssl rand -hex 32`; the database password must be hexadecimal for the included Compose URL. Set the token inside the `REGISTRY_TOKENS` JSON array, not as the whole value. Keep `.env` private.

   `BOOTSTRAP_ADMIN_USERNAME` and `BOOTSTRAP_ADMIN_PASSWORD` create the initial local administrator only when no users exist. The password must be 12–72 bytes. Once created, changing these environment variables does **not** change the stored account or password. Global administrators can create additional accounts; password changes, account deletion, and recovery are not implemented yet.

2. If `.local/tls` does not already contain development certificates, generate a local CA and server certificate:

   ```sh
   ./scripts/generate-dev-certs.sh
   ```

   This creates `.local/tls/root-ca.crt`, `.local/tls/root-ca.key`, `server.crt`, and `server.key`. Private keys are ignored by Git and excluded from Docker builds. The script refuses to overwrite an existing nonempty TLS directory. Never commit or share the keys. These certificates are for local development, not production.

3. Make both hostnames resolve to your machine. For local development, add this line to `/etc/hosts` (or the equivalent hosts file on your operating system):

   ```text
   127.0.0.1 registry.lan tf.registry.lan
   ```

4. Trust `.local/tls/root-ca.crt` in your operating system and browser. For example, on Debian/Ubuntu:

   ```sh
   sudo install -m 0644 .local/tls/root-ca.crt /usr/local/share/ca-certificates/tfplatform-dev.crt
   sudo update-ca-certificates
   ```

   On Linux, Edge or other Chromium-based browsers may additionally use the current user's NSS database. If the system trust command succeeds but Edge still reports `ERR_CERT_AUTHORITY_INVALID`, import the same CA into the existing NSS database and restart Edge completely:

   ```sh
   certutil -d "sql:$HOME/.pki/nssdb" -A -t "C,," -n "TF Platform Development CA" -i "$PWD/.local/tls/root-ca.crt"
   ```

   The NSS database location can differ by browser installation. On Debian/Ubuntu, `certutil` is provided by `libnss3-tools`. Firefox or other browsers using a separate certificate store may also need the CA imported into that store. On other operating systems, use their certificate trust tools. Do not bypass certificate verification. Terraform must trust this CA as well; on Linux, when not installing the CA system-wide, a shell can use a combined trust bundle:

   ```sh
   cat /etc/ssl/certs/ca-certificates.crt .local/tls/root-ca.crt > .local/tls/terraform-ca-bundle.crt
   export SSL_CERT_FILE="$PWD/.local/tls/terraform-ca-bundle.crt"
   ```

5. Start the registry and proxy:

   ```sh
   docker compose up --build
   ```

6. Open `https://registry.lan` and sign in with the administrator username and password. Terraform discovers modules and private providers at `tf.registry.lan`. The database, Git mirrors, and provider artifacts and signing key are stored in separate Compose volumes. `REGISTRY_TOKENS` is still required by the server configuration and can be used by automation; interactive Terraform users can sign in without a static token.

Existing installations must add the two bootstrap variables to their `.env` before starting this version for the first time.

The proxy listens on `127.0.0.1:443`; the backend and database have no published ports. Configure DNS, certificate distribution, network exposure and a hardened reverse proxy separately for a real deployment; do not expose this development setup as-is. The proxy uses `registry.lan` for the web/API and `tf.registry.lan` for Terraform discovery and module endpoints. Unknown TLS hostnames are rejected.

Compose sets the backend's `PUBLIC_ORIGIN` from `WEB_ORIGIN` (default `https://registry.lan`) and provides `MODULE_REGISTRY_HOST` (default `tf.registry.lan`) for the UI's Terraform snippets. A `PUBLIC_ORIGIN` entry in an existing `.env` is no longer used by Compose. If local port 443 is unavailable, set `HTTPS_HOST_PORT=8443`, `WEB_ORIGIN=https://registry.lan:8443`, and `MODULE_REGISTRY_HOST=tf.registry.lan:8443` in `.env`, then include `:8443` in browser and Terraform URLs. The names themselves are fixed in the proxy configuration and certificate; changing them requires updating both. For Vite development without Compose, start the Go service with `PUBLIC_ORIGIN=http://localhost:5173` and visit Vite at that origin.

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

## Remote state

<!-- client:terraform -->
### Terraform

Sign in with `terraform login tf.registry.lan`, then configure the backend below.

<!-- client:opentofu -->
### OpenTofu

Configure a static token using `TF_TOKEN_tf_registry_lan` as described in [Use a module](#use-a-module), then configure the backend below.

<!-- client:end -->

```hcl
terraform {
  backend "remote" {
    hostname     = "tf.registry.lan"
    organization = "team"
    workspaces {
      name = "network"
    }
  }
}
```

The organization is the registry namespace. A Publisher or Admin in that namespace can create a workspace automatically with `terraform init` or `tofu init` and run the CLI locally with remote state. The web application's **States** page lists accessible workspaces and their lock status; it does not display state contents. Readers can retrieve the complete state, including secrets, but cannot create, lock, or change it. A Reader running a read-only plan must explicitly use `-lock=false`.

The backend uses a limited Terraform Enterprise-compatible API for local execution and named workspaces; it does not implement remote runs or the complete HCP Terraform API. State writes require a lock owned by the same token; `-lock=false` cannot be used to write state. Lock contention is rejected atomically, and a Publisher or Admin may use `terraform force-unlock` or `tofu force-unlock` to recover an abandoned lock. Only force-unlock after confirming no operation is still running. Revoking a token while it holds a lock requires force-unlock with another authorized token.

Each successful update is stored as a separate version, and lineage, serial and checksum are checked. Versions currently have no automatic retention limit or web restore interface. State files are limited to 16 MiB. State and historical versions can contain sensitive values and are stored **unencrypted by the application** in PostgreSQL and its backups. Protect and back up the database, secure its storage and connections, and do not use this development setup for production secrets.

When adding this backend to an existing working directory, back up its local state first. Use `terraform init -migrate-state` or `tofu init -migrate-state` only when you intend to move that state to the remote workspace; `init -reconfigure` selects the backend without migrating the existing local state. Applying against an empty remote workspace may create duplicate infrastructure. Never delete the only copy of an existing state.

## Register a module and publish versions

Sign in with a Publisher or Admin account and choose **Register module**. Enter the namespace, name, provider, and HTTPS Git repository URL. Namespace and provider fields suggest values already used by modules you can access. Each repository is treated as one module rooted at the repository root. The registry clones a private local mirror before registering the module; registration fails if the repository cannot be cloned.

Open the module and select **Versions** to discover cached tags and check the versions to make available. Publishers and administrators can see published and unpublished tags; Readers see only published versions. Semantic version tags with or without a `v` prefix are supported; for example, `v0.0.1` becomes `0.0.1`. Tags that do not represent semantic versions are ignored. Two tags mapping to the same version must be resolved in the repository before publishing. The registry refreshes its mirrors at startup and every 24 hours by default; set `GIT_SYNC_INTERVAL` to another Go duration, such as `1h`, to change the interval. New or moved tags appear after the next successful refresh.

Versions are pinned to the commit present when first published. The registry prepares a separate shallow Git repository for each published commit, containing that version's tree but not parent commit objects or other tags. Disabling a version removes it from Terraform discovery and Git access; re-enabling it keeps the original commit. If a tag moves or disappears, the interface warns that the original commit remains pinned. Already-published versions cannot be overwritten. Previously published versions are preserved during upgrade. If the upstream is unavailable, existing snapshots remain usable; old installations may need a successful initial synchronization before their versions can be downloaded.

The mirror contains the full upstream Git history, including unpublished content, and must be protected and backed up as sensitive data. This development implementation assumes a single registry instance and does not enforce storage quotas. Git submodules and content filters such as Git LFS are not supported for published versions, because they could fetch additional content from outside the local registry.

`GIT_ALLOWED_HOSTS` is a comma-separated allowlist of trusted HTTPS hostnames, defaulting to `github.com,dev.azure.com`. For other Git providers add their hosts explicitly. Redirects are disabled; use the repository's final HTTPS URL. Restrict outbound network access to trusted Git hosts as well.

For private repositories, an administrator can configure optional `GIT_CREDENTIALS` as a JSON object keyed by allowed host. Each value has `username` and `password` fields; use a PAT as the password where supported. For example, configure the secret through your deployment platform rather than committing it:

```dotenv
GIT_CREDENTIALS='{"github.com":{"username":"your-user","password":"your-pat"}}'
```

These credentials are used by the registry to clone and refresh upstream mirrors. GitHub App, Entra ID and other integration methods are not yet implemented. Terraform clients authenticate to the local Git endpoint; they do not need upstream Git credentials.

For an internal Git server with a private certificate authority, set `GIT_SSL_CAINFO` to the path of a trusted CA bundle available inside the registry container. Mount that file into the container through your deployment configuration.

The equivalent API is `POST /api/v1/modules` with `namespace`, `name`, `provider`, and `repository`; retrieve or update tag choices at `/api/v1/modules/{namespace}/{name}/{provider}/tags`. `PUT` accepts `{"tags":["v0.0.1"]}` and replaces the selection.

## Use a module

Both clients require HTTPS service discovery. Use the local proxy and a trusted development CA.

<!-- client:terraform -->
### Terraform

Sign in with:

```sh
terraform login tf.registry.lan
```

Confirm the prompt, sign in to the web application, and authorize Terraform. Terraform opens the system's default browser; on the local setup, set Microsoft Edge as the default browser if you want it to open there. `terraform login` without a hostname targets HCP Terraform, not this registry. Terraform stores the resulting token in plaintext in its local CLI credentials file; protect that file. After 30 days, sign in again.

<!-- client:opentofu -->
### OpenTofu

For now, use a configured static token rather than relying on an unverified interactive login:

```sh
export TF_TOKEN_tf_registry_lan="$REGISTRY_TOKEN"
```

Provide `REGISTRY_TOKEN` securely from a configured registry grant. This environment variable is also used by the Git credential helper. Keep the token private.

<!-- client:end -->

Git is a separate process and does not automatically use the CLI's credentials. On Linux or macOS, install the included Git credential helper once from the repository root:

```sh
./scripts/install-git-credential-helper.sh
```

The installer requires Go, builds `bin/git-credential-tfplatform`, and configures Git only for `https://tf.registry.lan`. It refuses to overwrite an existing host-specific helper. For this host, it resets the inherited Git helper list so other helpers do not supply a different credential; other hosts are unaffected. Re-run the installer if the binary is removed. If the checkout moves, remove or update the old host-specific Git configuration before reinstalling.

The helper reads the token from `TF_TOKEN_tf_registry_lan` if set, otherwise from the default Terraform login file `~/.terraform.d/credentials.tfrc.json`. It does not read OpenTofu's login credentials; OpenTofu users should set the environment variable above or configure a separate Git helper. It passes the token to Git only for the configured HTTPS host, does not create another token copy, and does not modify Terraform credentials on Git's `store` or `erase` actions. Run `terraform login tf.registry.lan` again when a Terraform login token expires. Revoking the token also blocks its use for Git.

The helper does not read manually configured `credentials` blocks or Terraform external credential helpers. For those configurations, use a host-specific `TF_TOKEN_` variable or configure another Git credential helper. Never put tokens in Git URLs, command-line arguments, or committed files.

For CI or other non-interactive use, provide a configured static token via Terraform's environment-variable convention instead:

```sh
export TF_TOKEN_tf_registry_lan="$REGISTRY_TOKEN"
```

```hcl
module "network" {
  source  = "tf.registry.lan/platform/network/aws"
  version = "1.0.0"
}
```

<!-- client:terraform -->
### Initialize with Terraform

Run `terraform init`.

<!-- client:opentofu -->
### Initialize with OpenTofu

Run `tofu init`.

<!-- client:end -->

The registry returns a local HTTPS Git source pinned to the published commit. Git downloads the isolated snapshot from `tf.registry.lan`, not the upstream repository.

For a nonstandard HTTPS port, set `MODULE_REGISTRY_HOST=tf.registry.lan:8443`, configure `./scripts/install-git-credential-helper.sh tf.registry.lan:8443`, and use `tf.registry.lan:8443/...` in the module source. Git and the CLI must use credentials for that exact host and port. Terraform users can run `terraform login tf.registry.lan:8443`; alternatively, configure credentials for that exact host and port in a protected CLI configuration file:

```hcl
credentials "tf.registry.lan:8443" {
  token = "your-registry-token"
}
```

Keep that file private and never commit it. The included Git helper does not read this file. For a nonstandard port, use a separate Git credential helper, or the default Terraform login credentials file that the included helper reads. A port-bearing `TF_TOKEN_` variable is not a portable shell variable and may be removed when Git launches its helper. The included [Azure naming example](https://github.com/asensionacher/modrack/tree/main/examples/avm-naming) demonstrates the default hostname.

The module detail page shows download requests for all versions or an individual available version. Each successful authorized Terraform download-resolution response is counted once; the registry cannot verify whether the subsequent Git download succeeds. Counts begin with this feature and persist across restarts and version availability changes. All-version totals include previously disabled versions. Weekly, monthly, and yearly counts use calendar periods in UTC.

The **Readme**, **Inputs**, and **Outputs** tabs load documentation from the selected version's local Git commit. The registry reads the root README and root `.tf` and `.tf.json` files without running Terraform or repository code; it does not inspect child modules or evaluate expressions. Sensitive input defaults are hidden. Unpublished versions can be previewed only by Publishers and Admins. Imports are bounded to 128 files, 1 MiB per file, 4 MiB total, and 24 seconds; larger or inaccessible repositories report an error. README HTML and remote images are not rendered, and relative links are displayed as text.

## Register and publish a provider

Select **Providers**, then **Register provider**. Enter the source hostname, namespace, provider name, HTTPS Git repository URL, and documentation folder relative to the repository root. The folder defaults to `docs`; use `.` to include Markdown throughout the repository. The source hostname is part of the identity: `tf.registry.lan/team/random` and `registry.terraform.io/hashicorp/random` are different providers. Register a separate entry for each identity you want to serve. For a private provider use the configured `MODULE_REGISTRY_HOST`; for a public provider mirrored locally use its original source hostname, such as `registry.terraform.io`. The repository is cloned locally, follows the same Git host and credential rules as modules, and is refreshed at startup and on the `GIT_SYNC_INTERVAL` schedule.

Open the provider's **Versions** tab, choose a version and enter the actual Terraform provider protocol versions supported by that build, for example `5.0` or `6.0`. Obtain these from the provider's release information or build configuration; they are not the provider's own version numbers. The registry does not execute uploaded binaries or infer their protocols. Add one ZIP per OS and architecture, either individually or together, before publishing. Published packages and commits are immutable: additional platforms cannot be added later. Publishers can preview unpublished versions; Readers see published versions only.

Available versions are discovered from semantic-version Git tags in the repository. A moved or deleted tag does not change an already published commit.

ZIP filenames must follow `terraform-provider-NAME_VERSION_OS_ARCH.zip`, for example `terraform-provider-random_1.2.3_linux_amd64.zip`. Each ZIP must contain a root executable named `terraform-provider-NAME_vVERSION`, optionally followed by `_xN`; Windows executables must end in `.exe`. The registry rejects unsafe archive paths, links, duplicate paths and ambiguous executables, and checks ZIP integrity without extracting it. It does **not** verify the executable's format, architecture, provenance, or that its declared protocols are correct. Verify those before upload. Limits are 512 MiB per ZIP, 2 GiB per publication request, 32 platforms, 256 files and 1 GiB uncompressed per ZIP. No provider code is run.

The documentation page reads version-specific Markdown from the configured folder and the root README directly from the cached Git commit. Existing providers default to `docs`. HTML and remote images are not rendered, and relative links are displayed as text. Imports are limited to 128 Markdown files, 1 MiB per file, 4 MiB total, and 24 seconds.

Publishers and Admins can permanently delete modules and providers in their authorized namespaces from their detail pages. Deletion removes all catalog versions, provider package records, and module download statistics. Re-registering the same identity starts a new history and permits publishing the same version again. Shared Git caches and provider archive files remain on disk because other entries may use them; deletion is not a secure data wipe.

<a id="install-providers-with-terraform"></a>

## Install providers

Authenticate for the exact host as described in [Use a module](#use-a-module). For a private provider, declare its full source:

```hcl
terraform {
  required_providers {
    random = {
      source  = "tf.registry.lan/team/random"
      version = "1.0.0"
    }
  }
}
```

To redirect public provider sources without changing their addresses, configure a network mirror in the protected CLI configuration file (normally `~/.terraformrc` for Terraform or `~/.tofurc` for OpenTofu on Linux/macOS):

```hcl
provider_installation {
  network_mirror {
    url     = "https://tf.registry.lan/v1/mirror/"
    include = ["registry.terraform.io/*/*"]
  }
  direct {
    include = ["tf.registry.lan/*/*"]
  }
}
```

This example has **no direct fallback for public providers**: a missing provider, version, or platform fails until published locally. It also excludes providers from other hostnames. Terraform authenticates to `tf.registry.lan` for mirror metadata, and the same namespace permissions apply to private and mirrored providers. With a nonstandard port, use the exact host and port in the URL, private source, `direct` include pattern, and Terraform credentials.

The mirror serves the uploaded ZIP unchanged. Existing `.terraform.lock.hcl` hashes still apply: a different ZIP for the same public provider version fails checksum verification. Prefer the original official release ZIP and verify its upstream signature independently before uploading it. There is no automatic upstream download.

Terraform downloads provider ZIPs and checksum files without sending its registry token. The registry therefore issues short-lived, scoped bearer URLs valid for five minutes and checks the originating token and current namespace access on every request. Anyone who obtains a URL can use it until it expires, so protect client diagnostics and proxy logs. The supplied proxy disables access logging for these URLs; other proxies and observability systems must do the same. In-flight downloads can continue after expiration; new requests need a fresh URL. Restarting the registry invalidates outstanding URLs. Revoking a Terraform login token also invalidates its URLs.

For private provider registry releases, the application signs checksum files with its own persistent GPG key. This verifies consistency with the registry's key, **not** the upstream author's identity or the safety of the binary. The key and artifacts are in the private `registry-providers` Compose volume; protect and back up the volume along with the database and Git volume. Back up the signing key securely before upgrades. Losing or replacing it changes the signer identity for all releases; distribute and verify the new fingerprint through a trusted channel. ZIP hashes remain unchanged if the files are unchanged. The system currently has no automated key rotation or storage-quota management. Failed or concurrent publication attempts can leave unreferenced content-addressed artifacts that require administrator-managed cleanup.

## Architecture and extension points

- `internal/auth` authenticates bearer tokens and local passwords, manages server-side sessions, and applies namespace-based role checks. Registry users are stored separately from local password credentials so a future external identity provider can map identities to users and issue sessions.
- `internal/catalog` owns module metadata, version availability and immutable commits in PostgreSQL.
- `internal/provider` stores provider metadata and immutable platform ZIPs, validates archives, and manages the local checksum-signing key.
- `internal/gitsource` maintains private HTTPS Git mirrors and isolated published-commit snapshots, and reads cached files; `internal/documentation` parses root Terraform declarations.
- `internal/registry` implements the HTTP API, `modules.v1` version listing, and `X-Terraform-Get` download resolution.
- `web` contains the React dashboard. `cmd/registry` composes the services and serves the production frontend.
- `deploy/nginx` contains the host-based development TLS proxy; `scripts/generate-dev-certs.sh` creates its local CA and certificate.

`/.well-known/terraform.json` advertises `modules.v1`, `providers.v1`, and `login.v1`. Terraform login uses an OAuth 2.0 authorization code with S256 PKCE, a short-lived single-use code, and a loopback callback. The authorization flow uses the existing browser session rather than the password provider, so a future SSO provider can establish that session without changing Terraform login. Terraform CLI does not automatically refresh expired OAuth tokens.

Git providers, credential backends, and artifact resolvers can be added behind their own interfaces without coupling them to the registry protocol. Future state services should remain separate domain packages and reuse authentication and authorization where appropriate.
