# helper — small shared helpers

`helper` is the `core/kit/` part for tiny, dependency-free functions that more
than one part or worker needs. It has no identity, no IO, and no state; it
exists so the same rule is not written twice in different layers.

## `toolcall.go` — replayable tool calls

A tool call is replayed to the provider as part of the assistant history, so an
unusable name or argument value poisons every later request once the transcript
has persisted it: strict OpenAI-compatible backends answer the replayed history
with a 400, and Anthropic rejects a `tool_use` with no name or a non-object
`input`. These helpers are the one definition of "replayable", used by the
reason worker and by every provider adapter.

| Function | Rule |
|---|---|
| `NormalizeToolName` | empty/whitespace → `InvalidToolName` (`invalid_tool_call`) |
| `NormalizeToolArguments` | valid JSON **object** kept verbatim; empty, malformed, or non-object → `{}` |
| `ParseToolArguments` | empty → empty map; malformed/non-object → error (so the call fails instead of running with silently empty args) |
| `NormalizeToolCalls` | repairs one message in place (fresh model output, before it enters the transcript) |
| `NormalizeToolCallsCopy` | repairs a message list copy-on-write (restored state / send-time snapshot sharing slices with the live transcript) |

A valid object is never rewritten, so a warm prompt prefix stays byte-identical.
Malformed text is not wrapped in a JSON string: a string is still the wrong type
for a tool input, which would trade one 400 for another. The reason worker
reports the parse failure through the call's `tool_result` instead.
