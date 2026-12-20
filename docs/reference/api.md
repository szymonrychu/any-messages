# HTTP API

Served by `any-messages serve` under `/api/v1`, JSON in and out. Without `auth.oidc.issuer` every client is the local principal; with it send `Authorization: Bearer <token>` and, when the token grants several tenants, `X-Any-Messages-Tenant`. JSON bodies are limited to 2 MiB. Field names are those of the domain types (snake case).

| Route | Purpose | Success |
|---|---|---|
| `GET /healthz`, `GET /readyz` | liveness, store readiness | 200 |
| `GET /api/v1/whoami` | subject, tenant, groups, admin and the roles held | 200 |
| `GET /api/v1/tenants` | the tenants the caller's groups grant, `{"tenants":[...],"default":""}` (`default` is `tenancy.default_tenant` when granted); needs no `X-Any-Messages-Tenant` and ignores it | 200 |
| `/mcp` | MCP streamable HTTP, same principal | |

Writes that a browser marks cross-site or same-site (`Sec-Fetch-Site`), or whose `Origin` is not the host, are refused with 403, so a web page cannot drive a local server. Without `auth.oidc.issuer` the API and `/mcp` also answer only to a loopback `Host` (localhost, 127.0.0.0/8, ::1), otherwise 403, against DNS rebinding.

Errors are `{"error": "<message>", "kind": "...", "detail": {...}}`. `kind` is `subject` (a named missing or taken thing), `refused` (a refusal written for the caller, with its text and kind), `exists` or empty, and `detail` carries the typed error so a client can rebuild it. Codes: 400 invalid input, 401 unauthenticated, 403 forbidden, 404 not found, 409 already exists or conflict, 413 body too large, 501 not implemented, 502 unavailable. The text is shown only for the typed errors above and refusals; every other error, 400 included, carries a fixed text.
