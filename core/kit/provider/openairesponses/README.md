# openairesponses — the Responses adapter

`openairesponses` implements `llm.LLMProvider` for OpenAI's Responses API format,
including DeepSeek's Responses-compatible endpoint. `New(Config)` builds a
`Provider`; the assembly (`app/standalone/provider`) selects it for the
`openai-responses` / `responses` / `deepseek-responses` types and injects it into
a reason worker. It is a `kit` part — no identity, only wire translation. Default
model `gpt-4o`; the assembly wires it, with `deepseek-flash` and base
`https://api.deepseek.com`.

## The shape: how it differs from Chat Completions

Despite sharing `openai`'s default base URL, this adapter speaks a different wire.
It POSTs to `baseURL + "/responses"` (not `/chat/completions`), and the request is
not a `messages` array. The system prompt is sent as `instructions`, and the
conversation becomes a typed `input` item list: `message` items (role
system/user/assistant with `input_text`, `output_text` or `input_image` parts),
`function_call_output` items (with `call_id` and `output`) for tool results, and
`function_call` items (id/call_id/name/arguments) for the assistant's calls.
Tools are flat `{type:"function", name, description, parameters}` at the top
level (no nested `function`); `max_output_tokens` replaces `max_tokens`, and
`reasoning:{effort}` replaces `reasoning_effort`.

## Response, streaming, usage

The reply is an `output` item list rather than `choices`: a `message` item yields
text, a `reasoning` item yields thinking, and a `function_call` item yields a
tool-call block; top-level `status` maps to the stop reason (`completed` → `stop`,
`incomplete` → `length`, `failed` → `error`). Streaming is event-typed SSE —
`response.output_text.delta`, `response.reasoning_text.delta`,
`response.output_item.added`, `response.function_call_arguments.delta/done`,
`response.completed`/`incomplete`/`failed`, and `error` — instead of `[DONE]`,
and usage arrives on the completed event. `usageFromResponses` maps
input/output/total, taking cached tokens from `input_tokens_details.cached_tokens`.

## Boundaries and place in the ladder

It speaks the Responses format only; the Chat Completions adapter is `openai`.
It shares the same error classification (context overflow only when genuine, other
4xx as bad request), does not retry or budget, and owns no worker identity or
event loop — a `kit` part injected into a worker.

```go
p := openairesponses.New(openairesponses.Config{
    APIKey:  key,
    BaseURL: "https://api.deepseek.com",
    Model:   "deepseek-flash",
})
resp, err := p.Complete(ctx, &llm.CompletionRequest{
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
