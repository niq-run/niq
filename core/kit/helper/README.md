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

## `eventpattern.go` — event pattern matching and coverage

The matching rules over `core/itfs/event` patterns live here, not in `itfs`:
`itfs` stays value types/interfaces, and `kit` may import it while the reverse
would violate the core layering.

| Function | Rule |
|---|---|
| `PatternMatches(pattern, eventType)` | `"*"`, exact, or `"Prefix.*"` (also matches bare prefix); empty matches nothing |
| `EventPatternMatches(pattern, evt)` | type rule + optional source rule (`Event.WorkerId`) |
| `EventPatternCovers(allow, want)` | language inclusion: every event matched by `want` is matched by `allow`; used to validate `Subscribe ⊆ SubscribeAllow` |
| `PublishPatternMatchesType(p, typ)` | publish grant type rule |
| `PublishPatternBroadcastAllowed(p, typ)` | only an unrestricted target (`"*"`) grant may broadcast |
| `PublishPatternSendAllowed(p, typ, target)` | unrestricted target allows any target; a targeted grant only that worker |
