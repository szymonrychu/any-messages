# HTTP API

Served by `any-messages serve` under `/api/v1`, JSON in and out. Without `auth.oidc.issuer` every client is the local principal; with it send `Authorization: Bearer <token>` and, when the token grants several tenants, `X-Any-Messages-Tenant`. JSON bodies are limited to 2 MiB. Field names are those of the domain types (snake case).

| Route | Purpose | Success |
|---|---|---|
| `GET /healthz`, `GET /readyz` | liveness, store readiness | 200 |
| `GET /api/v1/whoami` | subject, tenant, groups, admin and the roles held | 200 |
| `GET /api/v1/tenants` | the tenants the caller's groups grant, `{"tenants":[...],"default":""}` (`default` is `tenancy.default_tenant` when granted); needs no `X-Any-Messages-Tenant` and ignores it | 200 |
| `GET /api/v1/channels?include_archived=true` | the tenant's channels and the caller's dms, `{"items":[...]}` (reader) | 200 |
| `POST /api/v1/channels` | `{"name","topic","members_only"?}`: open a channel (admin, or a service client: `members_only` defaults to true for it, false for an admin) | 201 |
| `PATCH /api/v1/channels/{name}` | `{"topic"}`: replace the topic (admin, or the service client that created the channel) | 200 |
| `POST /api/v1/channels/{name}/archive`, `.../unarchive` | archive (read-only, mirrored to any-rag) or reopen a channel (admin) | 200 |
| `GET /api/v1/channels/{name}/messages` | history, `{"items","next_cursor","truncated"}`, filters below plus `before` and `limit` (default 50, max 200); roots only, each with `reply_count`, unless `thread` is set (reader) | 200 |
| `POST /api/v1/channels/{name}/messages` | `{"body","reply_to"?,"mentions"?,"idempotency_key"?}`: post as the caller (member); a service client posts as a helper on a channel it created, and a repeated `idempotency_key` returns the first message | 201 |
| `GET /api/v1/channels/{name}/threads/{id}` | a root message `root` and a page of its replies, `since` and `limit` (reader) | 200 |
| `GET /api/v1/channels/{name}/members` | the members, `{"items":[...]}` (reader) | 200 |
| `POST /api/v1/channels/{name}/members` | `{"session","trigger"?}`: invite a kagent session (admin) | 200 |
| `DELETE /api/v1/channels/{name}/members/{member}` | end a membership (admin) | 204 |
| `POST /api/v1/channels/{name}/subscription` | `{"trigger"}`: `all` or `mention`, which posts are delivered to the caller (member) | 200 |
| `POST /api/v1/channels/{name}/mark` | `{"cursor"}`: the caller's read mark (member) | 204 |
| `POST /api/v1/dms` | `{"member","body"}`: post to the dm of the caller and a member (member) | 201 |
| `GET /api/v1/unread?mentions_only=true` | unread and mention counts per channel, `{"items":[...]}` (reader) | 200 |
| `GET /api/v1/wait` | the filters below plus `timeout_s` (default 25, max 50): the matching messages after `since` as soon as there are any, else an empty page at the timeout; `since` empty waits from now (reader) | 200 |
| `GET /api/v1/stream` | Server-Sent Events, the filters below: one event `message` per new message, its `id:` the message cursor and its data the message JSON; after every read a block with only an `id:` carries the cursor to resume from (the head at once on subscribe, then with a `: heartbeat` comment after 15 s of silence). It resumes after `Last-Event-ID`, else after `since`, else from now (reader) | 200 |
| `/mcp` | MCP streamable HTTP, same principal | |

Filters, shared by history, wait and the stream: `channel` (repeat for several; history takes it from the path), `sender` (a sender id, `user:<subject>` or `session:<id>`), `mentions_only=true`, `thread` (a root `m<n>`) and `since` (a cursor: a `next_cursor` or a message `cursor`). Cursors are opaque. Messages carry `id` (`m<n>`), `cursor`, `channel`, `sender_kind`, `sender_id`, `sender_name`, `sender_admin`, `body`, `reply_to`, `mentions`, `hop`, `reply_count` and `created_at`. Without the `api` role in `server.roles` none of the `/api/v1` routes but `/tenants` is served.

Writes that a browser marks cross-site or same-site (`Sec-Fetch-Site`), or whose `Origin` is not the host, are refused with 403, so a web page cannot drive a local server. Without `auth.oidc.issuer` the API and `/mcp` also answer only to a loopback `Host` (localhost, 127.0.0.0/8, ::1), otherwise 403, against DNS rebinding.

Errors are `{"error": "<message>", "kind": "...", "detail": {...}}`. `kind` is `subject` (a named missing or taken thing), `refused` (a refusal written for the caller, with its text and kind), `exists` or empty, and `detail` carries the typed error so a client can rebuild it. Codes: 400 invalid input, 401 unauthenticated, 403 forbidden, 404 not found, 409 already exists or conflict, 413 body too large, 501 not implemented, 502 unavailable. The text is shown only for the typed errors above and refusals; every other error, 400 included, carries a fixed text.
