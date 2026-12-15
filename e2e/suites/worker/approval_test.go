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

	"github.com/niq-run/niq/e2e/harness"
)

// TestE2EApprovalRoundTrip: a non-approver's mount.add parks behind an
// approval, the human's verdict mounts the path, and the declaration carries
// it (params.mounts is the mount set's home).
func TestE2EApprovalRoundTrip(t *testing.T) {
	t.Parallel()
	s, g, project := newProject(t)
	peer := g.DialBus(t, project, "outsider")

	extra := mountPath(s, "via-approval")
	if err := peer.Send(t, harness.NewEvent("outsider", "mount.add", map[string]any{"path": extra}), "ws"); err != nil {
		t.Fatalf("send mount.add: %v", err)
	}

	entry := waitForApproval(t, g, project, 10*time.Second)
	if entry.WorkerID != "ws" || entry.Path != extra || entry.Action != "mount.add" {
		t.Fatalf("entry = %+v", entry)
	}
	// The inbox carries the decision only: who triggered it and the target.
	payload, _ := json.Marshal(entry.Payload)
	if !strings.Contains(string(payload), `"origin":"outsider"`) {
		t.Fatalf("payload lost the trigger: %s", payload)
	}
	for _, noise := range []string{`"requested_by"`, `"args"`, `"exists"`} {
		if strings.Contains(string(payload), noise) {
			t.Fatalf("payload still carries %s: %s", noise, payload)
		}
	}

	code, body := g.PostJSON(t, "/p/"+project+"/api/approvals/"+entry.ID+"/decision", map[string]any{"approved": true})
	if code != http.StatusOK {
		t.Fatalf("decide: %d %s", code, body)
	}

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		code, body = g.Get(t, "/p/"+project+"/api/workers/ws/mounts")
		if code != http.StatusOK {
			t.Fatalf("mounts: %d %s", code, body)
		}
		if hasMount(decodeMounts(t, body), extra) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !hasMount(decodeMounts(t, body), extra) {
		t.Fatalf("approved mount missing: %s", body)
	}
	if declared := declaredMounts(t, s); !contains(declared, extra) {
		t.Fatalf("declaration does not carry the mount: %v", declared)
	}
}

// TestE2EMountWithAnOfflineApproverFailsFast: an approval request the bus
// cannot deliver must not park. Before, the UI waited out its request timeout
// and the pending grew forever; the failure now names the approver.
func TestE2EMountWithAnOfflineApproverFailsFast(t *testing.T) {
	t.Parallel()
	s, g, project := newProject(t)

	// A fresh workspace whose approver does not exist: its first mount request
	// has nowhere to go.
	if code, body := g.PostJSON(t, "/p/"+project+"/api/workers/create", map[string]any{
		"id":        "ws-ghost",
		"type":      "workspace",
		"placement": "in-process",
		"params":    map[string]any{"mounts": []any{mountPath(s, "ghost-root")}, "approver": "ghost"},
	}); code != http.StatusOK {
		t.Fatalf("create ws-ghost: %d %s", code, body)
	}

	start := time.Now()
	code, body := g.PostJSON(t, "/p/"+project+"/api/workers/ws-ghost/mounts/add", map[string]any{"path": mountPath(s, "unreachable")})
	if code != http.StatusOK {
		t.Fatalf("mount add: %d %s", code, body)
	}
	var res struct {
		Done  bool   `json:"done"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(body), &res); err != nil {
		t.Fatalf("decode: %v\n%s", err, body)
	}
	if res.Done {
		t.Fatalf("the mount applied without reaching the approver: %s", body)
	}
	if !strings.Contains(res.Error, "ghost") {
		t.Fatalf("error = %q, want the approver named", res.Error)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("the request took %s: it should fail as soon as the bus refuses delivery", elapsed)
	}
}

type approvalEntry struct {
	ID        string         `json:"id"`
	RequestID string         `json:"request_id"`
	WorkerID  string         `json:"worker_id"`
	Action    string         `json:"action"`
	Path      string         `json:"path"`
	Payload   map[string]any `json:"payload"`
}

// waitForApproval polls the inbox until an entry shows up.
func waitForApproval(t *testing.T, g *harness.Gateway, project string, timeout time.Duration) approvalEntry {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		code, body := g.Get(t, "/p/"+project+"/api/approvals")
		if code != http.StatusOK {
			t.Fatalf("approvals: %d %s", code, body)
		}
		var res struct {
			Approvals []approvalEntry `json:"approvals"`
		}
		if err := json.Unmarshal([]byte(body), &res); err != nil {
			t.Fatalf("decode approvals: %v\n%s", err, body)
		}
		if len(res.Approvals) > 0 {
			return res.Approvals[0]
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("no approval entry appeared")
	return approvalEntry{}
}

// declaredMounts reads the workspace's declared mount list from workers.json.
func declaredMounts(t *testing.T, s *harness.Sandbox) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(s.Home, "projects", "p", "workers.json"))
	if err != nil {
		t.Fatalf("read workers.json: %v", err)
	}
	raw := string(data)
	var set struct {
		Workers []struct {
			ID     string         `json:"id"`
			Params map[string]any `json:"params"`
		} `json:"workers"`
	}
	if err := json.Unmarshal([]byte(raw), &set); err != nil {
		t.Fatalf("decode workers.json: %v", err)
	}
	for _, w := range set.Workers {
		if w.ID != "ws" {
			continue
		}
		var out []string
		if list, ok := w.Params["mounts"].([]any); ok {
			for _, m := range list {
				if str, ok := m.(string); ok {
					out = append(out, str)
				}
			}
		}
		return out
	}
	t.Fatal("ws not declared")
	return nil
}

func contains(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}
