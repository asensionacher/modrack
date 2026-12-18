---
layout: guide
title: Remote state
nav: remote-state
permalink: /wiki/remote-state/
---

# Remote state

## Configure a backend

<!-- client:terraform -->
### Terraform

Sign in with `terraform login tf.registry.lan`, then configure the backend below.

<!-- client:opentofu -->
### OpenTofu

Configure a static token using `TF_TOKEN_tf_registry_lan` as described in [Use a module]({{ '/wiki/modules/#use-a-module' | relative_url }}), then configure the backend below.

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

The organization is the registry namespace. A Publisher or Admin in that namespace can create a workspace automatically and run the CLI locally with remote state:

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

The web application's **States** page lists accessible workspaces and their lock status; it does not display state contents. Readers can retrieve the complete state, including secrets, but cannot create, lock, or change it. A Reader running a read-only plan must explicitly use `-lock=false`.

The backend uses a limited Terraform Enterprise-compatible API for local execution and named workspaces; it does not implement remote runs or the complete HCP Terraform API. State writes require a lock owned by the same token; `-lock=false` cannot be used to write state. Lock contention is rejected atomically. A Publisher or Admin can recover an abandoned lock, but only after confirming no operation is still running:

<!-- client:terraform -->
### Terraform

```sh
terraform force-unlock LOCK_ID
```

<!-- client:opentofu -->
### OpenTofu

```sh
tofu force-unlock LOCK_ID
```

<!-- client:end -->

Revoking a token while it holds a lock requires force-unlock with another authorized token.

Each successful update is stored as a separate version, and lineage, serial and checksum are checked. Versions currently have no automatic retention limit or web restore interface. State files are limited to 16 MiB. State and historical versions can contain sensitive values and are stored **unencrypted by the application** in PostgreSQL and its backups. Protect and back up the database, secure its storage and connections, and do not use this development setup for production secrets.

## Migrate existing state

When adding this backend to an existing working directory, back up its local state first. Run the migration command only when you intend to move that state to the remote workspace:

<!-- client:terraform -->
### Terraform

```sh
terraform init -migrate-state
```

Use `terraform init -reconfigure` to select the backend without migrating the existing local state.

<!-- client:opentofu -->
### OpenTofu

```sh
tofu init -migrate-state
```

Use `tofu init -reconfigure` to select the backend without migrating the existing local state.

<!-- client:end -->

Applying against an empty remote workspace may create duplicate infrastructure. Never delete the only copy of an existing state.
