//go:build e2e

package worker_e2e

import (
	"testing"
	"time"
)

// TestE2EDirectoryRosterAnswersWhoIsHere: with no query the directory is the
// fleet roster — every worker id and type on the bus, which is what an agent
// asks before deciding whom to call.
func TestE2EDirectoryRosterAnswersWhoIsHere(t *testing.T) {
	t.Parallel()
	_, g, project := newProject(t)
	stream := g.Watch(t, project, "")

	reqID := sendEvent(t, g, project, "directory", "search", nil)
	reply := stream.Await(t, "the roster reply", 15*time.Second, repliesTo(reqID))

	// The default project has its declarative workers and the assembly-injected
	// builtins on this bus.
	mustContain(t, reply, "timer", "directory", "history", "host", "program", "credential")
}

// TestE2EDirectorySearchFindsByKeyword: a query narrows the roster and reports
// where it matched, so a caller can confirm before invoking anything.
func TestE2EDirectorySearchFindsByKeyword(t *testing.T) {
	t.Parallel()
	_, g, project := newProject(t)
	stream := g.Watch(t, project, "")

	reqID := sendEvent(t, g, project, "directory", "search", map[string]any{"query": "timer"})
	reply := stream.Await(t, "the search reply", 15*time.Second, repliesTo(reqID))

	mustContain(t, reply, "worker_id", "timer")
	if got := payloadOf(reply); !containsText(got, `"total"`) {
		t.Fatalf("the reply does not report a total: %s", got)
	}
}

// TestE2EWorkerDiscoverReturnsContract: the follow-up to a search hit is a
// directed discover to the worker itself — its responds_to list, not the fleet.
func TestE2EWorkerDiscoverReturnsContract(t *testing.T) {
	t.Parallel()
	_, g, project := newProject(t)
	stream := g.Watch(t, project, "")

	reqID := sendEvent(t, g, project, "timer", "worker.discover", nil)
	reply := stream.Await(t, "the contract reply", 15*time.Second, repliesTo(reqID))

	mustContain(t, reply, "responds_to")
	if got := payloadOf(reply); !containsText(got, "elapse") {
		t.Fatalf("contract does not mention the timer's events: %s", got)
	}
}
