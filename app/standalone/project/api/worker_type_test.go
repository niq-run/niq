package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/niq-run/niq/core/itfs/event"
)

// TestLoadBeforeWorkerTypeScopesToWholeWorkerTypes verifies the ?worker_type=
// filter shared by the history endpoint and the SSE stream: it expands to
// every worker of those types (instead of the client listing ids), and an
// unknown type returns nothing rather than falling back to every event.
func TestLoadBeforeWorkerTypeScopesToWholeWorkerTypes(t *testing.T) {
	rig := newLifecycleRig(t)

	fromHost := event.New("test.host", "host", nil)
	fromUser := event.New("test.user", "user", nil)
	fromOther := event.New("test.other", "other", nil)
	if err := rig.store.Append(context.Background(), fromHost, fromUser, fromOther); err != nil {
		t.Fatalf("append: %v", err)
	}

	get := func(query string) []event.Event {
		resp, err := http.Get("http://" + rig.addr + "/api/events/before/" + fromOther.ID + query)
		if err != nil {
			t.Fatalf("GET: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d", resp.StatusCode)
		}
		var out []event.Event
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("decode: %v", err)
		}
		return out
	}

	hostOnly := get("?limit=10&worker_type=host")
	if len(hostOnly) != 1 || hostOnly[0].Type != "test.host" {
		t.Fatalf("worker_type=host = %+v, want only fromHost", hostOnly)
	}
	both := get("?limit=10&worker_type=host&worker_type=user")
	if len(both) != 2 {
		t.Fatalf("worker_type=host&user returned %d events, want 2", len(both))
	}
	none := get("?limit=10&worker_type=nosuch")
	if len(none) != 0 {
		t.Fatalf("worker_type=nosuch returned %d events, want 0", len(none))
	}
}
