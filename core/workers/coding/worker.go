// Package coding provides the coding reason worker — a reason-family worker
// that runs PARALLEL to the generic reason worker (same shared mechanism
// core/workers/reason, its own composition), tuned for coding work.
//
// The tool surface and every mechanism are the reason worker's: message /
// request / run, the same dispatch, budget, prompt and lifecycle. Coding adds
// only policy:
//
//   - compaction keeps a coding working set (the files already edited) in the
//     carried digest;
//   - a bound workspace worker's tool guide and the project's AGENT.md are
//     seeded as transcript messages, so a task worker does not spend its first
//     rounds discovering what it was given.
//
// Everything else is inherited from reason.BaseReasonWorker.
package coding

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/llm"
	"github.com/niq-run/niq/core/itfs/program"
	"github.com/niq-run/niq/core/workers/reason"
	"github.com/niq-run/niq/core/workers/reason/transcript"
)

// Config holds the configuration for a coding reason worker.
type Config struct {
	ID              string
	EventConverters []reason.EventConverter
	Provider        llm.LLMProvider
	ProviderSources reason.ProviderSources
	ProviderName    string
	ProviderModel   string
	Programs        []program.Program
	Bus             corebus.WorkerSideChannel
	ReasoningEffort *string

	OnDurableChange func()
	// OnActive is the cheap last-active persistence hook (see
	// reason.Config.OnActive). Forwarded unchanged.
	OnActive func(time.Time)

	Transcript transcript.Transcript

	BudgetSoft       float64
	BudgetHard       float64
	TailTokens       int
	CompactDirective string

	MaxPayloadBytes int
	SeedMessages    []llm.Message

	// Whoami / Focus seed worker.readme ("who I am" / "what I am working on").
	// Runtime updates live in the worker's snapshot and override these on
	// restore.
	Whoami string
	Focus  string

	// PatchConfig writes a partial edit to this worker's own declaration. The
	// assembly injects it; nil means no declaration store.
	PatchConfig func(map[string]any) error

	// WorkspaceWorkerID, when set, is the workspace worker this coding worker is
	// bound to. Its guide and schema are seeded into the transcript.
	WorkspaceWorkerID string
	// WorkspaceCwd is the project directory the coding worker works in.
	// AGENT.md (or AGENTS.md) is read from it and seeded as a transcript
	// message.
	WorkspaceCwd string
	// WorkspaceGuide is the bound workspace worker's readme, seeded so the worker
	// knows the tool surface without spending a discovery round. The assembly reads
	// it from the workspace worker and passes it in; empty seeds nothing beyond
	// the binding header.
	WorkspaceGuide string
	// WorkspaceSchema is the bound workspace worker's capability schema
	// (workspace.SchemaDump()), seeded next to the guide.
	WorkspaceSchema []map[string]any

	// Collaborators is the reason-worker collaboration whitelist: nil (default)
	// means every reason peer is visible, a non-nil slice is an allowlist (empty
	// = none). See reason.Config.Collaborators.
	Collaborators []string

	// TimerWorkerID / ProgramWorkerID are the configured targets of the timer
	// and run conventions (see reason.Config).
	TimerWorkerID   string
	ProgramWorkerID string
}

// Worker is the coding reason worker: it embeds the shared reasoning mechanism.
type Worker struct {
	*reason.BaseReasonWorker
}

// NewWorker assembles a coding reason worker.
func NewWorker(cfg Config) *Worker {
	compactDirective := compactionDirective(cfg.CompactDirective)

	base := reason.NewBaseReasonWorker(reason.Config{
		ID:               cfg.ID,
		Bus:              cfg.Bus,
		Provider:         cfg.Provider,
		ProviderSources:  cfg.ProviderSources,
		ProviderName:     cfg.ProviderName,
		ProviderModel:    cfg.ProviderModel,
		Programs:         cfg.Programs,
		EventConverters:  cfg.EventConverters,
		Transcript:       cfg.Transcript,
		ReasoningEffort:  cfg.ReasoningEffort,
		OnDurableChange:  cfg.OnDurableChange,
		OnActive:         cfg.OnActive,
		BudgetSoft:       cfg.BudgetSoft,
		BudgetHard:       cfg.BudgetHard,
		TailTokens:       cfg.TailTokens,
		MaxPayloadBytes:  cfg.MaxPayloadBytes,
		SeedMessages:     seedMessages(cfg),
		Whoami:           cfg.Whoami,
		Focus:            cfg.Focus,
		AllowLabelUpdate: true, // coding display names track the task
		PatchConfig:      cfg.PatchConfig,
		Collaborators:    cfg.Collaborators,
		TimerWorkerID:    cfg.TimerWorkerID,
		ProgramWorkerID:  cfg.ProgramWorkerID,
		ToolListBuilder:  reason.DefaultToolListBuilder,
		// Announce as "coding" (not the default "reason") so peers, the
		// directory and the control plane see the accurate type.
		WorkerType: "coding",
	})

	// Reuse the default reason-family toolkit (message / request /
	// context.compress / program.*) — coding shares the baseline.
	reason.RegisterDefaultExtensions(base, compactDirective)

	return &Worker{BaseReasonWorker: base}
}

// agentFileMaxRunes caps the project instructions seeded from AGENT.md. A
// pathological file must not fill the context on the first round.
const agentFileMaxRunes = 32_000

// seedMessages builds the coding-specific transcript prefix: the bound
// workspace's tool guide, then the project's AGENT.md. Both are messages, not
// system prompt: they are working material, compactable, and the model can
// re-read the files if they age out.
func seedMessages(cfg Config) []llm.Message {
	var out []llm.Message
	if id := strings.TrimSpace(cfg.WorkspaceWorkerID); id != "" {
		var b strings.Builder
		b.WriteString("[bound workspace: ")
		b.WriteString(id)
		b.WriteString("]\n")
		if cwd := strings.TrimSpace(cfg.WorkspaceCwd); cwd != "" {
			b.WriteString("Work in ")
			b.WriteString(cwd)
			b.WriteString("; use this worker for every file and shell action.\n\n")
		} else {
			b.WriteString("Use this worker for every file and shell action.\n\n")
		}
		b.WriteString(cfg.WorkspaceGuide)
		out = append(out, userMessage(b.String()))

		if len(cfg.WorkspaceSchema) > 0 {
			if schema, err := json.MarshalIndent(cfg.WorkspaceSchema, "", "  "); err == nil {
				out = append(out, userMessage(
					"[bound workspace capability schemas: "+id+"]\n\n```json\n"+string(schema)+"\n```"))
			}
		}
	}
	if cwd := strings.TrimSpace(cfg.WorkspaceCwd); cwd != "" {
		if text, ok := readAgentFile(cwd); ok {
			out = append(out, userMessage(text))
		}
	}
	return append(out, cfg.SeedMessages...)
}

func userMessage(text string) llm.Message {
	return llm.Message{
		Role:    llm.RoleUser,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: text}},
	}
}

// readAgentFile reads the project's agent instructions: AGENT.md first, then
// the common AGENTS.md spelling. A missing or empty file is not an error.
func readAgentFile(dir string) (string, bool) {
	for _, name := range []string{"AGENT.md", "AGENTS.md"} {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		text := strings.TrimSpace(string(raw))
		if text == "" {
			return "", false
		}
		runes := []rune(text)
		if len(runes) > agentFileMaxRunes {
			text = string(runes[:agentFileMaxRunes]) + "\n\n[truncated: " + name + " exceeds the seed cap]"
		}
		return "[project instructions: " + name + "]\n\n" + text, true
	}
	return "", false
}

// compactionDirective resolves the summarizer prompt and appends the coding
// working-set addendum. The addendum is appended AFTER the caller's override,
// so a custom compact_directive cannot silently drop it.
func compactionDirective(override string) string {
	if override == "" {
		override = reason.FallbackCompactDirective
	}
	return override + compactionAddendum
}

// compactionAddendum is appended to the summarizer directive so a compacted
// coding transcript keeps its working set.
const compactionAddendum = `

This is a CODING session. In the digest, always preserve:
- the exact list of files already created or edited (absolute paths), with a one-line note of what changed in each;
- the current task state and the next concrete step;
- any failed commands/tests and why, so they are not retried blindly.`
