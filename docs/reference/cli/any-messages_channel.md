## any-messages channel

Administer channels: create, archive, unarchive, invite and remove (admin)

### Options

```
  -h, --help   help for channel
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
* [any-messages channel archive](any-messages_channel_archive.md)	 - Archive a channel: it becomes read-only and its conversation is stored in any-rag
* [any-messages channel create](any-messages_channel_create.md)	 - Open a new channel
* [any-messages channel invite](any-messages_channel_invite.md)	 - Make a kagent session a member of a channel
* [any-messages channel remove](any-messages_channel_remove.md)	 - End the membership of a member in a channel
* [any-messages channel unarchive](any-messages_channel_unarchive.md)	 - Open an archived channel again

