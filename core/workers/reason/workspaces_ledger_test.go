package reason

import (
	"strings"
	"testing"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/itfs/llm"
	"github.com/niq-run/niq/core/workers/reason/transcript"
)

// TestWorkspaceAttachDetachHandlers covers the data-plane contract: attach
// patches params.workspaces, appends the guide at
// the tail immediately; detach patches the config and appends nothing.
func TestWorkspaceAttachDetachHandlers(t *testing.T) {
	var patches []map[string]any
	ch := newMockChannel()
	w := NewBaseReasonWorker(Config{
		ID:              "c1",
		Provider:        &staticProvider{},
		Bus:             ch,
		WorkspaceGuides: []WorkspaceGuideSeed{{WorkerID: "ws1"}},
		PatchConfig: func(p map[string]any) error {
			cp := map[string]any{}
			for k, v := range p {
				cp[k] = v
			}
			patches = append(patches, cp)
			return nil
		},
	})
	if got := w.Workspaces(); len(got) != 1 || got[0].WorkerID != "ws1" {
		t.Fatalf("initial workspaces = %+v", got)
	}
	before := len(w.Messages())

	att := event.New(TypeWorkspaceAttach, "ui", map[string]any{"workspace": "ws2"})
	att.RequestId = "a1"
	handleWorkspaceAttach(w, att)

	if len(patches) != 1 {
		t.Fatalf("attach patches = %d, want 1", len(patches))
	}
	wsList, ok := patches[0]["workspaces"].([]any)
	if !ok || len(wsList) != 2 || wsList[0] != "ws1" || wsList[1] != "ws2" {
		t.Fatalf("attach workspaces patch = %#v", patches[0]["workspaces"])
	}
	for _, retired := range []string{"workspace", "workspace_cwds", "cwd"} {
		if _, ok := patches[0][retired]; ok {
			t.Fatalf("attach patch must not carry %q: %#v", retired, patches[0])
		}
	}
	got := w.Workspaces()
	if len(got) != 2 || got[1].WorkerID != "ws2" {
		t.Fatalf("effective workspaces after attach = %+v", got)
	}
	msgs := w.Messages()
	if len(msgs) != before+1 {
		t.Fatalf("attach messages = %d, want %d", len(msgs), before+1)
	}
	tail := firstText(msgs[len(msgs)-1])
	if !strings.Contains(tail, "[bound workspace: ws2]") {
		t.Fatalf("attach tail guide = %q", tail)
	}
	if strings.Contains(tail, "Work in ") {
		t.Fatalf("workspace guide must not carry a cwd: %q", tail)
	}
	if len(ch.eventsOf(event.TypeRequestCompleted)) == 0 {
		t.Fatal("attach produced no request.completed reply")
	}

	// Duplicate attach fails without touching config.
	dup := event.New(TypeWorkspaceAttach, "ui", map[string]any{"workspace": "ws2"})
	dup.RequestId = "a2"
	handleWorkspaceAttach(w, dup)
	if len(patches) != 1 {
		t.Fatal("failed duplicate attach must not patch config")
	}

	// Detach: config patched, effective set shrinks, NO transcript message.
	msgsBeforeDetach := len(w.Messages())
	det := event.New(TypeWorkspaceDetach, "ui", map[string]any{"workspace": "ws2"})
	det.RequestId = "d1"
	handleWorkspaceDetach(w, det)
	if len(patches) != 2 {
		t.Fatalf("detach patches = %d, want 2", len(patches))
	}
	wsList, ok = patches[1]["workspaces"].([]any)
	if !ok || len(wsList) != 1 || wsList[0] != "ws1" {
		t.Fatalf("detach workspaces patch = %#v", patches[1]["workspaces"])
	}
	for _, retired := range []string{"workspace", "workspace_cwds", "cwd"} {
		if _, ok := patches[1][retired]; ok {
			t.Fatalf("detach patch must not carry %q: %#v", retired, patches[1])
		}
	}
	if got := w.Workspaces(); len(got) != 1 || got[0].WorkerID != "ws1" {
		t.Fatalf("effective workspaces after detach = %+v", got)
	}
	if n := len(w.Messages()); n != msgsBeforeDetach {
		t.Fatalf("detach appended %d message(s), want none", n-msgsBeforeDetach)
	}

	// Missing detach fails without patching.
	miss := event.New(TypeWorkspaceDetach, "ui", map[string]any{"workspace": "nope"})
	miss.RequestId = "d2"
	handleWorkspaceDetach(w, miss)
	if len(patches) != 2 {
		t.Fatal("failed detach must not patch config")
	}
}

// TestCompactionRendersWorkspaceGuidesAtHead verifies both halves of the
// workspace head contract: a static (and dynamically attached) guide survives
// compaction at the very front before the digest, and a detach is reflected at
// the next compaction's head without appending any transcript message.
func TestCompactionRendersWorkspaceGuidesAtHead(t *testing.T) {
	prov := &compactionSummarizer{summarized: "ws",
		chatMessage: llm.Message{Role: llm.RoleAssistant, StopReason: "stop"}}
	w := NewBaseReasonWorker(Config{
		ID:              "c1",
		Provider:        prov,
		Bus:             newMockChannel(),
		TailTokens:      1,
		WorkspaceGuides: []WorkspaceGuideSeed{{WorkerID: "ws1"}},
		PatchConfig:     func(map[string]any) error { return nil },
	})
	w.transcript.Apply(transcript.InputPatch{Messages: []llm.Message{{
		Role:    llm.RoleUser,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "some history"}},
	}}})

	att := event.New(TypeWorkspaceAttach, "ui", map[string]any{"workspace": "ws2"})
	att.RequestId = "a1"
	handleWorkspaceAttach(w, att)

	handleContextOp(w, event.New(TypeContextCompress, "me", nil), "")
	waitCond(t, 2*time.Second, func() bool {
		msgs := w.Messages()
		return len(msgs) >= 3 && strings.HasPrefix(firstText(msgs[2]), digestPrefix)
	}, "workspace guides + digest at transcript head")
	msgs := w.Messages()
	if !strings.Contains(firstText(msgs[0]), "[bound workspace: ws1]") {
		t.Fatalf("head[0] = %q, want ws1 guide", firstText(msgs[0]))
	}
	if !strings.Contains(firstText(msgs[1]), "[bound workspace: ws2]") {
		t.Fatalf("head[1] = %q, want ws2 guide", firstText(msgs[1]))
	}
	w.mu.Lock()
	applied, delta := len(w.workspaces.Applied), len(w.workspaces.Delta)
	w.mu.Unlock()
	if applied != 2 || delta != 0 {
		t.Fatalf("ledger after compaction: applied=%d delta=%d, want 2/0", applied, delta)
	}
	waitFlightDone(t, w)

	// Detach appends nothing; the next compaction drops it from the head.
	before := len(w.Messages())
	det := event.New(TypeWorkspaceDetach, "ui", map[string]any{"workspace": "ws2"})
	det.RequestId = "d1"
	handleWorkspaceDetach(w, det)
	if got := len(w.Messages()); got != before {
		t.Fatalf("detach appended %d message(s)", got-before)
	}

	handleContextOp(w, event.New(TypeContextCompress, "me", nil), "")
	waitCond(t, 2*time.Second, func() bool {
		msgs := w.Messages()
		return len(msgs) >= 2 &&
			strings.Contains(firstText(msgs[0]), "[bound workspace: ws1]") &&
			strings.HasPrefix(firstText(msgs[1]), digestPrefix)
	}, "head re-rendered without detached workspace")
	msgs = w.Messages()
	for i, m := range msgs {
		if isWorkspaceGuideMessage(m) && strings.Contains(firstText(m), "ws2") && i < 2 {
			t.Fatalf("detached workspace still in head index %d: %q", i, firstText(m))
		}
	}
}

func TestCurrentDigestSkipsWorkspaceGuides(t *testing.T) {
	guide := workspaceGuideMessages(WorkspaceGuideSeed{WorkerID: "ws"})[0]
	digest := digestMessage("previous summary")
	if got := currentDigest([]llm.Message{guide, digest}); got != "previous summary" {
		t.Fatalf("currentDigest after guide = %q", got)
	}
}
