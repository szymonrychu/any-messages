## any-messages logout

Revoke and forget the cached token of the remote instance

### Synopsis

Revoke the cached refresh token at the identity provider that issued it (RFC 7009) and delete it from the cache. If the identity provider cannot be reached a warning is printed and the cached token is deleted all the same.

```
any-messages logout [flags]
```

### Options

```
  -h, --help   help for logout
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

