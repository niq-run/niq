//go:build e2e

package acp_e2e

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/niq-run/niq/core/impl/workers/directory"
	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/e2e/harness"
)

// TestE2EWorkspaceWorkerInDirectoryRoster pins the visibility contract: the
// session's workspace worker announces presence and the directory's roster
// lists it. program.call validates every target against this roster, and the
// reason worker is told to discover peers from it — an invisible workspace
// worker breaks both.
func TestE2EWorkspaceWorkerInDirectoryRoster(t *testing.T) {
	t.Parallel()
	stub := harness.NewStubModel(t, "ok")
	s := harness.NewSandbox(t)
	harness.WriteProviderTo(t, s, stub.BaseURL())
	g := s.Start(t)
	const project = "acproster"
	g.CreateProject(t, project)
	g.WaitProject(t, project, true)

	c := harness.NewACPClient(t, s,
		"NIQ_ACP_GATEWAY_URL="+g.URL(),
		"NIQ_ACP_PROJECT="+project,
	)
	c.Request(t, "initialize", map[string]any{
		"protocolVersion": 1,
		"clientCapabilities": map[string]any{
			"fs": map[string]any{"readTextFile": true, "writeTextFile": true},
		},
	})
	nw := c.Request(t, "session/new", map[string]any{"cwd": s.Home, "mcpServers": []any{}})
	meta, _ := nw.Result()["_meta"].(map[string]any)
	workerID, _ := meta["niq.run/workspace_worker_id"].(string)
	if workerID == "" {
		t.Fatalf("session/new did not expose the workspace worker id: %v\n%s", nw, c.Stderr())
	}

	peer := g.DialBus(t, project, "roster-probe")
	inRoster := func() bool {
		evt := event.New(directory.TypeSearch, peer.ID, map[string]any{})
		evt.RequestId = "roster-1"
		if err := peer.Send(t, evt, "directory"); err != nil {
			t.Fatalf("send search: %v", err)
		}
		reply := peer.Await(t, "roster reply", 3*time.Second, func(e event.Event) bool {
			return e.Type == "request.completed" && e.RequestId == "roster-1"
		})
		raw, _ := reply.Payload["content"].(string)
		if raw == "" {
			if b, err := json.Marshal(reply.Payload); err == nil {
				raw = string(b)
			}
		}
		return strings.Contains(raw, workerID)
	}
	deadline := time.Now().Add(15 * time.Second)
	for !inRoster() {
		if time.Now().After(deadline) {
			t.Fatalf("workspace worker %s never appeared in the directory roster\n%s", workerID, c.Stderr())
		}
		time.Sleep(300 * time.Millisecond)
	}
}
