# openai — the Chat Completions adapter

`openai` implements `llm.LLMProvider` for OpenAI and OpenAI-compatible Chat
Completions APIs (vLLM, Ollama, Groq, DeepSeek, OpenRouter, …). `New(Config)`
builds a `Provider`; the assembly (`app/standalone/provider`) picks it for the
`deepseek` / `openai-compatible` / default provider types and injects the result
into a reason worker as the model backend. It is a part in `core/kit/` — it
carries no identity, only wire translation.

## What it maps (request)

It POSTs to `baseURL + "/chat/completions"`. An `llm.Context` becomes a
`messages` array: the system prompt is the first `system` message, each turn is
converted by `messageToChat`, and an assistant message that ends up empty is
dropped so it cannot wedge the request. Assistant tool calls go to `tool_calls`
(`function` name plus a JSON-string `arguments`); tool results go to
`role:"tool"` with `tool_call_id`; thinking (`ContentThinking`) goes to
`reasoning_content`, never folded into `content`. Images switch `content` to an
`image_url` array (base64 `data:`). `ctx.Tools` become
`{"type":"function","function":{…}}`, and `ToolChoice` maps auto / required /
none / named. On stream it sets `stream_options.include_usage`, and forwards
`reasoning_effort` when present; `max_tokens`, `temperature`, `top_p` and `stop`
pass through.

## What it maps (response, streaming, usage)

Non-streaming decodes `choices[0]` into an assistant `llm.Message`:
`reasoning_content` becomes a thinking block, `content` (string or array)
becomes text/thinking blocks, `tool_calls` become tool-call blocks (a missing id
is synthesized as `call_N`), and `finish_reason` becomes `StopReason`. Streaming
reads `data: ` SSE lines until `[DONE]`, pushing the `EventThinking` / `EventText`
/ `EventToolCall` start-delta-end events and ending with a rebuilt message. Usage
is normalized by `usageFromChat`: `prompt_tokens` already includes cached tokens
here, so `InputTokens` is taken as-is, and the cached part is read from either
OpenAI's `prompt_tokens_details.cached_tokens` or DeepSeek's top-level
`prompt_cache_hit_tokens`. `ListModels` hits `/models` and reads the context
window from `context_window` or `context_length`.

## Boundaries

It speaks Chat Completions only — the Responses format lives in
`openairesponses`, not here. It does not retry, budget, or track cost; it
classifies failures into `llm.LLMError` types, reporting `ErrorContextLength`
only for a genuine overflow and every other 4xx as `ErrorBadRequest`, and leaves
the policy to the reason worker. It owns no worker identity and no event loop.

## Place in the ladder, and usage

A `kit` part: named in the assembly, injected into a worker, exposing only the
`llm.LLMProvider` surface (`Complete`, `CompleteStream`, `ListModels`).

```go
p := openai.New(openai.Config{
    APIKey:  key,
    BaseURL: "https://api.deepseek.com/v1",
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

## Files

| File | Responsibility |
|---|---|
| `provider.go` | `Config`, `Provider`, request/response mapping, streaming, error classification |

Four test files cover the wire quirks: usage normalization for both cache
shapes, context-overflow classification, dropping empty assistant messages, and
synthesizing missing tool-call ids.
