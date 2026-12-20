## any-messages wait

Wait for new messages after a cursor and print them, or an empty page at the timeout

```
any-messages wait [flags]
```

### Options

```
      --channel stringArray   wait on this channel (repeat for several; none waits on every channel you may read)
  -h, --help                  help for wait
      --since string          wait for messages after this cursor (default: from now)
      --timeout duration      how long to wait, at most 50s (default 25s)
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

