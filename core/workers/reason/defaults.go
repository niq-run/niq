// The default reason worker's extension toolkit: the generic tools
// (send_message / request) and the context meta op (compress).
// These are deliberately outside core/workers/reason — they are the default worker's
// own choice of tools, not part of the shared reasoning mechanism. They are
// implemented entirely through the mechanism's exported accessors
// (ReplyCompleted / ReplyFailed / CurrentTraceID / Transcript / TryReason /
// Channel), so nothing here reaches into unexported
// state. The
// context.compress handler is this worker's own context
// strategy: it edits the transcript directly and books its own completion.
package reason

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"unicode/utf8"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/itfs/llm"
	"github.com/niq-run/niq/core/itfs/program"
	"github.com/niq-run/niq/core/kit/baseworker"
	"github.com/niq-run/niq/core/workers/reason/transcript"
)

// registerDefaultExtensions registers the toolkit the generic reason worker
// adds on top of the base extensions (provider.switch / provider.list /
// provider.current): send_message, request, context.compress,
// program.query / program.attach / program.detach. A reason-family worker that wants a different toolkit simply
// does not call this. compactDirective is the program-provided summarizer
// override (empty for the built-in fallback); it is owned by this worker, not
// the mechanism, and captured here so the context strategy can resolve it.
// RegisterDefaultExtensions registers the default reason-family toolkit on w:
// message / request / context.compress / program.query / program.attach /
// program.detach. The generic reason worker uses it via NewWorker. compactDirective is the
// summarizer override (empty for the built-in fallback).
func RegisterDefaultExtensions(w *BaseReasonWorker, compactDirective string) {
	registerDefaultExtensions(w, compactDirective)
}

func registerDefaultExtensions(w *BaseReasonWorker, compactDirective string) {
	obj := func(props map[string]any) map[string]any {
		return map[string]any{"type": "object", "properties": props}
	}

	w.Register(baseworker.Extension{
		Event: TypeMessage,
		// Internal: a worker's own addressed-messaging tool is not something
		// peers should be able to call, so it is announced only to itself.
		Internal:    true,
		Response:    baseworker.StringSchema("confirmation: \"message sent to <worker>\"; the target's answer, if any, arrives later as worker.input"),
		Description: "Send a message to a specific worker on the bus — this is how you talk to another reasoning worker, both to start a conversation and to reply to one. The message is delivered in append mode: it does not interrupt the target's in-flight reasoning — it is appended as a supplement and the target schedules a fresh round.",
		Parameters: obj(map[string]any{
			"target": map[string]any{"type": "string", "description": "Target worker ID"},
			"text":   map[string]any{"type": "string", "description": "Message text"},
		}),
	}, func(evt event.Event) {
		tc := baseworker.ParseToolCall(evt)
		handleSendMessage(w, tc.CallID, string(evt.Type), tc.CallerID, tc.TraceID, tc.Args)
	})

	w.Register(baseworker.Extension{
		Event: TypeRequest,
		// Internal: this is the worker's own directed-call escape hatch — peers
		// call it here only indirectly (a peer reason invokes its own request).
		// The actual forwarding is done in handleToolCalls (core/workers/reason): the
		// peer capability event goes out under THIS call's id, so no second
		// placeholder is needed. This handler is defensive only (normally never
		// reached).
		Internal:    true,
		Response:    baseworker.ObjectSchema(map[string]any{"result": map[string]any{"type": "string", "description": "the target capability's reply text — its shape is whatever that capability declares as its response"}}),
		Description: "Invoke a capability on another worker without it being a listed tool. Always pass one flat JSON object with the required fields target, event, and payload: {\"target\": \"<worker id>\", \"event\": \"<capability event>\", \"payload\": {<capability payload>}}. payload must be a JSON object literal — never a JSON-encoded string, array, null, or wrapped under another key such as request/params/arguments. Use {} when the capability takes no payload. The call awaits the worker's request.completed and returns its result. Set async=true for a long-running task: the call is dispatched but not awaited — it is parked immediately (reason: chose async) and you proceed with other work; its result arrives later as a separate message. Set optional timeout_ms to arm this round's tool-call timeout in milliseconds; it is consumed by the reason worker (not sent in payload), the longest timeout_ms across the round's synchronous calls wins, and async=true calls ignore it. Not limited to capabilities discovered by this worker — the target may serve events that were never announced here (e.g. a peer reason worker's worker.readme).",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"target": map[string]any{"type": "string", "description": "Target worker id (for example niq-project or workspace), not an event name."},
				"event":  map[string]any{"type": "string", "description": "Exact capability event type on the target worker (for example bash, read, run, or worker.readme)."},
				"payload": map[string]any{
					"type":        "object",
					"description": "JSON object passed as the target event payload (for example {\"command\": \"pwd\"} for bash). Must be an object literal, never a string, array, or null; do not wrap it under request/params/arguments. Use {} when the capability takes no payload.",
				},
				"async": map[string]any{"type": "boolean", "description": "If true, dispatch the call but do not wait for its result (fire-and-forget) — use it for long-running tasks; the result arrives later as a separate message. Default false: wait for the result."},
				"timeout_ms": map[string]any{
					"type":        "integer",
					"minimum":     1,
					"description": "Optional timeout in milliseconds for this round's pending tool calls. The reason worker arms a timer for it; when a round has several synchronous request calls with timeout_ms, the longest one is used. Consumed locally and never included in payload. Ignored when async=true because async calls are not awaited.",
				},
			},
			"required":             []any{"target", "event", "payload"},
			"additionalProperties": false,
		},
	}, func(evt event.Event) {
		// Defensive: handleToolCalls pre-expands request into a real peer call,
		// so this should not be dispatched. If it somehow is, fail loudly rather
		// than leaving the call unresolved.
		tc := baseworker.ParseToolCall(evt)
		w.ReplyFailed(tc.CallerID, tc.CallID, "request must be dispatched via the forward path", tc.TraceID)
	})

	// No dedicated run tool is registered: the model reaches the program worker's
	// own run event through request (target = the program worker, event = run),
	// so the tool list stays down to message / request.

	w.Register(baseworker.Extension{
		// The event type comes from the mechanism, so the emitter
		// (invokeContextCompress) and this handler cannot drift apart.
		Event:       TypeContextCompress,
		Response:    baseworker.StringSchema("how much was compacted"),
		Description: "Compact your own context history: older messages are replaced by a summary, the most recent messages are kept.",
		Parameters: obj(map[string]any{
			"directive": map[string]any{"type": "string",
				"description": "Optional focus for the summary, e.g. what must be preserved."},
		}),
	}, func(evt event.Event) {
		handleContextOp(w, evt, compactDirective)
	})

	// Program management: query or mutate this worker's instruction/playbook
	// list. Deliberately advertised (not Internal): the list is meant to be
	// edited by other authorized workers (e.g. webui-hiw); bus permissions gate
	// who may send the directed events. These are ordinary meta-extensions (no
	// transcript edit), so handleToolCalls dispatches them normally and the
	// request.completed reply schedules the next round.
	w.Register(baseworker.Extension{
		Event:    TypeProgramQuery,
		Response: baseworker.ArraySchema(baseworker.ObjectSchema(map[string]any{"name": map[string]any{"type": "string"}, "content_type": map[string]any{"type": "string"}, "description": map[string]any{"type": "string"}, "tags": baseworker.ArraySchema(map[string]any{"type": "string"}), "locked": map[string]any{"type": "boolean"}, "path": map[string]any{"type": "string"}})),
		Description: "List this worker's instruction and playbook programs (name, type, description, tags, locked, path). " +
			"Instructions carry their content here; playbooks are references — only metadata is listed, and their content " +
			"is read from the program worker by passing the path to program__read. A program is listed as soon as it is " +
			"mounted, including one whose change has not been rendered into the system prompt yet.",
		Parameters: obj(map[string]any{}),
	}, func(evt event.Event) {
		handleProgramQuery(w, evt)
	})

	w.Register(baseworker.Extension{
		Event:    TypeProgramAttach,
		Response: baseworker.StringSchema("confirmation naming the attached program"),
		Description: "Attach a program to this worker. Instruction: supply content and it is inlined into the " +
			"system prompt — self-contained, nothing to set up elsewhere. Playbook: only name/description/tags are " +
			"kept here (surfaced in the prompt); its content lives in the program worker, so create it there first " +
			"(touch then write) and read it with program__read(\"<name>\"). Attaching a name that is already mounted " +
			"fails — detach it first to replace it. The program is in force immediately (a [system] note carries its " +
			"text into the conversation); the system prompt's program section is only re-rendered at the next context " +
			"compression, because changing it mid-episode would invalidate the provider's prompt cache.",
		Parameters: obj(map[string]any{
			"name": map[string]any{"type": "string", "description": "program name — also its root path"},
			"content_type": map[string]any{"type": "string", "enum": []string{"instruction", "playbook"},
				"description": "instruction is inlined into the prompt; playbook is a metadata reference"},
			"content": map[string]any{"type": "string",
				"description": "instruction text; required for content_type=instruction, ignored for playbook"},
			"description": map[string]any{"type": "string", "description": "human description (playbooks surface this in the prompt)"},
			"tags":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"locked":      map[string]any{"type": "boolean", "description": "if true, the program cannot be detached via this tool"},
		}),
	}, func(evt event.Event) {
		handleProgramAttach(w, evt)
	})

	w.Register(baseworker.Extension{
		Event:       TypeProgramDetach,
		Response:    baseworker.StringSchema("confirmation naming the detached program"),
		Description: "Detach a program from this worker by name. The program itself is not deleted — only this worker's mounting of it. Locked programs cannot be detached. The detach is in force immediately (a [system] note states it); the system prompt's program section follows at the next context compression.",
		Parameters: obj(map[string]any{
			"name": map[string]any{"type": "string", "description": "program name to unmount"},
		}),
	}, func(evt event.Event) {
		handleProgramDetach(w, evt)
	})
}

// The default worker's own LLM-facing tools are TypeMessage / TypeRequest,
// declared with the rest of the package's event types (see reason.go). The
// program worker's run is reached through request, not as its own tool. The
// fleet roster deliberately lives on the directory worker, not here: a reason
// worker must not treat peer reasons' ready events as callable tools, and
// discovery is the directory's service.

// TypeProgramQuery / TypeProgramAttach / TypeProgramDetach are the program
// management extensions: read this worker's instruction/playbook list, mount one
// entry on it, or unmount one. They are advertised (not Internal) so other
// authorized workers (e.g. webui-hiw) can manage them; bus permissions control
// who may address the directed events.
//
// attach/detach are two events rather than one "update" with an op argument:
// the operation IS the event, which is the same shape every other capability
// uses and leaves no discriminated-union argument to misread.
const (
	TypeProgramQuery  event.EventType = "program.query"
	TypeProgramAttach event.EventType = "program.attach"
	TypeProgramDetach event.EventType = "program.detach"
)

// handleSendMessage serves the send_message tool: forwards the text to the
// target worker as a worker.input event and replies with a tool result.
func handleSendMessage(w *BaseReasonWorker, callID, toolName, callerID, traceID string, args map[string]any) {
	target, _ := args["target"].(string)
	text, _ := args["text"].(string)
	if target == "" || text == "" {
		w.ReplyFailed(callerID, callID, "target and text are required", traceID)
		return
	}
	if !w.MayAddress(target) {
		w.ReplyFailed(callerID, callID,
			fmt.Sprintf("%s is outside this worker's collaboration scope", target), traceID)
		return
	}

	msgEvt := event.New(event.TypeWorkerInput, w.ID(), map[string]any{
		// Default to append mode: a cross-worker message supplements the target's
		// ongoing thought and schedules a fresh round without interrupting its
		// in-flight reasoning call. This is deliberate for machine-to-machine
		// chatter — only a human (webui) or an explicit interrupt should yank a
		// worker mid-thought. The target's handlerInput reads input_mode and falls
		// back to interrupt ("default") if absent.
		"text":       text,
		"input_mode": "append",
	})
	msgEvt.TraceID = w.CurrentTraceID()
	_ = w.Channel.Send(context.Background(), msgEvt, target)

	w.ReplyCompleted(callerID, callID, fmt.Sprintf("message sent to %s", target), traceID)
}

// handleContextOp responds to a context.compress request: it is the default
// worker's context strategy. It starts (or joins) the worker's single
// compaction flight (see compaction.go).
//
// Two paths, told apart by the tool-call id in RequestId:
//
//   - The model called the compress tool. The call is already tracked as a
//     normal tool with its placeholder in the transcript, so the handler
//     answers it immediately — "started, you do not need to wait" or "already
//     compacting" — and does not schedule a round. The compaction's completion
//     note is what wakes the worker, so the model never pays a round on a
//     transcript that is about to be replaced.
//   - The mechanism fired the event (hard budget, pre-flight, overflow). There
//     is no tool pair, so the attempt is recorded as a [system] note and the
//     call stays silent: no round is scheduled, which is what makes an auto
//     compaction invisible to the round schedule.
//
// overrideDirective is the program-provided summarizer prompt (empty for the
// built-in fallback); the requester may additionally carry a directive (compress
// focus) in the payload, which is appended to the resolved compaction directive.
// The requester also names the reason it fired (payload "reason"); a missing
// reason on the auto path defaults to the budget threshold.
func handleContextOp(w *BaseReasonWorker, evt event.Event, overrideDirective string) {
	traceID := evt.TraceID

	directive := overrideDirective
	if directive == "" {
		directive = FallbackCompactDirective
	}
	if extra, _ := evt.Payload["directive"].(string); extra != "" {
		directive = directive + "\nCaller focus: " + extra
	}
	// The mounted programs live in the system prompt, out of band; the hint keeps
	// the summary from holding a second (stale) copy of them while still preserving
	// a change that has not reached the prompt yet.
	directive = directive + programDigestHint
	// The mounted workspaces are rendered at the transcript head after a real
	// fold; keep the digest from copying them (same rationale as programs).
	if len(w.workspaces.Applied) > 0 || len(w.workspaces.Delta) > 0 {
		directive = directive + workspaceDigestHint
	}

	reason := ReasonBudget
	if r, _ := evt.Payload["reason"].(string); r != "" {
		reason = compactionReason(r)
	}
	callID := evt.RequestId
	if reason == ReasonManual {
		// A human-triggered compress arrives through the API with a request id,
		// but there is no model tool call to pair or acknowledge. Treat it on
		// the plain trigger path and publish the outcome as an observation.
		callID = ""
	} else if callID != "" {
		reason = ReasonModel
	}

	req := compactionRequest{reason: reason, directive: directive, traceID: traceID, callID: callID}
	started, refused := w.beginCompactionLocked(req)

	if callID != "" {
		switch {
		case started:
			w.ackCompactionLocked(callID, compactionStartedAck, traceID)
		case refused:
			w.ackCompactionLocked(callID, compactionUnavailableAck, traceID)
			// The model asked and must see the refusal; the ack alone would sit
			// unread until some other event. A round here is bounded: the model
			// gets the explicit "unavailable" answer, and an over-length context
			// ends in the fatal below.
			w.enqueue()
		default:
			w.ackCompactionLocked(callID, compactionAlreadyAck, traceID)
		}
		return
	}

	// Auto path: no tool pair. Record the attempt so the transcript explains the
	// pause, and stay silent about scheduling — the completion wakes the worker.
	if started {
		w.transcript.Apply(transcript.InputPatch{Messages: []llm.Message{systemMessage(compactionStartedNote)}})
		log.Printf("[reason %s] context compaction started (reason=%s)", w.ID(), reason)
		return
	}
	if refused {
		// Compaction is backing off after repeated failures. A request that was
		// never sent has no other exit, so report it instead of leaving the round
		// silently parked.
		if reason == ReasonPreflight || reason == ReasonOverflow {
			w.broadcastFatal(traceID, compactionFatalNote(
				w.contextWindow, w.transcript.EstimatedTokens(), w.tailTokens))
		}
		return
	}
	w.transcript.Apply(transcript.InputPatch{Messages: []llm.Message{systemMessage(compactionJoinedNote)}})
	log.Printf("[reason %s] context compaction joined (reason=%s)", w.ID(), reason)
}

// systemMessage wraps a note as a user-role transcript message: it must read as
// system-provided context to the model without violating any pairing invariant.
func systemMessage(text string) llm.Message {
	return llm.Message{Role: llm.RoleUser,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: text}}}
}

// handleProgramQuery serves the program.query tool: it returns the programs
// this worker is holding — the applied set plus the pending ledger, i.e. what is
// in force right now — as a request.completed whose "result" is the JSON-encoded
// list. Only the applied set renders into the system prompt (buildInstruction);
// a program whose change is still pending is already in force through the
// [system] note that recorded it, and reaches the prompt at the next reset
// boundary.
//
// Extension handlers are invoked from process(), which holds w.mu for the
// whole dispatch — use the *Locked accessors and never take w.mu here
// (sync.Mutex is not reentrant; locking would self-deadlock the event loop).
func handleProgramQuery(w *BaseReasonWorker, evt event.Event) {
	tc := baseworker.ParseToolCall(evt)
	// Read-only query: its result is transient, not durable history. The program
	// list travels as structured JSON, not a pre-encoded string.
	w.ReplyCompleted(tc.CallerID, tc.CallID, w.ProgramsLocked(), tc.TraceID)
}

// handleProgramAttach serves program.attach: mount one program on this worker.
// It errors if the name is already held — attach is purely additive, detach
// first to replace it.
//
// The declaration is the source of truth: the mutation is written to
// params.programs first and only then applied to the in-memory ledger, so a
// failed config write changes nothing. The prompt itself still lags (see
// core/workers/reason/programs_ledger.go): the applied set renders the system
// prompt, and re-rendering it immediately would invalidate the provider's
// cached prefix, so the change is carried in the conversation as a [system]
// note and reaches the prompt at the next reset boundary.
//
// The two kinds are deliberately asymmetric: an instruction is self-contained
// (its content is supplied here and belongs on this worker), while a playbook is
// only a reference — name/description/tags live here, and its content stays in
// the program worker to be read on demand. See buildInstruction.
//
// Runs inside process() with w.mu held (see handleProgramQuery).
func handleProgramAttach(w *BaseReasonWorker, evt event.Event) {
	tc := baseworker.ParseToolCall(evt)
	p, err := programFromArgs(tc.Args)
	if err != nil {
		w.ReplyFailed(tc.CallerID, tc.CallID, err.Error(), tc.TraceID)
		return
	}
	probe := w.programs.copy()
	op, err := probe.Attach(p)
	if err != nil {
		w.ReplyFailed(tc.CallerID, tc.CallID, err.Error(), tc.TraceID)
		return
	}
	if err := w.persistProgramsLocked(probe.Effective()); err != nil {
		w.ReplyFailed(tc.CallerID, tc.CallID, "persist programs: "+err.Error(), tc.TraceID)
		return
	}
	w.programs = *probe
	noteProgramOp(w, op)
	w.ReplyCompleted(tc.CallerID, tc.CallID, "attached program "+p.Name, tc.TraceID)
}

// handleProgramDetach serves program.detach: unmount one program by name. It
// errors if the program is absent or Locked. The program's content is never
// touched — detaching only removes this worker's mounting of it.
//
// Like attach, the declaration is written first and the ledger follows only on
// success; the system prompt stops carrying the program at the next boundary.
//
// Runs inside process() with w.mu held (see handleProgramQuery).
func handleProgramDetach(w *BaseReasonWorker, evt event.Event) {
	tc := baseworker.ParseToolCall(evt)
	name, _ := tc.Args["name"].(string)
	if name == "" {
		w.ReplyFailed(tc.CallerID, tc.CallID, "name is required", tc.TraceID)
		return
	}
	probe := w.programs.copy()
	op, err := probe.Detach(name)
	if err != nil {
		w.ReplyFailed(tc.CallerID, tc.CallID, err.Error(), tc.TraceID)
		return
	}
	if err := w.persistProgramsLocked(probe.Effective()); err != nil {
		w.ReplyFailed(tc.CallerID, tc.CallID, "persist programs: "+err.Error(), tc.TraceID)
		return
	}
	w.programs = *probe
	noteProgramOp(w, op)
	w.ReplyCompleted(tc.CallerID, tc.CallID, "detached program "+name, tc.TraceID)
}

// persistProgramsLocked writes the intended program set into the declaration.
// A host without a declaration store (tests, embedded use) keeps the change in
// memory only: ErrConfigUnavailable is not an error here. Expects w.mu held.
func (w *BaseReasonWorker) persistProgramsLocked(list []program.Program) error {
	err := w.PatchConfig(map[string]any{"programs": programsParam(list)})
	if errors.Is(err, baseworker.ErrConfigUnavailable) {
		return nil
	}
	return err
}

// programsParam renders a program set in the declaration's params shape — the
// same shape ParsePrograms reads, so a runtime attach survives a restart
// without a second representation. An empty set is an explicit [] (not null),
// which ParsePrograms reads as "no programs" rather than "use the default".
func programsParam(list []program.Program) []any {
	out := make([]any, 0, len(list))
	for _, p := range list {
		m := map[string]any{
			"name":         p.Name,
			"content_type": string(p.ContentType),
		}
		if p.Description != "" {
			m["description"] = p.Description
		}
		if len(p.Tags) > 0 {
			m["tags"] = append([]string(nil), p.Tags...)
		}
		if p.Locked {
			m["locked"] = true
		}
		path := p.Path
		if path == "" {
			path = p.Name
		}
		m["path"] = path
		if p.EntryContent.FormType == program.FormTypeScript {
			m["form_type"] = string(program.FormTypeScript)
		}
		if p.EntryContent.Content != "" {
			m["content"] = p.EntryContent.Content
		}
		out = append(out, m)
	}
	return out
}

// programNoteMaxBytes bounds the instruction text carried in a note. A very
// large instruction is handed over as a pointer instead of a truncated rule:
// cutting a constraint off mid-sentence is worse than telling the model where
// the authoritative copy is. (The transcript's own payload cap would truncate
// it anyway, silently.)
const programNoteMaxBytes = 8 * 1024

// noteProgramOp records a program operation in the conversation. The system
// prompt renders only the applied set, so while a prompt has already gone out,
// a change waits for the next reset boundary — the note is what keeps it in
// force in the meantime. A worker that has never sent a request folds the
// change into the prompt directly (see prepareReasoning), so a note there would
// only duplicate it.
func noteProgramOp(w *BaseReasonWorker, op ProgramOp) {
	if !w.PromptSentLocked() {
		return
	}
	w.Transcript().Apply(transcript.InputPatch{Messages: []llm.Message{{
		Role:    llm.RoleUser,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: programOpNote(op)}},
	}}})
}

// programOpNote renders one ledger entry as the [system] note the model reads.
// It is derived from the same ProgramOp the ledger stores, so the account and
// the transcript cannot disagree.
func programOpNote(op ProgramOp) string {
	switch op.Kind {
	case ProgramOpAttach:
		if op.Program == nil {
			return fmt.Sprintf("[system] Program %q was attached.", op.Name)
		}
		p := *op.Program
		if p.ContentType == program.ContentTypeInstruction {
			content := p.EntryContent.Content
			if len(content) > programNoteMaxBytes {
				cut := programNoteMaxBytes
				for cut > 0 && !utf8.RuneStart(content[cut]) {
					cut-- // never split a multi-byte character
				}
				content = content[:cut] +
					"\n...[instruction truncated here; read the full text with program__read(" + fmt.Sprintf("%q", programPath(p)) + ")]"
			}
			return fmt.Sprintf("[system] A new instruction program %q is now in force and stays so until it is detached. Its text:\n%s",
				p.Name, content)
		}
		description := p.Description
		if description == "" {
			description = "(no description)"
		}
		fields := []string{"path: " + programPath(p)}
		if tags := strings.Join(p.Tags, ", "); tags != "" {
			fields = append(fields, "tags: "+tags)
		}
		return fmt.Sprintf("[system] A new playbook program %q is now available to you: %s [%s]. Read it with program__read(%q) when the situation fits.",
			p.Name, description, strings.Join(fields, ", "), programPath(p))
	case ProgramOpDetach:
		if op.ContentType == program.ContentTypeInstruction {
			return fmt.Sprintf("[system] Instruction program %q has been detached: its rules are no longer in force — disregard them from now on.", op.Name)
		}
		return fmt.Sprintf("[system] Playbook program %q has been detached; do not consult it any more.", op.Name)
	}
	return fmt.Sprintf("[system] Program %q changed.", op.Name)
}

// programPath is the address program.query hands out and program__read takes: a
// program's Path, falling back to its name (the two are the same by convention).
func programPath(p program.Program) string {
	if p.Path != "" {
		return p.Path
	}
	return p.Name
}

// programFromArgs builds a program.Program from a tool-call argument map. The
// convention mirrors program.Meta / ProgramContent: name and content_type are
// required; content_type=instruction requires content (it is inlined into the
// prompt), while playbook is a metadata reference whose content lives in the
// program worker — nothing is stored for it here.
//
// Every program gets Path == its name, so program.query can hand the caller a
// path to feed to the program worker's load tool.
func programFromArgs(args map[string]any) (program.Program, error) {
	name, _ := args["name"].(string)
	if name == "" {
		return program.Program{}, fmt.Errorf("name is required")
	}
	ct, _ := args["content_type"].(string)
	if ct != "instruction" && ct != "playbook" {
		return program.Program{}, fmt.Errorf("content_type must be 'instruction' or 'playbook'")
	}
	content, _ := args["content"].(string)
	if ct == "instruction" && content == "" {
		return program.Program{}, fmt.Errorf("content is required for content_type=instruction")
	}
	if ct == "playbook" {
		// A playbook is only a reference; its content stays in the program
		// worker and is loaded on demand.
		content = ""
	}
	desc, _ := args["description"].(string)
	locked, _ := args["locked"].(bool)
	return program.Program{
		Meta: program.Meta{
			Name:        name,
			ContentType: program.ContentType(ct),
			Description: desc,
			Tags:        toStringSlice(args["tags"]),
			Locked:      locked,
		},
		Path: name,
		EntryContent: program.ProgramContent{
			Name:     name,
			FormType: program.FormTypePrompt,
			Path:     name,
			Content:  content,
		},
	}, nil
}

// toStringSlice coerces a JSON-decoded []any into []string, dropping non-string
// entries. A nil/absent value yields nil.
func toStringSlice(v any) []string {
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, x := range arr {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}
