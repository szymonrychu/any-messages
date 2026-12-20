# Quickstart: service and container

`any-messages serve` runs the HTTP API (`/api/v1`) and the MCP endpoint (`/mcp`) on one listener, per `server.roles` (default `api,mcp`). Without `auth.oidc.issuer` every client is the local principal, so the server refuses a listen address that is not loopback unless `--insecure` is given. Start it on loopback and use the API:

```sh ci
export ANY_MESSAGES_DATABASE__URL="file:$PWD/service.db"
(exec any-messages serve --listen 127.0.0.1:7878 2>/dev/null) &
server=$!
curl -sf --retry 30 --retry-delay 1 --retry-connrefused http://127.0.0.1:7878/readyz
curl -sf http://127.0.0.1:7878/api/v1/whoami | grep -q '"subject"'
kill "$server"
```

The routes are in the [API reference](../reference/api.md). The release image `ghcr.io/szymonrychu/any-messages` (multi-arch, non-root) runs `any-messages serve` on port 8080; CI runs this block verbatim against the snapshot image:

```sh image
docker run -d --rm --name any-messages -p 127.0.0.1:8080:8080 \
  ghcr.io/szymonrychu/any-messages:latest serve --listen 0.0.0.0:8080 --insecure
curl -sf --retry 30 --retry-delay 1 --retry-connrefused --retry-all-errors http://127.0.0.1:8080/readyz
```

`docker stop any-messages` stops it. `--insecure` is acceptable here only because the port is published on loopback. For anything shared set `auth.oidc.issuer` and put TLS in front. The image keeps its SQLite file inside the container: mount a volume or use Postgres (`database.driver: postgres`) for data you want to keep.
