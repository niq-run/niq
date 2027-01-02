package builtin

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/niq-run/niq/app/standalone/worker/workergateway"
	corebus "github.com/niq-run/niq/core/itfs/bus"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
	"github.com/niq-run/niq/core/kit/baseworker"
	"github.com/niq-run/niq/core/runtime/mailbox"
)

// ActivitySink returns the worker's activity hook for id, or nil when the host
// records no activity. It is one of the universal capabilities injected after
// construction (see Registry.RegisterType), so a builder does not repeat the
// closure.
func (ctx BuildContext) ActivitySink(id string) func(time.Time) {
	if ctx.RecordActivity == nil {
		return nil
	}
	return func(at time.Time) { ctx.RecordActivity(id, at) }
}

// DurableSink returns the worker's durable-change hook for id, or nil when the
// host keeps no checkpoints. A worker raises it after changing state that must
// survive a restart.
func (ctx BuildContext) DurableSink(id string) func() {
	if ctx.Manager == nil {
		return nil
	}
	return func() {
		if err := ctx.Manager.Checkpoint(id); err != nil {
			log.Printf("[project] checkpoint %s: %v", id, err)
		}
	}
}

// ConfigPatcher returns the per-worker declaration patcher over the injected
// ManifestController. It is nil when no declaration writer is available.
func (ctx BuildContext) ConfigPatcher(id string) coreworker.ConfigPatcher {
	return NewConfigPatcher(ctx.Manifest, id)
}

// ConfigPatch returns the legacy func-shaped writer backed by ConfigPatcher.
// It accepts the flat self-service patch map: reserved display/subscription
// keys map to their declaration fields and every other key is a param merge.
func (ctx BuildContext) ConfigPatch(id string) func(map[string]any) error {
	patcher := ctx.ConfigPatcher(id)
	if patcher == nil {
		return nil
	}
	return func(patch map[string]any) error {
		return patcher.PatchConfig(context.Background(), patch)
	}
}

// ParamsPatch is kept as the spelling used by older builders; it now routes
// through ConfigPatch so subscribe/display mappings and ACL validation are
// shared with every other self-service writer.
func (ctx BuildContext) ParamsPatch(id string) func(map[string]any) error {
	return ctx.ConfigPatch(id)
}

// EventSender returns the worker-facing outbound capability for workerID. The
// assembly injects the Outbox factory; WorkerGateway no longer owns routing.
func (ctx BuildContext) EventSender(workerID string) corebus.EventSender {
	if ctx.Outbox == nil {
		return nil
	}
	return ctx.Outbox(workerID)
}

// InternalMailboxOpener returns the mailbox opener for the standalone internal
// runtime: each OpenInbox opens a fresh logical-inbox lease for that worker
// activation and feeds the mailbox from it as ExternalSource.
func InternalMailboxOpener(gateway *workergateway.WorkerGateway) baseworker.MailboxOpener {
	return func(ctx context.Context, workerID string) (baseworker.Mailbox, error) {
		if gateway == nil {
			return nil, fmt.Errorf("standalone: WorkerGateway is not configured")
		}
		lease, err := gateway.OpenLease(ctx, workerID)
		if err != nil {
			return nil, err
		}
		mb, err := mailbox.New(mailbox.Config{
			WorkerID: workerID,
			Source:   lease,
		})
		if err != nil {
			_ = lease.Close()
			return nil, err
		}
		return mb, nil
	}
}

func (ctx BuildContext) InternalMailboxOpener() baseworker.MailboxOpener {
	return InternalMailboxOpener(ctx.WorkerRuntime)
}

func injectInternalMailbox(ctx BuildContext, w coreworker.ManagedWorker) {
	if x, ok := w.(interface {
		SetMailboxOpener(baseworker.MailboxOpener)
	}); ok {
		x.SetMailboxOpener(ctx.InternalMailboxOpener())
	}
}

// inject applies the capabilities every in-process worker shares, after its
// builder has constructed it: the credential handle, the activity sink and the
// durable-change sink. The mechanism lives in baseworker (SetCredentials /
// SetOnActive / SetOnDurableChange); this is the one place that decides a
// built-in worker gets it, so each builder only states what is specific to its
// type (provider binding, programs, patch semantics, …).
//
// The setters are promoted by baseworker.BaseWorker, so every built-in worker
// embedding one is covered; a type that builds something else keeps wiring what
// it needs explicitly.
func (ctx BuildContext) inject(spec coreworker.SpawnSpec) coreworker.SpawnSpec {
	id := spec.Manifest.ID
	creds := ctx.Resolver()
	active := ctx.ActivitySink(id)
	durable := ctx.DurableSink(id)
	apply := func(w coreworker.ManagedWorker) coreworker.ManagedWorker {
		if w == nil {
			return nil
		}
		if x, ok := w.(interface{ SetCredentials(baseworker.Credentials) }); ok {
			x.SetCredentials(creds)
		}
		if x, ok := w.(interface{ SetOnActive(func(time.Time)) }); ok {
			x.SetOnActive(active)
		}
		if x, ok := w.(interface{ SetOnDurableChange(func()) }); ok {
			x.SetOnDurableChange(durable)
		}
		return w
	}
	if build := spec.Build; build != nil {
		spec.Build = func(ch corebus.WorkerSideChannel) coreworker.ManagedWorker {
			w := apply(build(ch))
			if w != nil {
				injectMailbox(w, ch)
			}
			return w
		}
	}
	if build := spec.BuildRuntime; build != nil {
		spec.BuildRuntime = func() coreworker.ManagedWorker {
			w := apply(build())
			if w != nil {
				injectInternalMailbox(ctx, w)
			}
			return w
		}
	}
	return spec
}

// MailboxOpener returns the legacy direct-channel mailbox factory used while
// external-process transport is being migrated in a later step.
func MailboxOpener(ch corebus.WorkerSideChannel) baseworker.MailboxOpener {
	return func(ctx context.Context, workerID string) (baseworker.Mailbox, error) {
		return mailbox.New(mailbox.Config{
			WorkerID: workerID,
			Channel:  ch,
		})
	}
}

func injectMailbox(w coreworker.ManagedWorker, ch corebus.WorkerSideChannel) {
	if x, ok := w.(interface {
		SetMailboxOpener(baseworker.MailboxOpener)
	}); ok {
		x.SetMailboxOpener(MailboxOpener(ch))
	}
}

// WithMailbox injects the standalone mailbox opener into specs built outside
// the declarative registry (the direct infrastructure builtins).
func (ctx BuildContext) WithMailbox(spec coreworker.SpawnSpec) coreworker.SpawnSpec {
	if build := spec.BuildRuntime; build != nil {
		spec.BuildRuntime = func() coreworker.ManagedWorker {
			w := build()
			if w != nil {
				injectInternalMailbox(ctx, w)
			}
			return w
		}
	}
	if build := spec.Build; build != nil {
		spec.Build = func(ch corebus.WorkerSideChannel) coreworker.ManagedWorker {
			w := build(ch)
			if w != nil {
				injectMailbox(w, ch)
			}
			return w
		}
	}
	return spec
}
