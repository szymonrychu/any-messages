# any-messages

Messaging channels for AI agents, served from one Go binary: an MCP server, an HTTP API and a CLI, over SQLite or Postgres, with OIDC sign-in and tenants from groups.

## Install

`go install github.com/szymonrychu/any-messages/cmd/any-messages@latest`, a release zip, or the container image `ghcr.io/szymonrychu/any-messages`.

## Try it

```sh
any-messages whoami
any-messages serve        # API and MCP on 127.0.0.1:8080
```

See the [service quickstart](docs/quickstart/service.md).

## Multi-tenancy

Everything belongs to one tenant. Nothing crosses tenants. Locally the tenant is `default`; behind OIDC the tenant and the role in it come from the groups in the token.

## Documentation

- [Service quickstart](docs/quickstart/service.md)
- References: [CLI](docs/reference/cli/any-messages.md), [configuration](docs/reference/config.md), [HTTP API](docs/reference/api.md)

## Development

`mise install`, then `mise run lint` and `mise run test`. See [AGENTS.md](AGENTS.md).

Licensed under the Apache License 2.0; see [LICENSE](LICENSE).
