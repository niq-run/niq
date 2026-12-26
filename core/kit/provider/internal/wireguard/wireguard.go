// Package wireguard holds the provider-side wire normalization shared by the
// OpenAI / Anthropic / Responses adapters. It is deliberately separate from
// the reason worker's transcript validator:
//
//   - transcript (core/workers/reason/transcript) owns the semantic contract
//     of the conversation history: call/result pairing, adjacency, ordering,
//     orphan results, global call-id ownership. It repairs at the transcript
//     boundaries (Restore, FoldHead, before the worker sends a request).
//   - wireguard owns only what an adapter must guarantee about the wire shape
//     of the messages it hands to a provider (replayable tool-call names and
//     arguments, no empty messages, an empty tool_result carrying placeholder
//     text) plus the response-side assistant-message contract (role, unique
//     non-empty call ids, normalized tool calls). It never reorders, pairs or
//     drops tool calls: if a caller skipped the transcript validator, the wire
//     request may still be rejected, which is the transcript's bug to fix.
package wireguard

import (
	"fmt"
	"strings"

	"github.com/niq-run/niq/core/itfs/llm"
	"github.com/niq-run/niq/core/kit/helper"
)

// hasWireContent reports whether any block carries real data. Empty text,
// empty thinking without signature/metadata, and empty images do not count.
func hasWireContent(blocks []llm.ContentBlock) bool {
	for _, b := range blocks {
		switch b.Type {
		case llm.ContentText:
			if strings.TrimSpace(b.Text) != "" {
				return true
			}
		case llm.ContentThinking:
			if strings.TrimSpace(b.Text) != "" || b.Signature != "" || b.Redacted ||
				b.ReasoningID != "" || b.ReasoningEncryptedContent != "" {
				return true
			}
		case llm.ContentToolCall:
			return true
		case llm.ContentImage:
			if b.Data != "" || b.MIMEType != "" {
				return true
			}
		default:
			return true
		}
	}
	return false
}

// PrepareRequestMessages returns a wire-safe copy of a request's messages for
// adapter serialization. It normalizes tool calls (copy-on-write via helper),
// omits empty messages, and fills an empty tool_result with placeholder text.
// The input slices and blocks are never mutated.
func PrepareRequestMessages(msgs []llm.Message) []llm.Message {
	out := make([]llm.Message, 0, len(msgs))
	for _, m := range msgs {
		if !hasWireContent(m.Content) {
			if m.Role != llm.RoleToolResult {
				continue
			}
			content := append([]llm.ContentBlock(nil), m.Content...)
			content = append(content, llm.ContentBlock{Type: llm.ContentText, Text: "[empty tool result]"})
			m.Content = content
		}
		out = append(out, m)
	}
	return helper.NormalizeToolCallsCopy(out)
}

// NormalizeAssistantMessage enforces the response-side wire contract on a
// finished assistant message from any provider: assistant role and unique
// non-empty tool-call ids. Missing or duplicate ids get deterministic fallback
// ids under fallbackPrefix (a namespace distinct from the worker's call_<seq>
// space, e.g. "niq_fallback_").
//
// It deliberately leaves tool names and argument strings VERBATIM: the worker
// collects them before normalizing the copy it persists, so malformed JSON is
// rejected at execution (an explanatory tool_result) instead of silently
// becoming "{}" and running the tool with empty arguments. Request replay
// normalization happens in PrepareRequestMessages.
func NormalizeAssistantMessage(msg *llm.Message, fallbackPrefix string) {
	msg.Role = llm.RoleAssistant
	if fallbackPrefix == "" {
		fallbackPrefix = "niq_fallback_"
	}
	seen := map[string]bool{}
	n := 0
	for i := range msg.Content {
		b := &msg.Content[i]
		if b.Type != llm.ContentToolCall {
			continue
		}
		id := b.ToolCallID
		if id == "" || seen[id] {
			for {
				n++
				id = fmt.Sprintf("%s%d", fallbackPrefix, n)
				if !seen[id] {
					break
				}
			}
			b.ToolCallID = id
		}
		seen[id] = true
	}
}
