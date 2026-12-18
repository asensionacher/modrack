---
layout: guide
title: Providers
nav: providers
permalink: /wiki/providers/
---

# Providers

## Register and publish a provider

Select **Providers**, then **Register provider**. Enter the source hostname, namespace, provider name, HTTPS Git repository URL, and documentation folder relative to the repository root. The folder defaults to `docs`; use `.` to include Markdown throughout the repository. The source hostname is part of the identity: `tf.registry.lan/team/random` and `registry.terraform.io/hashicorp/random` are different providers. Register a separate entry for each identity you want to serve. For a private provider use the configured `MODULE_REGISTRY_HOST`; for a public provider mirrored locally use its original source hostname, such as `registry.terraform.io`. The repository is cloned locally, follows the same Git host and credential rules as modules, and is refreshed at startup and on the `GIT_SYNC_INTERVAL` schedule.

Open the provider's **Versions** tab, choose a version and enter the actual Terraform provider protocol versions supported by that build, for example `5.0` or `6.0`. Obtain these from the provider's release information or build configuration; they are not the provider's own version numbers. The registry does not execute uploaded binaries or infer their protocols. Add one ZIP per OS and architecture, either individually or together, before publishing. Published packages and commits are immutable: additional platforms cannot be added later. Publishers can preview unpublished versions; Readers see published versions only.

Available versions are discovered from semantic-version Git tags in the repository. A moved or deleted tag does not change an already published commit.

ZIP filenames must follow `terraform-provider-NAME_VERSION_OS_ARCH.zip`, for example `terraform-provider-random_1.2.3_linux_amd64.zip`. Each ZIP must contain a root executable named `terraform-provider-NAME_vVERSION`, optionally followed by `_xN`; Windows executables must end in `.exe`. The registry rejects unsafe archive paths, links, duplicate paths and ambiguous executables, and checks ZIP integrity without extracting it. It does **not** verify the executable's format, architecture, provenance, or that its declared protocols are correct. Verify those before upload. Limits are 512 MiB per ZIP, 2 GiB per publication request, 32 platforms, 256 files and 1 GiB uncompressed per ZIP. No provider code is run.

The documentation page reads version-specific Markdown from the configured folder and the root README directly from the cached Git commit. Existing providers default to `docs`. HTML and remote images are not rendered, and relative links are displayed as text. Imports are limited to 128 Markdown files, 1 MiB per file, 4 MiB total, and 24 seconds.

Publishers and Admins can permanently delete modules and providers in their authorized namespaces from their detail pages. Deletion removes all catalog versions, provider package records, and module download statistics. Re-registering the same identity starts a new history and permits publishing the same version again. Shared Git caches and provider archive files remain on disk because other entries may use them; deletion is not a secure data wipe.

<a id="install-providers-with-terraform"></a>

## Install providers

Authenticate for the exact host as described in [Use a module]({{ '/wiki/modules/#use-a-module' | relative_url }}), or use a [personal token for non-interactive jobs]({{ '/wiki/access/#personal-tokens-for-automation' | relative_url }}). For a private provider, declare its full source:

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

To redirect public provider sources without changing their addresses, configure a network mirror in the protected CLI configuration file.

<!-- client:terraform -->
### Terraform

On Linux/macOS, add this to `~/.terraformrc`:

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

<!-- client:opentofu -->
### OpenTofu

On Linux/macOS, add this to `~/.tofurc`:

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

<!-- client:end -->

This example has **no direct fallback for public providers**: a missing provider, version, or platform fails until published locally. It also excludes providers from other hostnames. Terraform authenticates to `tf.registry.lan` for mirror metadata, and the same namespace permissions apply to private and mirrored providers. With a nonstandard port, use the exact host and port in the URL, private source, `direct` include pattern, and Terraform credentials.

The mirror serves the uploaded ZIP unchanged. Existing `.terraform.lock.hcl` hashes still apply: a different ZIP for the same public provider version fails checksum verification. Prefer the original official release ZIP and verify its upstream signature independently before uploading it. There is no automatic upstream download.

Terraform and OpenTofu download provider ZIPs and checksum files without sending their registry token. The registry therefore issues short-lived, scoped bearer URLs valid for five minutes and checks the originating token and current namespace access on every request. Anyone who obtains a URL can use it until it expires, so protect client diagnostics and proxy logs. The supplied proxy disables access logging for these URLs; other proxies and observability systems must do the same. In-flight downloads can continue after expiration; new requests need a fresh URL. Restarting the registry invalidates outstanding URLs. Revoking or expiring a login or personal token also invalidates its URLs for new requests.

For private provider registry releases, the application signs checksum files with its own persistent GPG key. This verifies consistency with the registry's key, **not** the upstream author's identity or the safety of the binary. The key and artifacts are in the private `registry-providers` Compose volume; protect and back up the volume along with the database and Git volume. Back up the signing key securely before upgrades. Losing or replacing it changes the signer identity for all releases; distribute and verify the new fingerprint through a trusted channel. ZIP hashes remain unchanged if the files are unchanged. The system currently has no automated key rotation or storage-quota management. Failed or concurrent publication attempts can leave unreferenced content-addressed artifacts that require administrator-managed cleanup.
