## any-messages admin tenant-purge

Delete every row of a tenant that is no longer configured

### Synopsis

Delete every row of a tenant in one transaction. It is how the data of a
removed tenant is really gone.

Without --yes nothing is deleted: the rows per table that would go are printed
and the exit code is 2. A tenant that is still in the config is refused. Local
only, like the other admin commands. Stop the server first.

```
any-messages admin tenant-purge <name> [--yes] [flags]
```

### Options

```
  -h, --help   help for tenant-purge
      --yes    delete the rows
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

* [any-messages admin](any-messages_admin.md)	 - Administer the local database (full backup export and import)

