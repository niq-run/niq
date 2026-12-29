# Model provider configuration

> Status: as-built (2026-12-18). English.
>
> This is the document the onboarding screen's "migrate from another agent"
> prompt points at. It describes niq's provider catalog (`provider.json`), lists
> where the mainstream coding agents keep their own model configuration, and
> explains how to carry an existing one over.

## What this is for

If you have already configured a model in another agent, you should not have to
type the endpoint and the key again. A migration is:

1. find the provider entries that already exist on this machine,
2. read the **endpoint**, the **credential**, the **model id** and the **wire
   protocol** out of them,
3. write them into niq's provider catalog (`provider.json`),
4. leave the original agent's configuration untouched, and
5. never print a secret in the conversation, a log or a commit.

## niq's provider configuration

niq keeps one global provider catalog, shared by every project:

```
<niq root>/common/providers/provider.json      # default: ~/.niq/common/providers/provider.json
```

It is a single JSON object:

```json
{
  "active": "deepseek",
  "providers": [
    {
      "name": "deepseek",
      "type": "openai-compatible",
      "base_url": "https://api.deepseek.com/v1",
      "api_key": "vault://provider/deepseek",
      "model": "deepseek-flash",
      "models": [
        { "name": "deepseek-flash", "context_window": 131072 }
      ],
      "context_window": 131072,
      "reasoning": true
    }
  ]
}
```

Field notes:

| Field | Meaning |
|---|---|
| `name` | Your own id for the provider. Referenced by workers (`params.provider`) and by `active`. |
| `type` | The wire protocol: `openai-compatible` (default), `openai-responses`, or `claude`. Legacy `deepseek` still works. |
| `base_url` | The API root. The protocol decides how the path is appended (see below). |
| `api_key` | A credential. A literal, or a reference: `vault://<entry>`, `env://VAR`, `file:///path`, or an inline `${env://VAR}`. |
| `model` | The default model for this provider. |
| `models` | Optional explicit model list (`["a","b"]` or `[{"name":"a","context_window":131072}]`). When present it is authoritative and the provider's `/models` endpoint is not queried. |
| `context_window` / `max_output` | Defaults applied to models that do not declare their own. |
| `input_types` | Provider-wide modalities (`text`, `image`, …) for models that do not declare theirs. |
| `reasoning`, `reasoning_efforts` | Whether the models think, and which effort levels they offer. |
| `headers` | Extra HTTP headers. Values are credential references too. |
| `auto_headers` | Set `false` to drop niq's automatic observability headers. |
| `echo_reasoning_content` | Tri-state DeepSeek thinking-mode fix-up; leave unset unless you know you need it. |

### `base_url` and the protocol

niq appends the endpoint itself, so the base URL must stop before it:

| `type` | Request path | `base_url` example |
|---|---|---|
| `openai-compatible` | `<base_url>/chat/completions` | `https://api.deepseek.com/v1` |
| `openai-responses` | `<base_url>/responses` | `https://api.openai.com/v1` |
| `claude` | `<base_url>/v1/messages` | `https://api.anthropic.com` (no `/v1` here) |

A URL that already contains `/chat/completions`, `/responses` or `/v1/messages`
is the most common cause of a 404 after a migration: the path is then doubled.

### Credentials

Prefer a reference over a literal key:

- `vault://<entry>` for the shared vault (`<niq root>/common/vault`, editable in
  the WebUI's Vault view);
- `env://VAR_NAME` when the key already lives in the environment;
- `file:///absolute/path` for a key file.

A literal string works too, but it is the one form that ends up in backups and
screenshots.

## Where the other agents keep it

This table is the short version; each agent gets its own section below.
`~` is the user's home, `%USERPROFILE%` on Windows.

| Agent | Config file | Credential | Model |
|---|---|---|---|
| Claude Code | `~/.claude/settings.json` (`env` block), `~/.claude.json` | `env.ANTHROPIC_AUTH_TOKEN` / `ANTHROPIC_API_KEY`, `apiKeyHelper`, or the OAuth login in `.credentials.json` / the keychain | `model`, `ANTHROPIC_MODEL` |
| Codex CLI | `~/.codex/config.toml` | `~/.codex/auth.json`, or `env_key` naming an environment variable | `model`, `model_provider` |
| OpenCode | `~/.config/opencode/opencode.json` (project: `opencode.json`) | `options.apiKey`, or the stored credentials (`auth.json` in 1.x, `opencode.db` in 2.x) | `model`, `provider.*.models` |
| Gemini CLI | `~/.gemini/settings.json`, `~/.gemini/.env` | `GEMINI_API_KEY`, or a Google/Vertex login | `model.name`, `GEMINI_MODEL` |
| Aider | `~/.aider.conf.yml`, `.env`, environment | `OPENAI_API_KEY`, `ANTHROPIC_API_KEY`, `PROVIDER_API_KEY`, `.env` | `model` |
| Continue | `~/.continue/config.yaml`, `~/.continue/.env` | `models[].apiKey`, `${{ secrets.NAME }}` | `models[].model`, `models[].provider` |
| pi | `~/.pi/agent/models.json` (`providers`), `~/.pi/agent/settings.json` | `~/.pi/agent/auth.json`, `providers.*.apiKey`, provider env vars | `providers.*.models[].id`, `--model` |
| Cline | `~/.cline/data/settings/providers.json` (global), `.cline/` (project) | same file (plaintext `apiKey`) | the provider entry's model id |
| Cursor / Copilot / GUI IDEs | App settings or OS keychain, not a portable file | OS keychain | App settings |

Environment variables are the lowest common denominator and often the only
place a GUI-only tool keeps its endpoint. Check the shell profile
(`~/.zshrc`, `~/.bashrc`, `~/.profile`) and any `.env` file in the home or the
project root for names like `OPENAI_BASE_URL`, `OPENAI_API_BASE`,
`ANTHROPIC_BASE_URL`, `DEEPSEEK_API_KEY`, `*_API_KEY`.

## Finding what is on this machine

Read-only inventory first. Print **names and endpoints**, never values:

```sh
# Which config files exist
ls -la ~/.claude/settings.json ~/.claude.json ~/.codex/config.toml \
       ~/.config/opencode/opencode.json ~/.gemini/settings.json \
       ~/.aider.conf.yml ~/.continue/config.yaml 2>/dev/null

# Which provider-related variables are set (names only)
env | cut -d= -f1 | grep -Ei 'API_KEY|BASE_URL|API_BASE|ANTHROPIC|OPENAI|GEMINI|DEEPSEEK'
```

Then read one file at a time and extract only the four facts you need
(endpoint, key **reference or value**, model, protocol). When you show a key to
the user for confirmation, show a prefix:

```sh
# e.g. sk-ab…12cd -- enough to recognise, not enough to use
```

## Per-agent details

### Claude Code

- **Endpoint and key** live in the `env` block of `~/.claude/settings.json`
  (or the project's `.claude/settings.local.json`):

  ```json
  {
    "env": {
      "ANTHROPIC_BASE_URL": "https://llm-gateway.example.com",
      "ANTHROPIC_AUTH_TOKEN": "<key>"
    }
  }
  ```

  `ANTHROPIC_AUTH_TOKEN` is sent as `Authorization: Bearer`, `ANTHROPIC_API_KEY`
  as `X-Api-Key`. A shell export of the same variable loses to the settings file.
- **Model**: the `model` field, `ANTHROPIC_MODEL`, or the tier aliases
  (`ANTHROPIC_DEFAULT_OPUS_MODEL`, `_SONNET_`, `_HAIKU_`).
- **Protocol**: Anthropic Messages (`POST /v1/messages`).
- **Careful**: an OAuth login (Claude Pro/Max) is a subscription, not an API
  key. It is not a credential niq can reuse; migrate only the explicit
  endpoint/key form.
- **niq mapping**: `type: "claude"`, `base_url` = `ANTHROPIC_BASE_URL` **without**
  `/v1`, `api_key` = the token, `model` = the model id the gateway accepts.

### Codex CLI

- `~/.codex/config.toml` (or `$CODEX_HOME/config.toml`):

  ```toml
  model = "gpt-5.4"
  model_provider = "proxy"

  [model_providers.proxy]
  name = "Company proxy"
  base_url = "https://llm-proxy.example.com/v1"
  env_key = "PROXY_API_KEY"
  wire_api = "responses"
  ```

- **Key**: `env_key` names an environment variable (the value is not in the
  file). `~/.codex/auth.json` (or the OS keychain) holds the login cache.
- **Protocol**: `wire_api = "responses"` (the only supported value in recent
  versions) → OpenAI Responses.
- **niq mapping**: `type: "openai-responses"`, `base_url` = the provider's
  `base_url`, `api_key` = `env://<env_key name>` (or the value of that
  variable), `model` = the top-level `model`.

### OpenCode

- Global `~/.config/opencode/opencode.json` (or `$XDG_CONFIG_HOME`), project
  `opencode.json`, or `$OPENCODE_CONFIG`. A project file wins over the global
  one for the same keys.
- Provider shape (1.x, still read by 2.x):

  ```json
  {
    "provider": {
      "myrelay": {
        "npm": "@ai-sdk/openai-compatible",
        "name": "My Relay",
        "options": {
          "baseURL": "https://api.example.com/v1",
          "apiKey": "{env:MYRELAY_API_KEY}"
        },
        "models": { "your-model-id": { "name": "Your Model" } }
      }
    },
    "model": "myrelay/your-model-id"
  }
  ```

- **Protocol**: `npm` says it. `@ai-sdk/openai-compatible` → chat completions;
  `@ai-sdk/openai` → Responses; `@ai-sdk/anthropic` → Anthropic Messages.
- **Key**: `options.apiKey` (`{env:VAR}` is a reference), or credentials stored
  by `opencode auth` (`auth.json` in 1.x, the `opencode.db` credential table in
  2.x). Stored credentials win over the config file.
- **niq mapping**: `base_url` = `options.baseURL`, `api_key` = the key or its
  reference, `model` = the part after `/` in `model`, and the type from `npm`.

### Gemini CLI

- `~/.gemini/settings.json` (project: `.gemini/settings.json`) with a `model`
  object (`{ "name": "..." }`); `~/.gemini/.env` or the environment for
  `GEMINI_API_KEY`, `GOOGLE_API_KEY`, `GOOGLE_CLOUD_PROJECT`,
  `GOOGLE_GENAI_USE_VERTEXAI`.
- **Protocol**: Google's Generative Language API (or Vertex AI), which is
  neither OpenAI nor Anthropic shaped.
- **niq mapping**: only if the key is used against an OpenAI-compatible
  endpoint (many Google models are also served through one) →
  `type: "openai-compatible"` with that endpoint. A raw Gemini key with the
  Google endpoint cannot be expressed as a niq provider entry; leave it alone
  and say so.

### Aider

- `~/.aider.conf.yml` (searched in the home, the git root and the cwd; later
  wins), environment variables and `.env`:

  ```yaml
  model: openai/<model-id>
  openai-api-base: https://api.example.com/v1
  ```

- **Key**: `OPENAI_API_KEY`, `ANTHROPIC_API_KEY`, `--api-key provider=<key>`
  (which sets `PROVIDER_API_KEY`), or `.env`.
- **niq mapping**: `base_url` = `openai-api-base`, `api_key` = the matching
  key, `model` = the model id without the `openai/`/`deepseek/` prefix, type
  `openai-compatible` (or `claude` for an Anthropic-style base).

### Continue

- `~/.continue/config.yaml` (`%USERPROFILE%\.continue\config.yaml`), secrets in
  `~/.continue/.env` or the workspace `.env`:

  ```yaml
  models:
    - name: My Model
      provider: openai
      model: my-custom-model
      apiBase: http://my-endpoint/v1
      apiKey: ${{ secrets.MY_API_KEY }}
  ```

- **niq mapping**: `base_url` = `apiBase`, `api_key` = the secret's value (or
  `env://MY_API_KEY`), `model` = `model`; `provider: anthropic` → type `claude`,
  otherwise `openai-compatible`.

### pi

- Agent directory `~/.pi/agent` (override: `PI_CODING_AGENT_DIR`):
  - `models.json` - the provider definitions;
  - `auth.json` - saved API keys and OAuth credentials;
  - `settings.json` - preferences and the default model.

  ```json
  {
    "providers": {
      "myrelay": {
        "baseUrl": "https://api.example.com/v1",
        "api": "openai-completions",
        "apiKey": "$MYRELAY_API_KEY",
        "models": [{ "id": "my-model", "contextWindow": 131072 }]
      }
    }
  }
  ```

- **Protocol**: `api` is `openai-completions`, `openai-responses`,
  `anthropic-messages` or `google-generative-ai`.
- **Key resolution** in pi: `--api-key`, then `auth.json`, then `models.json`'s
  `apiKey`, then environment variables. `apiKey` accepts a literal, `$NAME` /
  `${NAME}` interpolation or `!command` output.
- **niq mapping**: `base_url` = `baseUrl`, `api_key` = the key or
  `env://NAME`, `model` = the chosen `models[].id`, and the type from `api`
  (`openai-completions` → `openai-compatible`, `openai-responses` →
  `openai-responses`, `anthropic-messages` → `claude`).

### Cline

- Global configuration `~/.cline/` (shared by the VS Code extension, the CLI
  and the SDK): `data/settings/providers.json` holds the provider entries and
  API keys in plaintext; project configuration is `.cline/`.
- **Protocol**: the selected API provider decides - "OpenAI Compatible" is chat
  completions, "Anthropic" is Messages, and so on.
- **niq mapping**: the entry's base URL, key and model id map 1:1 to
  `base_url`, `api_key` and `model`; pick the type from the provider.

### GUI-only agents (Cursor, Copilot, Windsurf, …)

Their model settings live in the app's own UI or the OS keychain, not in a
portable file. If the endpoint is also exported to the environment
(`OPENAI_BASE_URL`, `ANTHROPIC_BASE_URL`), migrate from there; otherwise there
is nothing to copy and the user has to re-enter the endpoint and key in niq's
Providers panel.

## The migration recipe

1. **Inventory** (see above) and pick the agents that actually have a usable
   provider entry. An OAuth subscription is not one.
2. **Classify the protocol** from the source config: Anthropic Messages →
   `claude`; OpenAI Responses → `openai-responses`; OpenAI chat completions
   (the default for OpenRouter, DeepSeek, most relays and `openai-compatible`
   SDKs) → `openai-compatible`.
3. **Normalize the base URL** for that protocol (see the path table). Drop
   trailing `/chat/completions`, `/responses`, `/v1/messages`, and for `claude`
   the trailing `/v1`.
4. **Read the model id** from the source. It must be an id the endpoint
   serves, not an agent's alias (`sonnet`, `fast`, `default`). When in doubt,
   ask the endpoint's `/models` list.
5. **Write the entry** into `provider.json` (merge, never replace the file):

   ```json
   {
     "name": "my-gateway",
     "type": "openai-compatible",
     "base_url": "https://api.example.com/v1",
     "api_key": "vault://provider/my-gateway",
     "model": "my-model",
     "models": [{ "name": "my-model", "context_window": 131072 }],
     "reasoning": true
   }
   ```

6. **Store the key safely**: put the value in the vault (WebUI → Vault) or an
   environment variable and reference it. Only write a literal key when the
   user explicitly asks for one.
7. **Set `active`** (or leave it: the first provider is the default).
8. **Apply**: the WebUI's Providers panel writes the file and reloads the
   catalog; a hand edit is picked up after `niq restart`.
9. **Verify** without spending tokens: the Providers panel lists the entry and
   its models. Then a one-line prompt through a reason worker ("Reply with the
   single word: ready") proves the key, the URL and the model together.

## What cannot be migrated

- **OAuth/subscription logins** (Claude Pro, ChatGPT Plus, Google account,
  Copilot): they authenticate an interactive app, not an API key. Use an API
  key or a gateway that issues one.
- **Agent-specific abstractions**: tier aliases, per-agent model roles
  (`small_model`, `weak-model`, autocomplete models), prompt caching settings.
  niq has one model per reason worker plus effort levels; map the important one.
- **Embeddings / rerankers / autocomplete models**: not part of niq's reason
  worker surface.
- **Vertex AI / Bedrock credential chains**: unless you also have a simple
  OpenAI-compatible endpoint in front of them.

## Troubleshooting

| Symptom | Likely cause |
|---|---|
| 404 on every request | base URL already contains the protocol path, or the wrong `type` (e.g. `openai-compatible` against a Responses-only gateway) |
| 401 / 403 | the key is a subscription login, was truncated, or belongs to another provider; check which variable actually won |
| "model not found" | an agent alias was copied instead of the real model id |
| Streams cut off | the gateway does not support the protocol's streaming shape; try the other wire protocol |
| Context errors after a while | `context_window` is missing or too small; set it on the model |
| Works in the other agent, not in niq | the other agent may add headers (`anthropic-version`, `anthropic-beta`) or use a different path; compare with `curl -v` |

## Adding this to a prompt

The onboarding prompt is meant to be pasted into an agent that has read access
to this machine. It asks the agent to read this document, find the existing
configuration and copy it into niq. If you are writing your own version, keep
the same three constraints:

1. name the exact files to read;
2. say where niq's configuration goes;
3. forbid printing secrets and committing them.
