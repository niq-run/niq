//go:build e2e

package bus_e2e

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/e2e/harness"
	sdkworker "github.com/niq-run/niq/sdk/go/worker"
)

// startSDKWorker connects a real Go SDK worker through the dial-in credential
// and URL the gateway issued (the /p/<id>/bus proxy). The cleanup cancels Run
// and waits for the transport to close.
func startSDKWorker(t *testing.T, declared *harness.DialIn, opts sdkworker.Options, setup func(*sdkworker.Worker)) (*sdkworker.Worker, func()) {
	t.Helper()
	opts.BusURL = declared.BusURL
	opts.WorkerID = declared.ID
	opts.Credential = declared.Credential
	w, err := sdkworker.New(opts)
	if err != nil {
		t.Fatalf("new sdk worker: %v", err)
	}
	if setup != nil {
		setup(w)
	}
	ctx, cancel := context.WithCancel(context.Background())
	runErr := make(chan error, 1)
	go func() { runErr <- w.Run(ctx) }()

	var once sync.Once
	stop := func() {
		once.Do(func() {
			cancel()
			select {
			case err := <-runErr:
				if err != nil {
					t.Errorf("sdk worker run: %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Errorf("sdk worker did not stop")
			}
			_ = w.Close()
		})
	}
	t.Cleanup(stop)
	return w, stop
}

func awaitSDKWorkerReady(t *testing.T, peer *harness.BusPeer, workerID string) {
	t.Helper()
	peer.Await(t, "sdk worker ready", 10*time.Second, func(evt event.Event) bool {
		return evt.Type == event.TypeWorkerReady && evt.WorkerId == workerID
	})
}

// TestE2ESDKWorkerRunsThroughGatewayBusProxy exercises the complete remote
// worker chain: a project-issued credential, the SDK's HTTP/SSE transport
// through the gateway bus proxy, the SDK-owned mailbox and dispatch loop, and
// a correlated reply routed back over the bus.
func TestE2ESDKWorkerRunsThroughGatewayBusProxy(t *testing.T) {
	t.Parallel()
	_, g, project := newLiveProject(t)

	declared := g.DeclareDialIn(t, project, "sdk-echo")
	sender := g.DialBus(t, project, "sdk-caller")
	startSDKWorker(t, declared, sdkworker.Options{
		Type:        "e2e-sdk",
		Description: "SDK end-to-end echo worker",
	}, func(w *sdkworker.Worker) {
		w.Register(sdkworker.Extension{
			Event:       "e2e.sdk_echo",
			Description: "Echo text through the SDK dispatch loop",
		}, func(evt sdkworker.Event) {
			tc := sdkworker.ParseToolCall(evt)
			text, _ := tc.Args["text"].(string)
			w.ReplyCompleted(tc.CallerID, tc.CallID, "echo:"+text, tc.TraceID)
		})
	})
	awaitSDKWorkerReady(t, sender, declared.ID)

	req := harness.NewEvent(sender.ID, "e2e.sdk_echo", map[string]any{"text": "hello"})
	req.RequestId = "req-sdk-echo"
	req.TraceID = "trace-sdk-echo"
	if err := sender.Send(t, req, declared.ID); err != nil {
		t.Fatalf("send: %v", err)
	}
	reply := sender.Await(t, "the sdk reply", 10*time.Second, func(evt event.Event) bool {
		return evt.RequestId == "req-sdk-echo" && evt.Type == event.TypeRequestCompleted
	})
	if reply.WorkerId != declared.ID {
		t.Fatalf("reply worker = %q, want %q", reply.WorkerId, declared.ID)
	}
	if reply.TraceID != "trace-sdk-echo" {
		t.Fatalf("reply trace = %q, want trace-sdk-echo", reply.TraceID)
	}
	if got, _ := reply.Payload["result"].(string); got != "echo:hello" {
		t.Fatalf("reply result = %q, want echo:hello", got)
	}
}

// TestE2ESDKWorkerMailboxExpiryAndBackpressure verifies mailbox semantics on
// the real wire: an expired event is dropped before dispatch, and when the
// local bounded mailbox (capacity 2: one in-flight plus one queued) is full,
// the SDK answers a dropped request with request.rejected routed back through
// the gateway and bus.
func TestE2ESDKWorkerMailboxExpiryAndBackpressure(t *testing.T) {
	t.Parallel()
	_, g, project := newLiveProject(t)

	declared := g.DeclareDialIn(t, project, "sdk-mailbox")
	sender := g.DialBus(t, project, "sdk-mailbox-caller")

	entered := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	seen := make(chan map[string]any, 4)

	_, stop := startSDKWorker(t, declared, sdkworker.Options{
		Type:            "e2e-sdk-mailbox",
		Description:     "SDK mailbox semantics worker",
		MailboxCapacity: 2,
	}, func(w *sdkworker.Worker) {
		w.Register(sdkworker.Extension{Event: "e2e.sdk_seen", Description: "record an event"}, func(evt sdkworker.Event) {
			seen <- evt.Payload
		})
		w.Register(sdkworker.Extension{Event: "e2e.sdk_block", Description: "block the handler"}, func(evt sdkworker.Event) {
			if evt.RequestId == "req-block" {
				close(entered)
				<-release
			}
		})
	})
	// Registered after the worker's stop cleanup so it runs first on failure.
	t.Cleanup(unblock)
	awaitSDKWorkerReady(t, sender, declared.ID)

	expired := harness.NewEvent(sender.ID, "e2e.sdk_seen", map[string]any{"which": "old"})
	expired.ExpiresAt = time.Now().Add(-time.Second).UnixMilli()
	fresh := harness.NewEvent(sender.ID, "e2e.sdk_seen", map[string]any{"which": "new"})
	if err := sender.Send(t, expired, declared.ID); err != nil {
		t.Fatalf("send expired: %v", err)
	}
	if err := sender.Send(t, fresh, declared.ID); err != nil {
		t.Fatalf("send fresh: %v", err)
	}
	select {
	case got := <-seen:
		if got["which"] != "new" {
			t.Fatalf("delivered event = %+v, want only the fresh one", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for the fresh event")
	}
	time.Sleep(settle)
	select {
	case extra := <-seen:
		t.Fatalf("unexpected extra delivery: %+v", extra)
	default:
	}

	blockReq := harness.NewEvent(sender.ID, "e2e.sdk_block", nil)
	blockReq.RequestId = "req-block"
	if err := sender.Send(t, blockReq, declared.ID); err != nil {
		t.Fatalf("send blocking request: %v", err)
	}
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for the blocking handler")
	}

	// With capacity 2: req-block is in flight, this notification is queued,
	// and the next request is dropped and answered with request.rejected.
	if err := sender.Send(t, harness.NewEvent(sender.ID, "e2e.sdk_block", map[string]any{"which": "queued"}), declared.ID); err != nil {
		t.Fatalf("send queued event: %v", err)
	}
	dropped := harness.NewEvent(sender.ID, "e2e.sdk_block", map[string]any{"which": "dropped"})
	dropped.RequestId = "req-full"
	dropped.TraceID = "trace-full"
	if err := sender.Send(t, dropped, declared.ID); err != nil {
		t.Fatalf("send dropped request: %v", err)
	}

	rejected := sender.Await(t, "the full-mailbox rejection", 10*time.Second, func(evt event.Event) bool {
		return evt.RequestId == "req-full" && evt.Type == event.TypeRequestRejected
	})
	if rejected.WorkerId != declared.ID {
		t.Fatalf("rejection worker = %q, want %q", rejected.WorkerId, declared.ID)
	}
	if rejected.TraceID != "trace-full" {
		t.Fatalf("rejection trace = %q, want trace-full", rejected.TraceID)
	}
	if rejected.Payload["reason"] != "worker mailbox is full" {
		t.Fatalf("rejection payload = %+v", rejected.Payload)
	}

	unblock()
	stop()
}
