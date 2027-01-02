// Package program provides the Program Worker — a bus-facing worker that
// manages Program discovery, loading, and registration.
//
// Program Worker is a domain service worker, like GitHub Worker. It exposes
// search, load, edit, register, delete (and execute in the future) as tools on
// the bus, namespaced under this worker's ID (e.g. program__search,
// program__edit). Other workers may declare dotted tool names (e.g.
// foo.bar) — the reason worker restores those via a reverse mapping on
// dispatch, while this worker keeps flat names.
package program

import (
	"context"
	"fmt"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/itfs/program"
	"github.com/niq-run/niq/core/kit/baseworker"
)

// Config holds the configuration for a Program Worker.
type Config struct {
	ID     string
	Events coreworker.Outbox
	// Backend is the whole program environment: Store (content) + Executor
	// (how a script program runs). Optional Executor halves are created with
	// program.Compose.
	Backend program.ProgramBackend
	// DirectoryID is the directory worker used to validate a script's call
	// targets (it owns the fleet roster, so there is no second copy here).
	// Empty disables target validation; DefaultDirectoryID otherwise.
	DirectoryID string
	// DirectoryProbeType is the event a configured directory worker serves for
	// roster lookup. Empty uses DefaultDirectoryProbeType. The assembly injects
	// it, so this worker does not import the directory package: a substitute
	// directory only has to serve the same event.
	DirectoryProbeType event.EventType
}

// DefaultDirectoryID is the directory worker consulted for target validation.
const DefaultDirectoryID = "directory"

// DefaultDirectoryProbeType is the roster lookup event the default directory
// worker serves.
const DefaultDirectoryProbeType event.EventType = "search"

// Worker is a bus-facing worker that manages Program lifecycle.
// It subscribes to its tool events and worker.discover, and exposes
// search/load/edit/register/delete tools on the bus.
//
// The backend is the single source of truth: Programs are re-listed on every
// tool call, so changes made on disk after startup are picked up without a
// restart. The worker never sees a filesystem path — it passes abstract
// addresses ("{name}" for a Program's entry, "{name}/path" for a content) and
// lets the backend resolve them.
type Worker struct {
	baseworker.BaseWorker
	backend     program.ProgramBackend
	directoryID string          // directory worker consulted for target validation
	probeType   event.EventType // roster lookup event that directory serves

	started bool
	cancel  context.CancelFunc

	mu sync.Mutex // guards started / cancel / probeBackoff

	// probeBackoff suppresses directory probes for a while after one came back
	// indeterminate (no directory worker configured, or it is offline): the
	// roster lives in the directory worker, so without one there is nothing to
	// ask, and every script call must not pay a probe timeout.
	probeBackoff time.Time

	callMu  sync.Mutex                 // guards pending
	pending map[string]chan callResult // script tool-call slots, keyed by request id
}

// New creates a Program Worker.
func New(cfg Config) *Worker {
	id := cfg.ID
	if id == "" {
		id = "program"
	}
	directoryID := cfg.DirectoryID
	if directoryID == "" {
		directoryID = DefaultDirectoryID
	}
	probeType := cfg.DirectoryProbeType
	if probeType == "" {
		probeType = DefaultDirectoryProbeType
	}
	w := &Worker{
		BaseWorker:  baseworker.NewBaseWorker(id, cfg.Events),
		backend:     cfg.Backend,
		directoryID: directoryID,
		probeType:   probeType,
	}
	w.SetPresence(baseworker.Presence{
		Type:        "program",
		Description: "Program store and runner: search, read, touch, update, write, edit, and run script programs.",
	})
	w.registerExtensions()
	return w
}

// Start subscribes to the bus, discovers programs from the backend,
// and begins watching for tool calls.
func (w *Worker) Start(ctx context.Context) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.started {
		return fmt.Errorf("program: already started")
	}

	runCtx, cancelFn := context.WithCancel(ctx)
	w.cancel = cancelFn

	// List once so a broken program root is reported at startup rather than
	// silently on the first tool call. The result is not retained — every
	// tool call re-lists.
	progs, err := w.backend.List(ctx)
	if err != nil {
		log.Printf("[program] discovery warning: %v", err)
	}

	inbox, err := w.OpenInbox(runCtx)
	if err != nil {
		cancelFn()
		w.cancel = nil
		return err
	}
	go w.watch(runCtx, inbox)
	w.AnnounceReady()

	w.started = true
	log.Printf("[program] started with %d programs", len(progs))

	return nil
}

// Stop shuts down the Program Worker.
func (w *Worker) Stop() error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if !w.started {
		return nil
	}

	w.cancel()
	w.cancel = nil
	w.started = false
	w.CloseInbox()
	log.Println("[program] stopped")

	return nil
}

func (w *Worker) Snapshot() ([]byte, error)  { return nil, nil }
func (w *Worker) Restore(state []byte) error { return nil }

// readmeText is the built-in guide the worker.readme call returns (before any
// declaration-level readme / readme_append customization).
func (w *Worker) readmeText() string {
	return "Program worker — manages niq Programs (reusable sources that compile " +
		"into tool calls) and runs script programs.\n\n" +
		"A Program has two axes: content_type (instruction = a binding rule; " +
		"playbook = a procedural how-to) and form_type (prompt = natural language; " +
		"script = JavaScript interpreted into tool calls). A script program is the " +
		"script-form counterpart of a playbook.\n\n" +
		"Tools:\n" +
		"- search / read / write / edit / touch / update / delete — manage Programs. " +
		"read returns a program's entry content or a sub-content by path. touch " +
		"creates a program if absent (idempotent); update changes metadata only; " +
		"write replaces content and edit patches it.\n" +
		"- run — execute a FormType:script program in a sandbox. Provide exactly one " +
		"of path (a stored script program, reused; name still works) or source " +
		"(inline JavaScript, ad-hoc); optional args (exposed to the script as " +
		"sdk.args) and timeout_seconds (default 120, covering nested calls). The " +
		"script may call other workers' tools via its SDK — each call becomes a " +
		"normal request event, and a tool-level failure comes back as a result, not " +
		"an exception. The run returns the script's final result, followed (when it " +
		"logged) by a '--- script log ---' section, so a whole encoded sequence of " +
		"tool calls runs in one call plus one reply instead of one reasoning round " +
		"per call. A script error names the failing line of the script itself."
}

// ── Program lookup ──

// search returns the Programs whose name, description, or tags contain the
// query substring (case-insensitive). If ct is non-empty, results are filtered
// by ContentType.
//
// The backend is scanned on every call rather than cached, so Programs added
// or edited on disk after startup are found without a restart.
func (w *Worker) search(ctx context.Context, query string, ct program.ContentType) ([]*program.Program, error) {
	progs, err := w.backend.List(ctx)
	if err != nil {
		return nil, err
	}

	q := strings.ToLower(query)
	var result []*program.Program
	for _, p := range progs {
		if ct != "" && p.ContentType != ct {
			continue
		}
		if q == "" || matchProgram(p, q) {
			result = append(result, p)
		}
	}
	return result, nil
}

// programForPath returns the Program that owns an address: either the Program
// itself (root path) or the one whose path prefixes it. Only the tools that
// need a Program's metadata — the locked check in edit/delete/register — use
// it; load goes straight to the backend.
func (w *Worker) programForPath(ctx context.Context, addr string) (*program.Program, error) {
	progs, err := w.backend.List(ctx)
	if err != nil {
		return nil, err
	}
	var match *program.Program
	for _, p := range progs {
		if p.Path == addr || strings.HasPrefix(addr, p.Path+"/") {
			if match == nil || len(p.Path) > len(match.Path) {
				match = p
			}
		}
	}
	if match == nil {
		return nil, fmt.Errorf("program: %q not found", addr)
	}
	return match, nil
}

// matchProgram checks whether a program's name, description, or any of its
// tags contain the given query substring (case-insensitive).
func matchProgram(p *program.Program, query string) bool {
	if strings.Contains(strings.ToLower(p.Name), query) ||
		strings.Contains(strings.ToLower(p.Description), query) {
		return true
	}
	for _, t := range p.Tags {
		if strings.Contains(strings.ToLower(t), query) {
			return true
		}
	}
	return false
}

// ── Event loop ──

func (w *Worker) watch(ctx context.Context, inbox *baseworker.Inbox) {
	w.ServeInbox(ctx, inbox, w.process)
}

func (w *Worker) process(ctx context.Context, evt event.Event) {
	switch evt.Type {
	case event.TypeRequestCompleted, event.TypeRequestFailed, event.TypeRequestRejected, event.TypeRequestCanceled:
		// A reply is never a request, so it is never answered. resolveReply
		// consumes the ones that belong to a script call still waiting on its
		// result; the rest are orphans — the call already timed out, or the
		// reply answers something this worker never asked.
		//
		// An orphan must NOT fall through to DispatchExtension: it has no
		// handler, so the fallback would answer it with request.failed, and a
		// peer that lacks a handler does the same with the answer — two workers
		// bouncing "does not serve event request.failed" at each other. That
		// loop once ran at ~1900 events/second for ten minutes and wrote 1.17M
		// rows. Consuming the orphan ends it after one hop.
		if !w.resolveReply(evt) {
			log.Printf("[program %s] orphan reply %s from %s (request_id=%s) — dropped",
				w.ID(), evt.Type, evt.WorkerId, evt.RequestId)
		}
	default:
		if !w.DispatchExtension(evt) {
			log.Printf("[program %s] no extension for event %s", w.ID(), evt.Type)
		}
	}
}

// Shutdown implements worker.ManagedWorker by delegating to Stop. This worker
// has no additional tracked outbound tasks yet; reason-family workers
// override Shutdown with their full drain sequence.
func (w *Worker) Shutdown(context.Context) error { return w.Stop() }
