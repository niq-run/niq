// Package helper holds the small, dependency-free helpers shared across
// core/kit parts and the workers built on them.
package helper

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/niq-run/niq/core/itfs/llm"
)

// Tool calls are replayed to the provider as part of the assistant history, so
// an unusable name or argument value is not just a bad round: once the
// transcript has persisted it, every later request built from that history is
// rejected (strict OpenAI-compatible backends answer with a 400, and Anthropic
// rejects a tool_use without a name or with a non-object input). These helpers
// are the one definition of a replayable tool call, shared by the reason
// worker (transcript ingress and send-time snapshot) and the provider adapters
// (wire format).

// InvalidToolName is the wire-safe placeholder for a tool call whose name the
// model omitted. Providers require a non-empty function name on a replayed
// assistant tool call; the reason worker's dispatcher treats this name as
// unusable and fails the call with an explanatory tool_result, so it is never
// confused with a real tool.
const InvalidToolName = "invalid_tool_call"

// NormalizeToolName returns name unchanged when it carries a non-space value,
// and InvalidToolName otherwise. Only emptiness is repaired: an unknown but
// non-empty name is a real capability-resolution miss handled by the
// dispatcher, not a wire-format problem.
func NormalizeToolName(name string) string {
	if strings.TrimSpace(name) == "" {
		return InvalidToolName
	}
	return name
}

// NormalizeToolArguments returns args unchanged when it is a valid JSON object,
// and "{}" otherwise. An empty string is "no arguments", so it also becomes
// "{}" — the empty string is not valid JSON and is rejected when replayed by
// strict providers.
//
// It deliberately does not return a JSON-encoded string of the malformed text:
// a string is still the wrong type for a tool input (Anthropic requires an
// object; OpenAI's function schema expects an object), so it would merely trade
// one 400 for another. The reason worker reports the parse failure through the
// call's tool_result instead.
func NormalizeToolArguments(args string) string {
	if !isToolArgumentsObject(strings.TrimSpace(args)) {
		return "{}"
	}
	return args
}

// ParseToolArguments decodes a tool call's arguments into the map an invocation
// carries. Empty args mean "no arguments" and decode to an empty map. Anything
// else that is not a JSON object is an error, so the caller can fail the call
// instead of dispatching a tool with silently empty arguments.
func ParseToolArguments(args string) (map[string]any, error) {
	args = strings.TrimSpace(args)
	if args == "" {
		return map[string]any{}, nil
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(args), &out); err != nil {
		return nil, err
	}
	if out == nil {
		return nil, errors.New("arguments must be a JSON object")
	}
	return out, nil
}

// NormalizeToolCalls repairs a message's tool calls in place: a missing name
// and malformed/non-object argument JSON. It runs on freshly produced model
// output before it enters the transcript.
func NormalizeToolCalls(msg llm.Message) {
	for i := range msg.Content {
		if msg.Content[i].Type != llm.ContentToolCall {
			continue
		}
		msg.Content[i].ToolName = NormalizeToolName(msg.Content[i].ToolName)
		msg.Content[i].ToolArguments = NormalizeToolArguments(msg.Content[i].ToolArguments)
	}
}

// NormalizeToolCallsCopy repairs tool calls in a message list that may share
// content slices with a live transcript (a send-time snapshot, or restored
// state). The repair is copy-on-write: only a message that actually needs a
// fix gets a new Content slice, so an already-valid prefix stays byte-identical
// and the source transcript is never mutated.
func NormalizeToolCallsCopy(msgs []llm.Message) []llm.Message {
	for i := range msgs {
		copied := false
		for j := range msgs[i].Content {
			block := &msgs[i].Content[j]
			if block.Type != llm.ContentToolCall {
				continue
			}
			name := NormalizeToolName(block.ToolName)
			args := NormalizeToolArguments(block.ToolArguments)
			if name == block.ToolName && args == block.ToolArguments {
				continue
			}
			if !copied {
				msgs[i].Content = append([]llm.ContentBlock(nil), msgs[i].Content...)
				copied = true
				block = &msgs[i].Content[j]
			}
			block.ToolName = name
			block.ToolArguments = args
		}
	}
	return msgs
}

// isToolArgumentsObject reports whether args is a valid JSON object. The fast
// leading-byte check keeps scalars and arrays out before paying for the
// unmarshal; null parses without an error but leaves the map nil, so it is
// rejected explicitly.
func isToolArgumentsObject(args string) bool {
	if args == "" || args[0] != '{' {
		return false
	}
	var out map[string]json.RawMessage
	return json.Unmarshal([]byte(args), &out) == nil && out != nil
}
