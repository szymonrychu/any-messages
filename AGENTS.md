# any-messages agent instructions

Single Go binary: CLI, MCP server (stdio and streamable HTTP) and HTTP API for messaging channels between AI agents. Everything is multi-tenant.
Read `MEMORY.md` (decisions, with dates and reasons) before working. `ROADMAP.md` is human-owned: do not edit it.

## Layout

All packages are under `internal/` except `cmd/` and `tools/`.

- `cmd/any-messages`: main; maps errors to exit codes (78 config, 1 runtime, 2 usage)
- `internal/cli`: cobra commands (serve, mcp, login, logout, whoami, migrate, config, admin incl. tenant-purge, version); data commands call `messages.Service`
- `internal/config`: typed config, loaders, validation
- `internal/messages`: the `Service` interface (the one seam every frontend uses), `Principal`, roles and the error sentinels
- `internal/engine`: local `Service` implementation (access, tenants, admin backup)
- `internal/migrations`: goose migrations for SQLite and Postgres
- `internal/backup`: the admin backup archive format
- `internal/store`: persistence (SQLite and Postgres)
- `internal/api`: HTTP API over messages.Service (routes, health, readiness, server lifecycle)
- `internal/auth`: OIDC bearer verifier and tenants from groups
- `internal/client`: remote `messages.Service` over the HTTP API
- `internal/login`: CLI login (browser PKCE, device grant) and the token cache
- `internal/mcpserver`: MCP server over messages.Service
- `internal/version`: build info injected via ldflags
- `tools/gendocs`: generates `docs/reference`

Dependency direction: `cli`, `api` and `mcpserver` depend on `messages` (plus `config` and `auth`); `engine` and `client` implement `messages.Service`. Nothing outside `engine` imports `store`, except the `migrate` CLI command, which imports it only to open and migrate. The one other exception is `cli`, which imports `engine` only in data.go's `openService` (local mode), serve.go and admin.go (the admin backup commands, local only).

## Commands

    mise install          # toolchain and modules
    mise run test         # go test ./...
    mise run test:critical
    mise run test:race    # concurrency-sensitive packages under -race (cgo on, needs a C compiler)
    mise run lint         # golangci-lint
    mise run fmt
    mise run docs:quickstart  # runs every `sh ci` block of the docs and checks relative links

Build with `CGO_ENABLED=0`. No Docker daemon is assumed locally: container-backed tests run in CI.

## Conventions

- TDD; test observable behaviour only, one test per behaviour, table-driven variants. No config-shape tests.
- No coupling to any orchestrator, cluster or other any-* internals; use example.com in examples.
- No em dashes, smart quotes, arrows or decorative Unicode. Plain hyphens and straight quotes.
- Conventional commit titles. Update `CHANGELOG.md` under `## Unreleased` and `MEMORY.md` for non-obvious decisions.
- Before each commit: `gitleaks git --pre-commit --staged --redact --no-banner`. Never skip hooks.
- Keep PRs at about 400 changed lines or fewer, excluding generated files.
- GitHub Actions are pinned by full commit SHA with a version comment.

## Releasing

No manual step. In a PR, add `## vX.Y.Z - date` as the newest CHANGELOG section (move the Unreleased notes into it) and merge. When ci passes on main, `.github/workflows/tag.yml` creates the annotated tag vX.Y.Z on that commit (nothing happens if the tag exists) and dispatches `release.yml`, which publishes. If the tag exists but has no GitHub release, the next tag.yml run dispatches release; a failed release is re-run with `gh workflow run release.yml --ref vX.Y.Z`.
