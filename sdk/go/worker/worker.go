// Package worker is the Go worker SDK for niq: the startup scaffolding for an
// out-of-process (remote) worker that serves capabilities over a gateway's
// HTTP bus.
//
// niq's extension unit is the worker: an actor with an identity on the bus
// that registers events and answers them. The in-process workers in this
// repository embed baseworker directly; this package adds what a remote
// worker needs on top — the transport (HTTP/SSE to the gateway), the presence
// announcement, and the dispatch/reply run loop — so a Go program only
// registers its capabilities and calls Run.
//
// Usage:
//
//	w, _ := worker.New(worker.Options{
//	    BusURL:      "http://localhost:9527/p/demo/bus",
//	    WorkerID:    "weather",
//	    Credential:  cred,
//	    Type:        "weather",
//	    Description: "weather lookups",
//	})
//	w.Register(worker.Extension{
//	    Event:       "weather.now",
//	    Description: "current conditions for a city",
//	    Parameters:  map[string]any{"city": map[string]any{"type": "string"}},
//	    Response:    map[string]any{"type": "string"},
//	}, func(evt event.Event) {
//	    tc := worker.ParseToolCall(evt)
//	    w.ReplyCompleted(tc.CallerID, tc.CallID, "sunny", tc.TraceID)
//	})
//	w.Run(ctx)
//
// For a complete program entrypoint — env bootstrap, signal handling and
// close — use [Main]. The lower-level [New] + [Worker.Run] pair remains
// available when the caller owns the lifecycle.
//
// The bus identity (publish/subscribe grants) is not created here: whoever
// issues the credential registers it, the same way the WebUI provisions a
// remote worker. Broadcast delivery depends on that grant, while directed
// calls (tool invocations, worker.discover, worker.health) always arrive.
package worker

import (
	"context"
	"errors"
	"fmt"

	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
	"github.com/niq-run/niq/core/kit/baseworker"
	"github.com/niq-run/niq/core/runtime/mailbox"
	"github.com/niq-run/niq/core/runtime/transport/httptrans"
)

// Extension is the capability a worker serves: the event type is its identity,
// and Parameters / Response are the request/reply schemas peers see through
// worker.discover. Alias of baseworker.Extension.
type Extension = baseworker.Extension

// ExtensionHandler runs when the extension's event arrives.
type ExtensionHandler = baseworker.ExtensionHandler

// ToolCall holds the parsed, common fields of a tool-invocation event.
type ToolCall = baseworker.ToolCall

// Event is the bus event a handler receives.
type Event = event.Event

// ParseToolCall extracts the common envelope (callID, callerID, args, traceID)
// from a tool-invocation event.
var ParseToolCall = baseworker.ParseToolCall

// Options configures a remote worker. Channel overrides the transport: tests
// pass a fake bus, production leaves it nil to dial BusURL over HTTP/SSE.
type Options struct {
	// BusURL is the project bus URL, e.g. http://gw:9527/p/<project>/bus.
	BusURL string
	// WorkerID is this worker's identity on the bus.
	WorkerID string
	// Credential authenticates the connection; it is minted when the remote
	// worker is provisioned.
	Credential string
	// Type is the presence label the roster shows.
	Type string
	// Description is the one-line presence description.
	Description string
	// Publishes lists the events this worker declares it emits.
	Publishes []map[string]any
	// Channel overrides the transport. Nil dials BusURL over HTTP/SSE.
	Channel corebus.WorkerSideChannel
	// MailboxCapacity bounds the events held by this worker's local mailbox,
	// including the in-flight delivery. Zero uses mailbox.DefaultCapacity.
	MailboxCapacity int
}

// Worker is a remote niq worker. It embeds baseworker.BaseWorker, so
// Register / SetPresence / ReplyCompleted and the rest of the worker surface
// are available directly.
type Worker struct {
	*baseworker.BaseWorker

	// remote is the HTTP transport. Nil when a Channel was injected (tests,
	// embedded use).
	remote *httptrans.WorkerSide
	busURL string
}

// New assembles a remote worker: transport + baseworker + presence.
func New(opts Options) (*Worker, error) {
	if opts.WorkerID == "" {
		return nil, errors.New("worker: WorkerID is required")
	}
	var remote *httptrans.WorkerSide
	ch := opts.Channel
	if ch == nil {
		if opts.BusURL == "" || opts.Credential == "" {
			return nil, errors.New("worker: BusURL and Credential are required for a remote worker")
		}
		remote = httptrans.NewWorkerSide(opts.BusURL, opts.WorkerID, opts.Credential)
		ch = remote
	}
	base := baseworker.NewBaseWorker(opts.WorkerID, ch)
	base.SetMailboxOpener(func(_ context.Context, workerID string, channel corebus.WorkerSideChannel, patcher coreworker.ConfigPatcher) (baseworker.Mailbox, error) {
		mb, err := mailbox.New(mailbox.Config{
			WorkerID: workerID,
			Channel:  channel,
			Capacity: opts.MailboxCapacity,
			Patcher:  patcher,
		})
		if err != nil {
			return nil, err
		}
		return mb, nil
	})
	w := &Worker{
		BaseWorker: &base,
		remote:     remote,
		busURL:     opts.BusURL,
	}
	w.SetPresence(baseworker.Presence{
		Type:        opts.Type,
		Description: opts.Description,
		Publishes:   opts.Publishes,
	})
	return w, nil
}

// Run connects to the bus, announces presence, then serves through the
// local mailbox owned by this worker: bounded FIFO buffering, expiry
// filtering, one in-flight delivery at a time, and Ack after each handler
// returns. The mailbox wraps this worker's WorkerSideChannel on the worker
// side; the bus only transports events and does not manage it. It returns
// when the bus closes the stream or ctx is cancelled; a caller that wants a
// graceful exit cancels ctx.
func (w *Worker) Run(ctx context.Context) error {
	if w.remote != nil {
		if err := w.remote.Connect(ctx, w.busURL); err != nil {
			return fmt.Errorf("worker %s: connect: %w", w.ID(), err)
		}
	}
	w.AnnounceReady()
	if err := w.Serve(ctx); err != nil {
		return fmt.Errorf("worker %s: serve: %w", w.ID(), err)
	}
	return nil
}

// Close leaves the bus. A run ended by ctx cancellation should still call
// Close so the SSE stream and its resources are released.
func (w *Worker) Close() error {
	if w.remote == nil {
		return nil
	}
	return w.remote.Close()
}
