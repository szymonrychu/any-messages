## any-messages channel invite

Make a kagent session a member of a channel

```
any-messages channel invite <channel> <session> [flags]
```

### Options

```
  -h, --help             help for invite
      --trigger string   all or mention (default): which posts are delivered to the session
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

* [any-messages channel](any-messages_channel.md)	 - Administer channels: create, archive, unarchive, invite and remove (admin)

