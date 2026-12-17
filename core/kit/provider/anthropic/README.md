# anthropic — the Messages adapter

`anthropic` implements `llm.LLMProvider` for Anthropic-compatible Messages APIs,
including DeepSeek's Anthropic-compatible endpoint. `New(Config)` builds a
`Provider`; the assembly (`app/standalone/provider`) selects it for the
`claude` / `anthropic` provider type and injects it into a reason worker. It is
a `kit` part — no identity, only wire translation. Defaults: base
`https://api.anthropic.com`, model `claude-sonnet-4-20250514`, version
`2023-06-01`.

## The shape

It POSTs to `/v1/messages` with `anthropic-version` and `x-api-key` headers. The
system prompt (and system-role messages) collapse into the `system` field; turns
become `messages`, where a tool result is a `user` `tool_result` block carrying
`tool_use_id` and `is_error`. Assistant thinking becomes a `thinking` block
(with its signature), tool calls become `tool_use` with a parsed input object,
and images become base64 `image` blocks. `ctx.Tools` become `tools` with
`input_schema`, `ToolChoice` maps to `{auto|none|any|tool}`, and `max_tokens`
defaults to 4096.

## Mapping back

The response's `thinking` / `text` / `tool_use` blocks become `llm.ContentBlock`s,
and `stop_reason` is normalized (`end_turn`/`stop_sequence` → `stop`, `tool_use`
→ `tool_calls`). `usageFromAnthropic` sums `input_tokens + cache_creation +
cache_read` into `InputTokens` — Anthropic reports cache tokens separately, so
the total prompt is the sum — and exposes the two cache counts as a breakdown.
Streaming handles `message_start`, `content_block_start`/`delta`/`stop`,
`message_delta` (usage and stop reason) and `message_stop`, accumulating tool
arguments from `input_json_delta`.

## Boundaries and place in the ladder

Errors are classified into `llm.LLMError` types (401/403 auth, 429/529 rate
limit, and context overflow only when genuine, other 4xx as bad request). It does
not retry, budget, or cost-track, and owns no worker identity or event loop.

```go
p := anthropic.New(anthropic.Config{
    APIKey:  key,
    BaseURL: "https://api.deepseek.com/anthropic",
    Model:   "deepseek-flash",
})
stream, err := p.CompleteStream(ctx, &llm.CompletionRequest{
    Context: &llm.Context{SystemPrompt: "…"},
})
```

## Observability headers

When `CompletionRequest.Meta` is set, the adapter emits the conventional request
headers (W3C `traceparent`, `x-session-id`, `x-niq-session-id`, `x-request-id`,
`x-niq-trace-id`, `x-niq-request-kind`, `User-Agent: niq`) through the shared
`internal/reqheaders` helper. `x-request-id` and the traceparent span id are fresh
per HTTP request; session and trace stay stable across rounds. Configured
`Headers` are applied last and may override automatic values or use request-scoped
templates. `DisableAutoHeaders` suppresses the automatic set.
