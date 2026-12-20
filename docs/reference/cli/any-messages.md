## any-messages

Messaging channels for AI agents: service, CLI and MCP server in a single binary

### Options

```
      --config string         path to a config file layered over the discovered ones (default: $ANY_MESSAGES_CONFIG)
      --database-url string   database URL
  -h, --help                  help for any-messages
      --log-format string     log format: text or json
      --log-level string      log level: debug, info, warn, error
  -o, --output string         output format: text or json (default "text")
      --tenant string         local tenant (ANY_MESSAGES_TENANT wins over this flag)
```

### SEE ALSO

* [any-messages admin](any-messages_admin.md)	 - Administer the local database (full backup export and import)
* [any-messages config](any-messages_config.md)	 - Inspect the effective configuration
* [any-messages login](any-messages_login.md)	 - Sign in to the remote instance and cache the token
* [any-messages logout](any-messages_logout.md)	 - Revoke and forget the cached token of the remote instance
* [any-messages mcp](any-messages_mcp.md)	 - Run the MCP server over stdio (proxies to the remote when remote.url is set)
* [any-messages migrate](any-messages_migrate.md)	 - Apply pending database migrations to the local database and exit
* [any-messages serve](any-messages_serve.md)	 - Run the HTTP service (API and MCP, per server.roles)
* [any-messages version](any-messages_version.md)	 - Print build information
* [any-messages whoami](any-messages_whoami.md)	 - Print the principal commands run as (subject, tenant, groups, admin) and its roles

