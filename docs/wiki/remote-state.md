---
layout: guide
title: Remote state
nav: remote-state
permalink: /wiki/remote-state/
---

# Remote state

## Configure a backend

For non-interactive jobs, use a [personal token]({{ '/wiki/access/#personal-tokens-for-automation' | relative_url }}) instead of the interactive login shown below.

<!-- client:terraform -->
### Terraform

Sign in with `terraform login tf.registry.lan`, then configure the backend below.

<!-- client:opentofu -->
### OpenTofu

Sign in with `tofu login tf.registry.lan`, then configure the backend below. Module downloads require additional Git credentials; see [Use a module]({{ '/wiki/modules/#use-a-module' | relative_url }}).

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

The web application's **States** page lists accessible workspaces and their lock status. Publishers and Admins can download a state, edit its JSON, or upload a replacement. Editing retains the prior version, requires the same lineage and a higher serial, and fails if the workspace is locked or the state has changed since the editor was opened. Download a backup before editing. Deleting a workspace is recoverable: its state and history remain in the database, and a Publisher or Admin can restore it. A deleted workspace cannot be used by CLI clients until restored. Publishers and Admins can also permanently delete a deleted workspace and all its stored versions; this cannot be undone through ModRack and does not delete the infrastructure. Database backups and logs can still contain copies; this is not secure erasure.

The page also shows the last writer when it can be inferred from the client request. This is a reported identifier, not proof: Terraform's shared `go-tfe` client is shown as **Terraform-compatible**, while older, manually edited, and unrecognized states are **Unknown**. The state file's `terraform_version` alone cannot distinguish Terraform from OpenTofu.

For states created after this feature is enabled, the page also shows the user who saved the first state version. Use an interactive login or a [personal token]({{ '/wiki/access/#personal-tokens-for-automation' | relative_url }}) to associate that write with your account. Existing states and states created with static tokens that are not associated with a user show **Unknown**. The first state writer can differ from the user who created the empty workspace; subsequent writes, edits, and restoration do not change the recorded creator.

Readers can still retrieve the complete state through the CLI, including secrets, but cannot use the management controls or create, lock, or change state. A Reader running a read-only plan must explicitly use `-lock=false`.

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
