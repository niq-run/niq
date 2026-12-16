//go:build e2e

package worker_e2e

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/e2e/harness"
)

// TestE2EApproverIsDeclaration: a handover through approver.set is written to
// the worker's declaration, and a restart reads it back from there — the role
// has no copy in the worker's state, which is what let a stale id outlive a
// worker rename.
func TestE2EApproverIsDeclaration(t *testing.T) {
	t.Parallel()
	s, g, project := newProject(t)

	// The user worker is the workspace's approver by default, so it may hand
	// the role on. Empty disables the flow: an explicit decision, kept as an
	// empty param rather than a deleted key.
	reqID := sendEvent(t, g, project, "ws", "approver.set", map[string]any{"approver": ""})
	waitForReply(t, g, project, reqID, 10*time.Second)

	if got := declaredApprover(t, s, "ws"); got != "" {
		t.Fatalf("declared approver = %q, want an explicit empty value", got)
	}

	// A restart rebuilds the worker from its declaration: the role survives
	// without any state copy.
	if code, body := g.PostJSON(t, "/p/"+project+"/api/workers/ws/restart", nil); code != http.StatusAccepted {
		t.Fatalf("restart ws: %d %s", code, body)
	}
	readme := readmeOf(t, g, project, "ws")
	if !strings.Contains(readme, "- approver: none (escapes fail immediately; mount.add applies directly)") {
		t.Fatalf("readme does not report the disabled flow:\n%s", readme)
	}
}

// declaredApprover reads a workspace's declared approval role.
func declaredApprover(t *testing.T, s *harness.Sandbox, id string) string {
	t.Helper()
	data, err := readFileUnder(t, filepath.Join(s.Home, "projects", "p", "workers.json"))
	if err != nil {
		t.Fatalf("read workers.json: %v", err)
	}
	var set struct {
		Workers []struct {
			ID     string         `json:"id"`
			Params map[string]any `json:"params"`
		} `json:"workers"`
	}
	if err := json.Unmarshal([]byte(data), &set); err != nil {
		t.Fatalf("decode workers.json: %v", err)
	}
	for _, w := range set.Workers {
		if w.ID != id {
			continue
		}
		value, ok := w.Params["approver"]
		if !ok {
			t.Fatalf("%s has no declared approver: %v", id, w.Params)
		}
		str, _ := value.(string)
		return str
	}
	t.Fatalf("%s is not declared", id)
	return ""
}

// waitForReply polls the event log for the terminal reply to a request.
func waitForReply(t *testing.T, g *harness.Gateway, project, requestID string, timeout time.Duration) event.Event {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		code, body := g.Get(t, "/p/"+project+"/api/events/by-request/"+requestID)
		if code != http.StatusOK {
			t.Fatalf("events by request: %d %s", code, body)
		}
		var events []event.Event
		if err := json.Unmarshal([]byte(body), &events); err != nil {
			t.Fatalf("decode events: %v\n%s", err, body)
		}
		for _, evt := range events {
			switch evt.Type {
			case event.TypeRequestCompleted, event.TypeRequestFailed, event.TypeRequestRejected:
				if evt.RequestId == requestID {
					return evt
				}
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("no reply to %s", requestID)
	return event.Event{}
}

// readmeOf asks a worker for its readme over the bus and returns the text.
func readmeOf(t *testing.T, g *harness.Gateway, project, workerID string) string {
	t.Helper()
	reqID := sendEvent(t, g, project, workerID, "worker.readme", nil)
	reply := waitForReply(t, g, project, reqID, 10*time.Second)
	if reply.Type != event.TypeRequestCompleted {
		t.Fatalf("readme reply = %v %v", reply.Type, reply.Payload)
	}
	text, _ := reply.Payload["result"].(string)
	return text
}

// readFileUnder reads a file by absolute path.
func readFileUnder(t *testing.T, path string) (string, error) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return string(data), nil
}
