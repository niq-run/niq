package directory

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/niq-run/niq/core/itfs/event"
)

// stubChannel satisfies corebus.WorkerSideChannel; it records replies.
type stubChannel struct {
	mu         sync.Mutex
	sent       []event.Event
	broadcasts []event.Event
}

func (s *stubChannel) ID() string { return "stub" }
func (s *stubChannel) Send(_ context.Context, e event.Event, _ ...string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sent = append(s.sent, e)
	return nil
}
func (s *stubChannel) Broadcast(_ context.Context, e event.Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.broadcasts = append(s.broadcasts, e)
	return nil
}
func (s *stubChannel) Receive(context.Context) (<-chan event.Event, error) {
	return make(chan event.Event), nil
}
func (s *stubChannel) Close() error { return nil }

// lastError returns the error text of the most recent request.failed reply.
func (s *stubChannel) lastError() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.sent) - 1; i >= 0; i-- {
		if s.sent[i].Type != event.TypeRequestFailed {
			continue
		}
		msg, _ := s.sent[i].Payload["error"].(string)
		return msg
	}
	return ""
}

// result renders the last completed reply as JSON text.
func (s *stubChannel) result() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.sent) - 1; i >= 0; i-- {
		if s.sent[i].Type != event.TypeRequestCompleted {
			continue
		}
		return event.ReplyText(s.sent[i].Payload)
	}
	return ""
}

func (s *stubChannel) lastPayload() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.sent) - 1; i >= 0; i-- {
		if s.sent[i].Type == event.TypeRequestCompleted {
			return s.sent[i].Payload
		}
	}
	return nil
}

func (s *stubChannel) lastType() event.EventType {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.sent) == 0 {
		return ""
	}
	return s.sent[len(s.sent)-1].Type
}

func invoke(w *DirectoryWorker, typ event.EventType, args map[string]any) {
	evt := event.New(typ, "caller", args)
	evt.RequestId = "call-1"
	w.DispatchExtension(evt)
}

func recall(w *DirectoryWorker, typ event.EventType, workerID string, payload map[string]any) {
	w.process(event.New(typ, workerID, payload))
}

// TestReadmeText verifies worker.readme's guide names the worker's tool.
func TestReadmeText(t *testing.T) {
	w := New(Config{ID: "dir", Events: &stubChannel{}})
	text := w.readmeText()
	for _, want := range []string{"search", "roster", "worker.discover"} {
		if !strings.Contains(text, want) {
			t.Errorf("readme missing %q", want)
		}
	}
	if strings.Contains(text, "describe") {
		t.Errorf("readme still mentions describe: %q", text)
	}
}

// TestDirectoryCollectsFromBus verifies the roster is built from worker.ready
// presence (type + description) and that search can match descriptions.
func TestDirectoryCollectsFromBus(t *testing.T) {
	ch := &stubChannel{}
	w := New(Config{ID: "directory", Events: ch})

	recall(w, event.TypeWorkerReady, "workspace", map[string]any{
		"type": "workspace", "description": "files and commands",
	})
	recall(w, event.TypeWorkerReady, "lark", map[string]any{
		"type": "lark", "description": "third-party chat connector",
	})
	recall(w, event.TypeWorkerReady, "peer-reason", map[string]any{
		"type": "reason", "description": "a thinking peer",
	})

	invoke(w, TypeSearch, map[string]any{})
	var res struct {
		Total   int              `json:"total"`
		Workers []map[string]any `json:"workers"`
	}
	if err := json.Unmarshal([]byte(ch.result()), &res); err != nil {
		t.Fatalf("search not JSON object: %v", err)
	}
	if res.Total != 3 {
		t.Fatalf("expected 3, got %d: %s", res.Total, ch.result())
	}
	for _, r := range res.Workers {
		if _, has := r["responds_to"]; has {
			t.Fatalf("search must not carry a contract: %v", res.Workers)
		}
	}

	// Description is searchable.
	total, ids := searchIDs(t, w, ch, map[string]any{"query": "connector"})
	if total != 1 || len(ids) != 1 || ids[0] != "lark" {
		t.Fatalf("description search → total=%d ids=%v, want lark", total, ids)
	}
}

// TestDirectoryForgetsOnGone verifies worker.gone removes a departed worker.
func TestDirectoryForgetsOnGone(t *testing.T) {
	ch := &stubChannel{}
	w := New(Config{ID: "directory", Events: ch})
	recall(w, event.TypeWorkerReady, "lark", map[string]any{"type": "lark"})
	recall(w, event.TypeWorkerReady, "workspace", map[string]any{"type": "workspace"})
	recall(w, event.TypeWorkerGone, "lark", map[string]any{"worker_id": "lark"})

	invoke(w, TypeSearch, map[string]any{})
	var res struct {
		Workers []map[string]any `json:"workers"`
	}
	_ = json.Unmarshal([]byte(ch.result()), &res)
	if len(res.Workers) != 1 || res.Workers[0]["worker_id"] != "workspace" {
		t.Fatalf("after gone, roster should be just workspace: %s", ch.result())
	}
}

// searchIDs invokes search and returns the total plus the returned ids.
func searchIDs(t *testing.T, w *DirectoryWorker, ch *stubChannel, args map[string]any) (int, []string) {
	t.Helper()
	invoke(w, TypeSearch, args)
	if ch.lastType() != event.TypeRequestCompleted {
		t.Fatalf("search failed (%s): %s", ch.lastType(), ch.result())
	}
	var out struct {
		Total   int `json:"total"`
		Workers []struct {
			WorkerID string `json:"worker_id"`
		} `json:"workers"`
	}
	if err := json.Unmarshal([]byte(ch.result()), &out); err != nil {
		t.Fatalf("search result not JSON: %v (%s)", err, ch.result())
	}
	ids := make([]string, 0, len(out.Workers))
	for _, r := range out.Workers {
		ids = append(ids, r.WorkerID)
	}
	return out.Total, ids
}

// TestSearchWorkers verifies keyword search over id/type/description: AND across
// terms, case-insensitive, id hits ranked first, limit, and empty results.
func TestSearchWorkers(t *testing.T) {
	ch := &stubChannel{}
	w := New(Config{ID: "directory", Events: ch})

	recall(w, event.TypeWorkerReady, "test_mcp_fish", map[string]any{
		"type": "mcp", "description": "web search for tiny fish pages",
	})
	recall(w, event.TypeWorkerReady, "oncall", map[string]any{
		"type": "reason", "description": "on-call engineer for incidents",
	})
	recall(w, event.TypeWorkerReady, "web-crawler", map[string]any{
		"type": "reason", "description": "crawl the web and index pages",
	})

	total, ids := searchIDs(t, w, ch, map[string]any{"query": "WEB"})
	if total != 2 || len(ids) != 2 || ids[0] != "web-crawler" || ids[1] != "test_mcp_fish" {
		t.Fatalf("query WEB → total=%d ids=%v, want web-crawler then test_mcp_fish", total, ids)
	}

	total, ids = searchIDs(t, w, ch, map[string]any{"query": "web search"})
	if total != 1 || len(ids) != 1 || ids[0] != "test_mcp_fish" {
		t.Fatalf("query 'web search' → total=%d ids=%v, want only test_mcp_fish", total, ids)
	}

	total, ids = searchIDs(t, w, ch, map[string]any{"query": "fish"})
	if total != 1 || ids[0] != "test_mcp_fish" {
		t.Fatalf("query fish → total=%d ids=%v", total, ids)
	}

	total, ids = searchIDs(t, w, ch, map[string]any{"query": "web", "limit": float64(1)})
	if total != 2 || len(ids) != 1 {
		t.Fatalf("limit=1 → total=%d len=%d, want 2 and 1", total, len(ids))
	}

	total, ids = searchIDs(t, w, ch, map[string]any{"query": "nope"})
	if total != 0 || len(ids) != 0 {
		t.Fatalf("query nope → total=%d ids=%v, want empty", total, ids)
	}

	total, ids = searchIDs(t, w, ch, map[string]any{})
	if total != 3 || len(ids) != 3 {
		t.Fatalf("roster → total=%d ids=%v, want all 3", total, ids)
	}

	total, ids = searchIDs(t, w, ch, map[string]any{"query": "web", "exclude_types": []string{"reason"}})
	if total != 1 || ids[0] != "test_mcp_fish" {
		t.Fatalf("exclude_types=reason → total=%d ids=%v, want only test_mcp_fish", total, ids)
	}
	total, _ = searchIDs(t, w, ch, map[string]any{"types": []string{"reason"}})
	if total != 2 {
		t.Fatalf("types=reason → total=%d, want 2", total)
	}
	total, _ = searchIDs(t, w, ch, map[string]any{"types": []string{"mcp"}, "exclude_types": []string{"MCP"}})
	if total != 0 {
		t.Fatalf("exclude must win over include → total=%d", total)
	}
}

// TestDirectoryListsItself verifies the directory is a member of its own roster.
func TestDirectoryListsItself(t *testing.T) {
	ch := &stubChannel{}
	w := New(Config{ID: "directory", Events: ch})
	withTestMailbox(w)
	if err := w.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { _ = w.Stop() })

	invoke(w, TypeSearch, map[string]any{})
	var roster struct {
		Total   int `json:"total"`
		Workers []struct {
			WorkerID string `json:"worker_id"`
			Type     string `json:"type"`
		} `json:"workers"`
	}
	if err := json.Unmarshal([]byte(ch.result()), &roster); err != nil {
		t.Fatalf("search not JSON: %v", err)
	}
	if roster.Total != 1 || len(roster.Workers) != 1 {
		t.Fatalf("roster = %+v, want just this worker", roster)
	}
	if roster.Workers[0].WorkerID != "directory" || roster.Workers[0].Type != "directory" {
		t.Fatalf("roster entry = %+v, want the directory itself", roster.Workers[0])
	}
}

// TestDirectoryGoneOfSelfIsIgnored verifies a stray worker.gone naming the
// directory cannot remove it from its own roster.
func TestDirectoryGoneOfSelfIsIgnored(t *testing.T) {
	ch := &stubChannel{}
	w := New(Config{ID: "directory", Events: ch})
	withTestMailbox(w)
	if err := w.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { _ = w.Stop() })

	recall(w, event.TypeWorkerGone, "directory", map[string]any{"worker_id": "directory"})
	total, _ := searchIDs(t, w, ch, map[string]any{})
	if total != 1 {
		t.Fatalf("directory should still be in its roster, total=%d", total)
	}
}

// TestDiscoverServesSearchNote verifies discover's cap mode returns the search
// note and the thin index lists only real events.
func TestDiscoverServesSearchNote(t *testing.T) {
	ch := &stubChannel{}
	w := New(Config{ID: "directory", Events: ch})

	invoke(w, event.TypeWorkerDiscover, map[string]any{"cap": "search"})
	if got := ch.lastType(); got != event.TypeRequestCompleted {
		t.Fatalf("search note: reply = %s, want request.completed (%s)", got, ch.lastError())
	}
	entries, _ := ch.lastPayload()["responds_to"].([]map[string]any)
	if len(entries) != 1 {
		t.Fatalf("cap mode returned %d entries, want 1", len(entries))
	}
	note, _ := entries[0]["notes"].(string)
	if !strings.Contains(note, "roster") || !strings.Contains(note, "exclude_types") {
		t.Fatalf("search note should explain both modes and the filters: %q", note)
	}

	invoke(w, event.TypeWorkerDiscover, map[string]any{})
	entries, _ = ch.lastPayload()["responds_to"].([]map[string]any)
	var names []string
	for _, e := range entries {
		names = append(names, e["event"].(string))
	}
	found := false
	for _, n := range names {
		if n == "search" {
			found = true
		}
		if n == "describe" {
			t.Fatalf("index must not list describe: %v", names)
		}
	}
	if !found {
		t.Fatalf("index should list search: %v", names)
	}
}

// TestHealthReplyAddsPresence verifies the directory treats a request.completed
// matching its health probe as presence, and ignores unrelated replies.
func TestHealthReplyAddsPresence(t *testing.T) {
	w := New(Config{ID: "directory", Events: &stubChannel{}})
	w.healthProbeID = "probe-1"

	reply := event.New(event.TypeRequestCompleted, "ws", map[string]any{
		"type": "workspace", "description": "files",
	})
	reply.RequestId = "probe-1"
	w.process(reply)

	w.dirMu.Lock()
	rec, ok := w.workers["ws"]
	w.dirMu.Unlock()
	if !ok || rec.Type != "workspace" || rec.Description != "files" {
		t.Fatalf("health reply not recorded: %+v (ok=%v)", rec, ok)
	}

	other := event.New(event.TypeRequestCompleted, "late", map[string]any{"type": "timer"})
	other.RequestId = "not-the-probe"
	w.process(other)
	w.dirMu.Lock()
	_, ok = w.workers["late"]
	w.dirMu.Unlock()
	if ok {
		t.Fatal("a request.completed not matching the probe must not be presence")
	}
}
