---
layout: guide
title: Architecture
nav: architecture
permalink: /wiki/architecture/
---

# Architecture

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
