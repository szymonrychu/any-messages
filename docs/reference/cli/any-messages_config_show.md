## any-messages config show

Print the effective configuration with secrets redacted

```
any-messages config show [flags]
```

### Options

```
  -h, --help   help for show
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

* [any-messages config](any-messages_config.md)	 - Inspect the effective configuration

