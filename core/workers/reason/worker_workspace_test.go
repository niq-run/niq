package reason

import (
	"strings"
	"testing"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/itfs/llm"
)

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

// TestWorkspaceExtensionsRegistered verifies every reason worker exposes the
// workspace data-plane attach/detach events to peers/control plane, while
// keeping them out of the model's own tool list.
func TestWorkspaceExtensionsRegistered(t *testing.T) {
	w := NewWorker(Config{ID: "r1", Bus: newMockChannel()})
	have := map[string]bool{}
	for _, e := range w.Extensions() {
		have[string(e.Event)] = true
	}
	for _, want := range []string{string(TypeWorkspaceAttach), string(TypeWorkspaceDetach)} {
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

// TestMultipleWorkspaceGuideSeed verifies the bound workspace set seeds every
// workspace guide at the transcript head in order.
func TestMultipleWorkspaceGuideSeed(t *testing.T) {
	w := NewWorker(Config{
		ID:  "r1",
		Bus: newMockChannel(),
		WorkspaceGuides: []WorkspaceGuideSeed{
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

// TestWorkspaceGuideSeed verifies a bound-workspace seed becomes a transcript
// message (binding header + guidance), not a system-prompt program.
func TestWorkspaceGuideSeed(t *testing.T) {
	w := NewWorker(Config{
		ID:              "r1",
		Bus:             newMockChannel(),
		PreloadTargets:  []string{"ws"},
		WorkspaceGuides: []WorkspaceGuideSeed{{WorkerID: "ws"}},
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
	for _, p := range w.ProgramsLocked() {
		if strings.Contains(p.EntryContent.Content, "bound workspace") {
			t.Fatal("workspace seed must not be a system-prompt program")
		}
	}
}

// TestNoWorkspaceSeedsByDefault verifies a reason worker without bound
// workspaces starts with an empty transcript (the spawner's brief is added by
// the assembly).
func TestNoWorkspaceSeedsByDefault(t *testing.T) {
	w := NewWorker(Config{ID: "r1", Bus: newMockChannel()})
	if got := transcriptText(w); got != "" {
		t.Fatalf("unbound reason worker should have no seed messages, got %q", got)
	}
}

// TestLabelUpdateEnabledViaNewWorker verifies the worker.readme label path is
// governed by Config.AllowLabelUpdate: on NewWorker the label field is
// accepted and reports "label not persisted" without a declaration store.
func TestLabelUpdateEnabledViaNewWorker(t *testing.T) {
	ch := newMockChannel()
	w := NewWorker(Config{ID: "r1", Bus: ch, AllowLabelUpdate: true})

	evt := event.New(TypeReadmeUpdate, "caller", map[string]any{"label": "task x"})
	evt.RequestId = "r1"
	w.DispatchExtension(evt)

	completed := ch.eventsOf(event.TypeRequestCompleted)
	if len(completed) != 1 {
		t.Fatalf("reply = %+v, want request.completed", ch.out)
	}
	msg := event.ReplyText(completed[0].Payload)
	if !strings.Contains(msg, "label not persisted") {
		t.Fatalf("reply = %q, want the no-store note", msg)
	}
}
