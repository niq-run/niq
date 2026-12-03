# llm — the provider-neutral contract for calling a model

`llm` is the narrow waist between a worker that wants a completion and a
provider adapter that speaks some vendor API. It defines the request shape
(`Context`, `Message`, `ContentBlock`, `ToolDef`, `ToolChoice`), the
`LLMProvider` interface, the streaming `EventStream`, and the token/cost/model
value types. Adapters implement the interface; callers never see vendor
objects. The adapters live in `core/kit/provider/{anthropic,openai,
openairesponses}`, and the reason and coding workers consume them.

## The shape

`Context` is one call's input: a `SystemPrompt`, `[]Message`, `[]ToolDef`, the
model name, and optional generation parameters (`Temperature`, `MaxTokens`,
`TopP`, `Stop`, `ReasoningEffort`, `JSONMode`, `Seed`). `Clone` copies the slices
so a caller can derive a request without mutating the original, and the `Set*`
methods are pointer helpers for the optional fields.

`Message` pairs a `Role` (`system` / `user` / `assistant` / `tool`) with a
`[]ContentBlock`. A block is typed: `ContentText`, `ContentThinking` (with
`Signature` / `Redacted`), `ContentToolCall` (id, name, JSON `ToolArguments`),
or `ContentImage` (base64 `Data` and `MIMEType`). Tool results ride on a `Role`
`tool` message through `ToolCallID` / `ToolName` / `IsError`. Messages also
carry optional `Usage`, `Cost`, `StopReason`, and the `Model` that produced them.

`LLMProvider` is three methods: `Complete` returns a `CompletionResponse`
(`Message`, `Usage`, `Cost`); `CompleteStream` returns an `*EventStream`;
`ListModels` returns `[]ModelInfo` (context window, max output, modality flags,
`Pricing`). Errors are `*LLMError` with an `ErrorType` (`authentication`,
`rate_limit`, `context_length`, `bad_request`, `provider`, `timeout`, `aborted`),
wrapping the cause.

`ToolChoice` chooses whether tools must be called: `ToolChoiceAuto`,
`ToolChoiceRequired`, `ToolChoiceNone`, or `ToolChoiceNamed{Name}`, each with a
provider-agnostic `Code()` (`auto` / `required` / `none` / `function`).
`ToolDef` is only the provider-facing schema (name, description, JSON-Schema
`Parameters`); the capability a worker advertises is declared separately in
`core/itfs/worker` as `Tool`.

`Usage` fixes one accounting rule: `InputTokens` is the total prompt size and
already includes cached tokens, with `CacheReadTokens` / `CacheCreationTokens` as
a breakdown — adapters normalize providers that report them separately.

## Streaming

`EventStream` is a push/pull stream: a provider `Push`es typed events and calls
`End(msg)` or `Abort(err)`, while a consumer pulls with `Next`, `Result`, `C`,
or `Drain`. Events are `EventStart`, text/thinking/tool-call start-delta-end
pairs, `EventDone{Message}`, and `EventError`. `NewEventStream` buffers the
channel; `Push` is a no-op once the stream is closed.

## Boundaries

`llm` performs no IO. It has no HTTP client, auth, retries, backoff, rate
limiting or caching — all of that is the adapter's. It does not choose a
provider or model (the reason worker's `ProviderSources` does), does not count
tokens, enforce a context window, compact a transcript, or persist one. `Cost`
is a recorded value; how it is computed is the adapter's, and pricing tables are
passed through `ModelInfo`.

## Place in the ladder

It is an `itfs` package. Almost everything is a value type or interface; the
one concrete piece of plumbing is `EventStream`, an in-memory channel type with
no bus, disk or network access. Importers are `kit/provider` (adapters) and
`workers/reason` / `workers/coding` (callers); nothing under `itfs` imports
upward.

## Files

| File | Responsibility |
|---|---|
| `context.go` | `Context` plus `Clone` and the `Set*` helpers |
| `provider.go` | `LLMProvider`, request/response wrappers, `LLMError` |
| `stream.go` | stream event types and the `EventStream` push/pull primitive |
| `types.go` | `Role`, blocks, `Message`, `ToolDef`, `Usage`, `ModelInfo` |
