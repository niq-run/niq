package workers

import (
	"github.com/niq-run/niq/app/standalone/worker/builtin"
	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
	"github.com/niq-run/niq/core/workers/history"
)

// directHistory builds the project event-history worker around the injected
// event store. Its list-size knobs use the worker defaults; project history is
// an infrastructure singleton rather than a per-project declaration.
func directHistory(ctx builtin.BuildContext) builtin.Direct {
	id := builtin.DefaultHistoryWorkerID
	pub := []event.PublishPattern{
		event.NewPublishPattern("request.*"),
		event.NewPublishPattern("worker.ready"),
	}
	sub := []event.EventPattern{event.NewPattern("worker.health")}
	build := func(ch corebus.WorkerSideChannel) coreworker.ManagedWorker {
		return history.New(history.Config{
			ID:    id,
			Bus:   ch,
			Store: ctx.EventStore,
		})
	}
	return builtin.Direct{
		ID:             id,
		Type:           "history",
		Protected:      true,
		PublishAllow:   pub,
		SubscribeAllow: sub,
		Spec: coreworker.SpawnSpec{
			Manifest: coreworker.WorkerManifest{
				ID:          id,
				Type:        "history",
				Description: "Project event history: query and read persisted events from the bus store.",
			},
			Connect: directConnect(ctx, id),
			Build:   build,
		},
	}
}
