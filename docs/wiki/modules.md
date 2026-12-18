---
layout: guide
title: Modules
nav: modules
permalink: /wiki/modules/
---

# Modules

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

Both clients require HTTPS service discovery. Use the local proxy and a trusted development CA. For CI without a browser or CLI login, follow [Personal tokens for automation]({{ '/wiki/access/#personal-tokens-for-automation' | relative_url }}), then configure Git credentials below.

<!-- client:terraform -->
### Terraform

Sign in with:

```sh
terraform login tf.registry.lan
```

Confirm the prompt, sign in to the web application, and authorize Terraform. Terraform opens the system's default browser; on the local setup, set Microsoft Edge as the default browser if you want it to open there. `terraform login` without a hostname targets HCP Terraform, not this registry. Terraform stores the resulting token in plaintext in its local CLI credentials file; protect that file. After 30 days, sign in again.

<!-- client:opentofu -->
### OpenTofu

Sign in to ModRack:

```sh
tofu login tf.registry.lan
```

Confirm the prompt, sign in to the web application, and authorize the CLI. OpenTofu saves the token in its local credentials file; protect it. Sign in again after the token expires.

OpenTofu uses this login for the registry and remote state, but the included Git helper cannot read OpenTofu's login credentials. To download modules, configure a separate Git helper or supply a personal or static registry token to the included helper:

```sh
export TF_TOKEN_tf_registry_lan="$REGISTRY_TOKEN"
```

Provide `REGISTRY_TOKEN` securely from a [personal token]({{ '/wiki/access/#personal-tokens-for-automation' | relative_url }}) or a configured registry grant. When set, this environment variable also takes precedence over OpenTofu's saved login token for that host, so CLI access uses that token's permissions.

<!-- client:end -->

Git is a separate process and does not automatically use the CLI's credentials. On Linux or macOS, install the included Git credential helper once from the repository root:

```sh
./scripts/install-git-credential-helper.sh
```

The installer requires Go, builds `bin/git-credential-tfplatform`, and configures Git only for `https://tf.registry.lan`. It refuses to overwrite an existing host-specific helper. For this host, it resets the inherited Git helper list so other helpers do not supply a different credential; other hosts are unaffected. Re-run the installer if the binary is removed. If the checkout moves, remove or update the old host-specific Git configuration before reinstalling.

The helper reads the token from `TF_TOKEN_tf_registry_lan` if set, otherwise from the default Terraform login file `~/.terraform.d/credentials.tfrc.json`. It does not read OpenTofu's login credentials; OpenTofu users should set the environment variable above or configure a separate Git helper. It passes the token to Git only for the configured HTTPS host, does not create another token copy, and does not modify Terraform credentials on Git's `store` or `erase` actions. Run the corresponding client login command again when a login token expires. Revoking the token also blocks its use for Git.

The helper does not read manually configured `credentials` blocks or Terraform external credential helpers. For those configurations, use a host-specific `TF_TOKEN_` variable or configure another Git credential helper. Never put tokens in Git URLs, command-line arguments, or committed files.

For CI or other non-interactive use, provide a [personal token]({{ '/wiki/access/#personal-tokens-for-automation' | relative_url }}) or configured static token via the clients' environment-variable convention:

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
### Terraform

```sh
terraform init
```

<!-- client:opentofu -->
### OpenTofu

```sh
tofu init
```

<!-- client:end -->

The registry returns a local HTTPS Git source pinned to the published commit. Git downloads the isolated snapshot from `tf.registry.lan`, not the upstream repository.

For a nonstandard HTTPS port, set `MODULE_REGISTRY_HOST=tf.registry.lan:8443`, configure `./scripts/install-git-credential-helper.sh tf.registry.lan:8443`, and use `tf.registry.lan:8443/...` in the module source. Git and the CLI must use credentials for that exact host and port.

<!-- client:terraform -->
### Terraform

Run `terraform login tf.registry.lan:8443`, or add the following credentials block to a protected Terraform CLI configuration file (normally `~/.terraformrc` on Linux/macOS).

<!-- client:opentofu -->
### OpenTofu

Run `tofu login tf.registry.lan:8443`, or add the following credentials block to a protected OpenTofu CLI configuration file (normally `~/.tofurc` on Linux/macOS).

<!-- client:end -->

Use the exact hostname and port:

```hcl
credentials "tf.registry.lan:8443" {
  token = "your-registry-token"
}
```

Keep that file private and never commit it. The included Git helper does not read this file. For a nonstandard port, use a separate Git credential helper, or the default Terraform login credentials file that the included helper reads. A port-bearing `TF_TOKEN_` variable is not a portable shell variable and may be removed when Git launches its helper. The included [Azure naming example](https://github.com/asensionacher/modrack/tree/main/examples/avm-naming) demonstrates the default hostname.

The module detail page shows download requests for all versions or an individual available version. Each successful authorized Terraform download-resolution response is counted once; the registry cannot verify whether the subsequent Git download succeeds. Counts begin with this feature and persist across restarts and version availability changes. All-version totals include previously disabled versions. Weekly, monthly, and yearly counts use calendar periods in UTC.

The **Readme**, **Inputs**, and **Outputs** tabs load documentation from the selected version's local Git commit. The registry reads the root README and root `.tf` and `.tf.json` files without running Terraform or repository code; it does not inspect child modules or evaluate expressions. Sensitive input defaults are hidden. Unpublished versions can be previewed only by Publishers and Admins. Imports are bounded to 128 files, 1 MiB per file, 4 MiB total, and 24 seconds; larger or inaccessible repositories report an error. README HTML and remote images are not rendered, and relative links are displayed as text.
