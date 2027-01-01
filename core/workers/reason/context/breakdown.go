// Context breakdown: what a reasoning round's prompt is made of.
//
// The provider reports one input-token number for the whole request, which
// tells the user how full the window is but not WHY. This file attributes the
// prompt to its parts — the system prompt's base template, the applied programs
// (instructions / playbooks), the tool definitions (by the worker that offers
// them), the capability schemas delivered as messages (split by source:
// preloaded before the first round vs discovered by an agentic worker.discover
// call) and the transcript (conversation, tool calls, tool results, thinking) —
// and ships the result on reason.response's meta.usage.breakdown for the
// webui's context-usage panel.
//
// The message half of the estimate lives in the transcript package
// (transcript.EstimateByKind): messages are the transcript's data, and its
// estimator must stay the one compaction budgets use, or the panel would
// disagree with the worker's own budget math. The system prompt and the tool
// list are assembled by the worker, not the transcript, so their attribution
// stays here.
//
// The split is an ESTIMATE: there is no tokenizer in this process (the worker
// is provider-agnostic), so each part is sized with the same byte-driven
// heuristic the transcript uses. The UI rescales the parts to the provider's
// reported input count, so only their PROPORTIONS need to be right.
package context

import (
	"encoding/json"
	"math"
	"strings"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/itfs/llm"
	"github.com/niq-run/niq/core/itfs/program"
	"github.com/niq-run/niq/core/workers/reason/prompt"
	"github.com/niq-run/niq/core/workers/reason/transcript"
)

// Breakdown keys. These are wire values the webui maps to localized labels;
// renaming one is a protocol change, not a refactor.
const (
	BreakdownSystem              = "system"                // fixed system-prompt template
	BreakdownProgramInstructions = "program.instructions"  // instruction programs folded in
	BreakdownProgramPlaybooks    = "program.playbooks"     // playbook metadata folded in
	BreakdownToolsBuiltin        = "tools.builtin"         // the worker's own sends (message/request/run)
	BreakdownToolsProgram        = "tools.program"         // program worker's tools
	BreakdownToolsMCP            = "tools.mcp"             // MCP / connector tools
	BreakdownToolsWorkers        = "tools.workers"         // other infrastructure workers' tools
	BreakdownToolsOther          = "tools.other"           // tool defs with no matching capability
	BreakdownToolsPreloaded      = "tools.preloaded"       // capability schemas seeded before the first round
	BreakdownToolsDiscovered     = "tools.discovered"      // capability schemas fetched by agentic discover calls
	BreakdownMessagesUser        = "messages.user"         // human / system inputs
	BreakdownMessagesAssistant   = "messages.assistant"    // assistant text
	BreakdownMessagesToolCalls   = "messages.tool_calls"   // assistant tool calls
	BreakdownMessagesToolResults = "messages.tool_results" // tool result messages
	BreakdownMessagesThinking    = "messages.thinking"     // assistant thinking blocks
)

// breakdownOrder is the canonical order sections are emitted in, mirroring the
// prompt's own layout (system prompt → tools → messages). The UI keeps its own
// grouping; this just keeps the wire payload stable between rounds.
var breakdownOrder = []string{
	BreakdownSystem,
	BreakdownProgramInstructions,
	BreakdownProgramPlaybooks,
	BreakdownToolsBuiltin,
	BreakdownToolsProgram,
	BreakdownToolsMCP,
	BreakdownToolsWorkers,
	BreakdownToolsOther,
	BreakdownToolsPreloaded,
	BreakdownToolsDiscovered,
	BreakdownMessagesUser,
	BreakdownMessagesAssistant,
	BreakdownMessagesToolCalls,
	BreakdownMessagesToolResults,
	BreakdownMessagesThinking,
}

// Section is one line of the breakdown: a stable key plus the estimated
// tokens the prompt spends on it. Fields are exported and tagged because the
// section list is part of the persisted worker state (and of the context.status
// reply), not just a transient value.
type Section struct {
	Key    string `json:"key"`
	Tokens int    `json:"tokens"`
}

// Options supplies the immutable state needed to attribute a prompt breakdown.
type Options struct {
	WorkerID        string
	Programs        []program.Program
	IsOwnTool       func(name string) bool
	PreloadMarker   string
	RequestToolName string
}

// Breakdown sizes the parts of a built request.
func Breakdown(c *llm.Context, opts Options) []Section {
	if c == nil {
		return nil
	}
	sections := make(map[string]int)
	add := func(key string, n int) {
		if n > 0 {
			sections[key] += n
		}
	}

	// The system prompt is the template plus two optional program sections. Size
	// the base by rendering it alone, then take each section as the delta its
	// presence adds — that way the three parts always add up to the real prompt.
	data := prompt.DataFor(opts.WorkerID, opts.Programs)
	base := prompt.Render(prompt.Data{WorkerID: data.WorkerID})
	withPlaybooks := prompt.Render(prompt.Data{WorkerID: data.WorkerID, Playbooks: data.Playbooks})
	withInstructions := prompt.Render(prompt.Data{WorkerID: data.WorkerID, Instructions: data.Instructions})
	baseTokens := transcript.EstimateText(base)
	add(BreakdownSystem, baseTokens)
	add(BreakdownProgramPlaybooks, transcript.EstimateText(withPlaybooks)-baseTokens)
	add(BreakdownProgramInstructions, transcript.EstimateText(withInstructions)-baseTokens)

	// Tool definitions, attributed to the worker that offers them.
	for _, def := range c.Tools {
		add(toolSectionKey(def.Name, opts.IsOwnTool), toolDefTokens(def))
	}

	// Transcript messages, split by what they carry. Capability schemas are
	// tool descriptions delivered as messages, so they are attributed to their
	// own sections rather than to the user's input: preloaded ones were seeded
	// before the first round, discovered ones came from a worker.discover call
	// the agent made later.
	discovered := discoverCallIDs(c.Messages, opts.RequestToolName)
	for _, m := range c.Messages {
		switch {
		case isPreloadMessage(m, opts.PreloadMarker):
			add(BreakdownToolsPreloaded, transcript.EstimateMessage(m))
			continue
		case m.Role == llm.RoleToolResult && discovered[m.ToolCallID]:
			add(BreakdownToolsDiscovered, transcript.EstimateMessage(m))
			continue
		}
		for kind, tokens := range transcript.EstimateByKind([]llm.Message{m}) {
			add(messageSectionKey(kind), tokens)
		}
	}

	out := make([]Section, 0, len(sections))
	for _, key := range breakdownOrder {
		if n := sections[key]; n > 0 {
			out = append(out, Section{Key: key, Tokens: n})
		}
	}
	return out
}

// toolDefTokens estimates the tokens a tool definition costs in the request.
// The parameters travel as JSON, so their marshaled size is what counts.
func toolDefTokens(def llm.ToolDef) int {
	n := transcript.EstimateText(def.Name) + transcript.EstimateText(def.Description)
	if len(def.Parameters) > 0 {
		if b, err := json.Marshal(def.Parameters); err == nil {
			n += transcript.EstimateText(string(b))
		}
	}
	return n
}

// toolSectionKey maps a tool definition to the breakdown section it belongs to.
// The tool list is own-only now, so every listed tool is a builtin; unknown
// names fall into "other".
func toolSectionKey(name string, isOwnTool func(string) bool) string {
	if isOwnTool != nil && isOwnTool(name) {
		return BreakdownToolsBuiltin
	}
	return BreakdownToolsOther
}

// isPreloadMessage reports whether a message is a capability schema seeded by
// preload, by reading the marker preloadMessage writes.
func isPreloadMessage(m llm.Message, marker string) bool {
	for _, b := range m.Content {
		if b.Type == llm.ContentText && marker != "" && strings.HasPrefix(b.Text, marker) {
			return true
		}
	}
	return false
}

// discoverCallIDs collects the tool-call ids of agentic worker.discover calls,
// so their results can be attributed to the discovered-schema section. The
// result message itself only carries the generic request tool name; the
// intent lives in the call's arguments.
func discoverCallIDs(msgs []llm.Message, requestToolName string) map[string]bool {
	ids := make(map[string]bool)
	for _, m := range msgs {
		for _, b := range m.Content {
			if b.Type != llm.ContentToolCall || requestToolName == "" || b.ToolName != requestToolName {
				continue
			}
			var args struct {
				Event string `json:"event"`
			}
			if err := json.Unmarshal([]byte(b.ToolArguments), &args); err != nil {
				continue
			}
			if args.Event == string(event.TypeWorkerDiscover) {
				ids[b.ToolCallID] = true
			}
		}
	}
	return ids
}

// messageSectionKey maps a transcript message kind to its breakdown section.
func messageSectionKey(kind transcript.Kind) string {
	switch kind {
	case transcript.KindAssistant:
		return BreakdownMessagesAssistant
	case transcript.KindToolCall:
		return BreakdownMessagesToolCalls
	case transcript.KindToolResult:
		return BreakdownMessagesToolResults
	case transcript.KindThinking:
		return BreakdownMessagesThinking
	default:
		return BreakdownMessagesUser
	}
}

// scaleBreakdown turns the estimated sections into the wire form, rescaled to
// the provider's reported token counts so the parts add up to what the UI's
// headline shows (input + output). The output segment is exact — it is the
// round's reported generated tokens, not an estimate. Returns nil when there is
// nothing to attribute.
func ScaleBreakdown(sections []Section, input, output int) []map[string]any {
	var estimated int
	for _, s := range sections {
		estimated += s.Tokens
	}
	if estimated <= 0 {
		return nil
	}
	scale := 1.0
	if input > 0 {
		scale = float64(input) / float64(estimated)
	}
	tokens := make([]int, len(sections))
	sum, largest := 0, 0
	for i, s := range sections {
		t := int(math.Round(float64(s.Tokens) * scale))
		if t < 1 {
			t = 1
		}
		tokens[i] = t
		sum += t
		if t > tokens[largest] {
			largest = i
		}
	}
	// Absorb rounding drift into the largest section so the parts sum to the
	// reported input count exactly (the UI divides each part by the window).
	// Skipped in the degenerate case where it would erase that section.
	if input > 0 && sum != input {
		if adjusted := tokens[largest] + (input - sum); adjusted >= 1 {
			tokens[largest] = adjusted
		}
	}
	out := make([]map[string]any, 0, len(sections)+1)
	for i, s := range sections {
		if tokens[i] <= 0 {
			continue
		}
		out = append(out, map[string]any{"key": s.Key, "tokens": tokens[i]})
	}
	if output > 0 {
		out = append(out, map[string]any{"key": "output", "tokens": output})
	}
	return out
}
