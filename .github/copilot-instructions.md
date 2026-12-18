# Copilot Repository Instructions

## Repository State

- Keep all source code, comments, documentation, and commit messages in English.
- Preserve `skills-lock.json` and the installed project skills under `.agents/skills/`; the installed copies are ignored by Git. Use `npx skills install --frozen-lockfile --agent github-copilot` to restore pinned skills.
- Repository plugin configuration is in `.github/copilot/settings.json`. Changes there apply to this repository when the folder is trusted.

## Build, Test, and Lint

- Go: `go test ./...`, `go test ./internal/registry -run TestRegistryAuthorizationAndProtocol`, `go vet ./...`, and `go build ./cmd/registry`.
- Web: `cd web && npm ci`, `npm run dev`, `npm run typecheck`, and `npm run build`.
- Run locally with `docker compose up --build` after configuring the variables described in `docs/wiki/getting-started.md`.

## Architecture

The Go service composes bearer-token authentication, local password authentication, browser sessions and namespace RBAC (`internal/auth`), immutable module versions and PostgreSQL persistence (`internal/catalog`), and Terraform/HTTP endpoints (`internal/registry`). Browser sessions use HttpOnly SameSite-Strict cookies and origin checks for writes; Terraform endpoints require bearer tokens. Global administrators can create local users; Publishers can read and write within their namespaces. The React/Vite dashboard in `web` uses the same HTTP API. The service can serve the built dashboard and is deployed alongside PostgreSQL via Compose.

The registry discovers Git tags through `internal/gitsource`; credentials for discovery can be configured server-side. Terraform clients authenticate to the registry and its local Git endpoint. Published module versions remain pinned to their original commits when tags move. Provider registry, remote state, and Terraform `login.v1` are implemented with limitations; password changes, account deletion, and external SSO are not. See `docs/wiki/README.md` for current behavior and limitations.

## Project-Specific Conventions

- User-facing interface work should be reviewed against `.agents/skills/web-design-guidelines/` and `.agents/skills/frontend-design/`.
- React or Next.js implementation and review should follow `.agents/skills/vercel-react-best-practices/`.
- Browser behavior and end-to-end testing should use `.agents/skills/webapp-testing/` with Playwright as the default browser automation tool when browser testing is required.
- Workspace MCP configuration is in `.github/mcp.json`; the Playwright MCP server is pinned to `@playwright/mcp@0.0.87`.
- Repository settings, lock files, and skill configuration are project-owned changes and should not be moved to personal configuration unless the user asks for a global setup.
