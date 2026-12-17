package coding

import (
	"context"
	"strings"
	"testing"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/itfs/llm"
	"github.com/niq-run/niq/core/workers/reason"
)

// stubChannel is a minimal WorkerSideChannel so the worker can be constructed
// without a real bus.
type stubChannel struct{}

func (stubChannel) ID() string                                         { return "stub" }
func (stubChannel) Send(context.Context, event.Event, ...string) error { return nil }
func (stubChannel) Broadcast(context.Context, event.Event) error       { return nil }
func (stubChannel) Receive(context.Context) (<-chan event.Event, error) {
	ch := make(chan event.Event)
	close(ch)
	return ch, nil
}
func (stubChannel) Close() error { return nil }

// recordingChannel captures sends so a test can inspect replies.
type recordingChannel struct {
	sent []event.Event
}

func (c *recordingChannel) ID() string { return "rec" }
func (c *recordingChannel) Send(_ context.Context, evt event.Event, _ ...string) error {
	c.sent = append(c.sent, evt)
	return nil
}
func (c *recordingChannel) Broadcast(context.Context, event.Event) error        { return nil }
func (c *recordingChannel) Receive(context.Context) (<-chan event.Event, error) { return nil, nil }
func (c *recordingChannel) Close() error                                        { return nil }

func toolNames(w *Worker) map[string]bool {
	names := map[string]bool{}
	for _, d := range w.LLMToolDefs() {
		names[d.Name] = true
	}
	return names
}

func transcriptText(w *Worker) string {
	var b strings.Builder
	for _, m := range w.Transcript().Render() {
		for _, c := range m.Content {
			if c.Type == llm.ContentText {
				b.WriteString(c.Text)
				b.WriteString("\n")
			}
		}
	}
	return b.String()
}

// TestToolSurfaceMatchesReason pins the alignment: coding exposes exactly the
// reason worker's default whitelist (message / request). The program worker's
// run is reached through request, not as a listed tool.
// TestWorkspaceExtensionsRegistered verifies coding exposes the workspace
// data-plane attach/detach events to peers/control plane, while keeping them out
// of the model's own tool list.
func TestWorkspaceExtensionsRegistered(t *testing.T) {
	w := NewWorker(Config{ID: "coder", Bus: stubChannel{}})
	have := map[string]bool{}
	for _, e := range w.Extensions() {
		have[string(e.Event)] = true
	}
	for _, want := range []string{string(reason.TypeWorkspaceAttach), string(reason.TypeWorkspaceDetach)} {
		if !have[want] {
			t.Errorf("workspace capability %q must be registered (got %v)", want, have)
		}
	}
	names := toolNames(w)
	for _, unwanted := range []string{"workspace_attach", "workspace_detach"} {
		if names[unwanted] {
			t.Errorf("workspace meta event %q must not be a model tool (got %v)", unwanted, names)
		}
	}
}

// TestMultipleWorkspaceGuideSeed verifies the multi-workspace config seeds every
// workspace guide at the transcript head in order.
func TestMultipleWorkspaceGuideSeed(t *testing.T) {
	w := NewWorker(Config{
		ID:  "coder",
		Bus: stubChannel{},
		WorkspaceGuides: []reason.WorkspaceGuideSeed{
			{WorkerID: "ws-a"},
			{WorkerID: "ws-b"},
		},
	})
	got := transcriptText(w)
	if !strings.Contains(got, "[bound workspace: ws-a]") || !strings.Contains(got, "[bound workspace: ws-b]") {
		t.Fatalf("multi-workspace seeds missing:\n%s", got)
	}
	if strings.Index(got, "ws-a") > strings.Index(got, "ws-b") {
		t.Fatalf("workspace guides out of order:\n%s", got)
	}
}

func TestToolSurfaceMatchesReason(t *testing.T) {
	w := NewWorker(Config{ID: "coder", Bus: stubChannel{}})
	names := toolNames(w)

	for _, want := range []string{"message", "request"} {
		if !names[want] {
			t.Errorf("coding tool list missing %q (got %v)", want, names)
		}
	}
	for _, unwanted := range []string{"run", "context_compress", "program_query", "program_attach", "program_detach", "directory__search", "workspace__bash"} {
		if names[unwanted] {
			t.Errorf("coding tool list must not include %q (got %v)", unwanted, names)
		}
	}
	if len(names) != 2 {
		t.Errorf("coding should expose exactly message/request, got %v", names)
	}
}

// TestProviderToolsRegisteredButHidden verifies the model-management tools are
// still registered (peers / the control plane can switch this worker's model)
// while being hidden from the agent's own LLM tool list.
func TestProviderToolsRegisteredButHidden(t *testing.T) {
	w := NewWorker(Config{ID: "coder", Bus: stubChannel{}})

	have := map[string]bool{}
	for _, e := range w.Extensions() {
		have[string(e.Event)] = true
	}
	for _, want := range []string{"provider.switch", "provider.list", "provider.current"} {
		if !have[want] {
			t.Errorf("provider tool %q must stay registered (got %v)", want, have)
		}
	}

	names := toolNames(w)
	for _, unwanted := range []string{"provider_switch", "provider_list", "provider_current"} {
		if names[unwanted] {
			t.Errorf("provider tool %q must not be in the LLM tool list (got %v)", unwanted, names)
		}
	}
}

// TestCompactionAddendumSurvivesCustomDirective verifies the coding working-set
// addendum is appended after the caller's override, not only to the fallback.
func TestCompactionAddendumSurvivesCustomDirective(t *testing.T) {
	custom := compactionDirective("summarize briefly")
	if !strings.HasPrefix(custom, "summarize briefly") {
		t.Fatalf("custom directive lost: %q", custom)
	}
	if !strings.Contains(custom, "CODING session") {
		t.Fatalf("coding addendum must follow a custom directive: %q", custom)
	}

	fallback := compactionDirective("")
	if !strings.Contains(fallback, "Summarize the following") {
		t.Fatalf("fallback directive missing: %q", fallback)
	}
	if !strings.Contains(fallback, "CODING session") {
		t.Fatalf("coding addendum must follow the fallback: %q", fallback)
	}
}

// TestWorkspaceGuideSeed verifies the bound-workspace seed becomes a transcript
// message (binding header + working dir), not a system-prompt program. No file
// content is read here: AGENT.md is the workspace worker's job.
func TestWorkspaceGuideSeed(t *testing.T) {
	w := NewWorker(Config{
		ID:              "coder",
		Bus:             stubChannel{},
		PreloadTargets:  []string{"ws"},
		WorkspaceGuides: []reason.WorkspaceGuideSeed{{WorkerID: "ws"}},
	})

	got := transcriptText(w)
	for _, want := range []string{
		"[bound workspace: ws]",
		"mount.list",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("transcript seed missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Work in ") {
		t.Errorf("workspace guide must not carry a cwd:\n%s", got)
	}

	// Seeds are messages, not system-prompt programs.
	for _, p := range w.ProgramsLocked() {
		if strings.Contains(p.EntryContent.Content, "bound workspace") {
			t.Fatal("workspace seed must not be a system-prompt program")
		}
	}
}

// TestNoSeedsWithoutWorkspace verifies an unbound coding worker starts with an
// empty transcript (the spawner's brief is added by the assembly).
func TestNoSeedsWithoutWorkspace(t *testing.T) {
	w := NewWorker(Config{ID: "coder", Bus: stubChannel{}})
	if got := transcriptText(w); got != "" {
		t.Fatalf("unbound coding worker should have no seed messages, got %q", got)
	}
}

// TestLabelUpdateEnabledWithoutDeclarationStore verifies coding turns the label
// field on: with no patcher injected the update still succeeds for whoami/focus
// and reports that the label could not be persisted.
func TestLabelUpdateEnabledWithoutDeclarationStore(t *testing.T) {
	ch := &recordingChannel{}
	w := NewWorker(Config{ID: "coder", Bus: ch})

	evt := event.New(reason.TypeReadmeUpdate, "caller", map[string]any{"label": "task x"})
	evt.RequestId = "r1"
	w.DispatchExtension(evt)

	if len(ch.sent) != 1 || ch.sent[0].Type != event.TypeRequestCompleted {
		t.Fatalf("reply = %+v, want request.completed", ch.sent)
	}
	msg := event.ReplyText(ch.sent[0].Payload)
	if !strings.Contains(msg, "label not persisted") {
		t.Fatalf("reply = %q, want the no-store note", msg)
	}
}
