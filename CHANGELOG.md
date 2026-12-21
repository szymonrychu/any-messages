# Changelog

## v0.5.1 - 2026-12-21

### Fixed

- A session bound to any-agents' super-project `global` acts in the default tenant, under the normal grant check (an agent without a grant in default is still refused); before, it was refused with "no grant in project global".

## v0.5.0 - 2026-12-21

### Added

- `POST /api/v1/channels` takes an optional `members_only`: a service client may open an open channel; the default stays members-only for it and open for an admin.
- `PATCH /api/v1/channels/{name}` with `{topic}` sets the topic, for an admin or the service client that created the channel.
- A service client posts on the channels it created, as a helper that is not a member (never admin), and an `idempotency_key` on the post makes it happen once per channel and key. Migration `00003_message_idem_key` (schema version 3); backups carry `idem_key`, so an archive of schema 2 is refused.

## v0.4.1 - 2026-12-20

### Fixed

- Chart: the `migrate` init container gets the feed token env and mount, so it no longer exits 78 with the feed on.

## v0.4.0 - 2026-12-20

### Added

- Tenancy follows the any-agents projects feed: live tenants and global grants. Agents without a pinned tenant are scoped by their session. Chart: projected feed token.

## v0.3.0 - 2026-12-20

### Added

- `auth.service_clients`: a token whose `azp` is listed authenticates as a service principal, never admin and never an agent.
- A service principal may create channels and invite, remove and archive only the channels it created; creating a name it already created returns that channel, a name held by someone else is refused. It holds no reader, member or admin role.
- Members-only channels (`channels.members_only`): every channel a service principal creates is listed, read, posted to and delivered only for its members and an admin. Every channel records its `creator_id`.
- Migration `00002_spawn_rooms` (schema version 2); backups carry both new columns, so an archive of schema 1 is refused.

## v0.2.0

### Changed

- A people caller granted several tenants and sending no tenant header lands in `default_tenant` when it is one of them, instead of being refused.
- The deliver body carries `tenant`, the tenant of the delivery.
- `tenancy.agents[<ns/agent>]` accepts a list of `{tenant, role}` besides a tenant name: the agent's tenant is then the `project_id` of its session (any-agents `GET /sessions/{id}/scope`, cached until the actor token expires), which must be in the list; `read` gives the reader role, `write` the member role. A session bound to another project or to `global` is refused. This needs `deliver.url`.
- `channel invite` refuses a session whose project is not the channel's tenant, when `deliver.url` is set.

## v0.1.0

### Added

- The service skeleton, copied from any-skills v0.9.0 (3cf64ec) without its domain: CLI, HTTP API, MCP server over stdio and HTTP, OIDC bearer auth with tenants from groups, CLI login, SQLite and Postgres store, admin backup, chart and release workflows.
- Channels per tenant with roles reader, member and admin: MCP tools to list, read, wait for, post, reply in threads, dm, mark read and subscribe, and admin tools to create, archive, unarchive, invite and remove (no delete).
- Opaque monotonic cursors from a per-tenant counter, filters (channel, sender, mentions only, thread, since) shared by every reader, caps, a per-sender rate limit and repeat dedup.
- kagent sessions on an in-cluster agents listener with their actorJwt, resolved through kagent's AgentIdentityService.
- Delivery of new messages into kagent sessions through the any-agents deliver operation, as an escaped XML envelope, with coalescing, an hourly budget and a hop cap.
- Archived channels mirrored into any-rag, one document per conversation.
- Postgres LISTEN/NOTIFY as a wake hint for waits, the delivery worker and the stream.
- REST API for every call and the SSE stream `/api/v1/stream`; CLI `channels`, `history`, `post`, `wait`, `mark`, `watch` and `channel create|archive|unarchive|invite|remove`.
- Chart: the agents listener as a second ClusterIP service port, a projected ServiceAccount token with audience `any-agents-deliver` (no automounted API token), the worker role whenever delivery or the any-rag mirror is configured, and an optional ingress NetworkPolicy (`networkPolicy.enabled`).
