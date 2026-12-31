# @niq.run/niq-acp

The niq agent for editors that speak the
[Agent Client Protocol](https://agentclientprotocol.com/) (ACP).

An ACP editor spawns `niq-acp` as a subprocess and talks JSON-RPC over
stdin/stdout. The agent reaches a running niq project through its gateway; it is
not a second runtime.

## Install

```sh
npm install -g @niq.run/niq-acp
```

## Editor configuration

Point the editor at `niq-acp` and tell it which gateway and project to use:

```jsonc
{
  "niq": {
    "command": "npx",
    "args": ["-y", "@niq.run/niq-acp"],
    "env": {
      "NIQ_ACP_GATEWAY_URL": "http://127.0.0.1:9527",
      "NIQ_ACP_PROJECT": "demo"
    }
  }
}
```

A remote gateway also takes basic-auth credentials:

```jsonc
"env": {
  "NIQ_ACP_GATEWAY_URL": "https://niq.example.com:9527",
  "NIQ_ACP_GATEWAY_AUTH": "alice:s3cret",
  "NIQ_ACP_PROJECT": "demo"
}
```

The same values can live in `<niq home>/gateway/outbound/acp.json`:

```json
{
  "gateway": { "mode": "remote", "url": "https://niq.example.com:9527", "auth": { "user": "alice", "pass": "s3cret" } },
  "project": "demo"
}
```

`NIQ_ACP_GATEWAY_URL`, `NIQ_ACP_GATEWAY_AUTH` (`user:pass`), `NIQ_ACP_PROJECT`,
and `NIQ_ACP_CONFIG` (an explicit config path) override the file.

## Scope

`initialize`, `session/new`, `session/prompt`, `session/cancel`,
`session/set_config_option` (model), and `session/update`. If the editor
advertises `fs` / `terminal`, niq also exposes them as bus tools for its reason
workers (`ide.read_text_file`, `ide.write_text_file`, `ide.exec`).

Not implemented: `session/request_permission`, `fs/*` and `terminal/*` as
client capabilities consumed by the agent itself, `session/load`, modes,
subagents, and elicitation.
