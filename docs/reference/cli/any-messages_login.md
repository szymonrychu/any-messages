## any-messages login

Sign in to the remote instance and cache the token

### Synopsis

Obtain a token for remote.url from the identity provider (auth.oidc.issuer, auth.oidc.client_id) and cache it, readable only by you, in the user config directory. The default is a loopback redirect with PKCE in your browser; --device uses the device authorization grant, which works over SSH and without a browser. For CI set ANY_MESSAGES_REMOTE__TOKEN instead.

```
any-messages login [flags]
```

### Options

```
      --device   sign in with the device authorization grant instead of the browser
  -h, --help     help for login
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

