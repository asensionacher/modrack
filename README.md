# ModRack

ModRack is a self-hosted registry for Terraform modules, provider packages, and
remote state. It keeps published versions close to your team and gives users
namespace-scoped access.

> **Early development:** The included deployment is for local evaluation, not
> production or public-internet exposure. State is not encrypted by the
> application, and account password changes and recovery are not yet available.
> Review the [security and operations guidance](docs/wiki/getting-started.md) before use.

## What is included

- Private module registry backed by Git tags and immutable commit snapshots.
- Private provider registry and mirror with signed provider packages.
- Terraform-compatible remote state with locking and version history.
- Local accounts with Reader, Publisher (read and write), and Admin roles.
- Browser sessions, Terraform CLI login, and namespace-scoped automation tokens.

The Community edition is open source under the [MIT License](LICENSE), including
for commercial use. A separate paid Enterprise offering, potentially including
SSO and per-user licensing, is planned; it is not implemented or available.
The Community license does **not** impose a user-count limit or license fee.

## Get started

Requirements: Docker Compose v2 and OpenSSL. Follow the
[local quickstart](docs/wiki/getting-started.md#local-quickstart) to configure
secrets, generate a development CA, and start the services. The setup binds the
HTTPS proxy to loopback by default.

## Development

Requirements: Go 1.24+, Node.js 22.20+, npm, and PostgreSQL 17 (or Docker).

```sh
go test ./...
go vet ./...
cd web && npm ci && npm run build
```

Database-backed integration tests additionally require
`TFPLATFORM_TEST_DATABASE_URL` pointing to an isolated test database. See the
[documentation](https://asensionacher.github.io/modrack/wiki/) for registry usage, roles, state, and operations.
The source is in `docs/wiki/`. To export its pages to an existing GitHub Wiki
checkout, run `python3 scripts/export-wiki.py /path/to/modrack.wiki`; this
overwrites the generated pages in that checkout.

## Contributing

Issues and pull requests are welcome. Never include credentials, Terraform state,
private keys, or other sensitive material in reports or commits. Optional agent
skills are installed separately using the pinned `skills-lock.json`.
