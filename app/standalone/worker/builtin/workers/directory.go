package workers

import (
	"github.com/niq-run/niq/app/standalone/worker/builtin"
	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
	"github.com/niq-run/niq/core/workers/directory"
)

// directDirectory builds the read-only fleet-roster worker. It learns presence
// from worker.ready/worker.gone, probes existing workers with worker.health,
// publishes its own health probe, and never touches lifecycle.
func directDirectory(ctx builtin.BuildContext) builtin.Direct {
	id := builtin.DefaultDirectoryWorkerID
	pub := []event.PublishPattern{
		event.NewPublishPattern("request.*"),
		event.NewPublishPattern("worker.ready"),
		event.NewPublishPattern("worker.health"),
	}
	sub := []event.EventPattern{
		event.NewPattern("worker.ready"),
		event.NewPattern("worker.gone"),
	}
	build := func(port corebus.WorkerEgressPort) coreworker.ManagedWorker {
		return directory.New(directory.Config{ID: id, Bus: port, Params: nil})
	}
	return builtin.Direct{
		ID:             id,
		Type:           "directory",
		Protected:      true,
		PublishAllow:   pub,
		SubscribeAllow: sub,
		Spec: runtimeSpec(ctx, coreworker.WorkerManifest{
			ID:          id,
			Type:        "directory",
			Description: "Read-only fleet roster: search workers by id, type, description and announced contract.",
		}, false, directConnect(ctx, id), build),
	}
}
