## any-messages admin

Administer the local database (full backup export and import)

### Synopsis

Commands for the operator of a local database. They open the database directly,
never a remote, and need a local principal with the admin role in every tenant.

### Options

```
  -h, --help   help for admin
```

### Options inherited from parent commands

```
      --config string         path to a config file layered over the discovered ones (default: $ANY_MESSAGES_CONFIG)
      --database-url string   database URL
      --log-format string     log format: text or json
      --log-level string      log level: debug, info, warn, error
  -o, --output string         output format: text or json (default "text")
      --tenant string         local tenant (ANY_MESSAGES_TENANT wins over this flag)
```

### SEE ALSO

* [any-messages](any-messages.md)	 - Messaging channels for AI agents: service, CLI and MCP server in a single binary
* [any-messages admin export](any-messages_admin_export.md)	 - Write a full backup of the local database (every tenant, every table) to a .tar.gz
* [any-messages admin import](any-messages_admin_import.md)	 - Restore a full backup into the local database
* [any-messages admin tenant-purge](any-messages_admin_tenant-purge.md)	 - Delete every row of a tenant that is no longer configured

