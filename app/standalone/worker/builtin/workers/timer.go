package workers

import (
	"github.com/niq-run/niq/app/standalone/worker/builtin"
	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
	"github.com/niq-run/niq/core/workers/timer"
)

// directTimer builds the singleton scheduling worker. Durable timer state is
// checkpointed through the lifecycle manager and restored from the same
// workers/<id>/ state directory as before, so existing projects keep their
// armed timers.
func directTimer(ctx builtin.BuildContext) builtin.Direct {
	id := builtin.DefaultTimerWorkerID
	pub := []event.PublishPattern{
		event.NewPublishPattern("request.*"),
		event.NewPublishPattern("timer.timeout"),
		event.NewPublishPattern("worker.input"),
		event.NewPublishPattern("worker.retry"),
		event.NewPublishPattern("worker.ready"),
	}
	sub := []event.EventPattern{event.NewPattern("worker.health")}
	build := func(ch corebus.WorkerSideChannel) coreworker.ManagedWorker {
		return timer.New(timer.Config{
			ID:              id,
			Bus:             ch,
			Params:          nil,
			OnDurableChange: ctx.DurableSink(id),
		})
	}
	return builtin.Direct{
		ID:             id,
		Type:           "timer",
		Protected:      true,
		PublishAllow:   pub,
		SubscribeAllow: sub,
		Spec: coreworker.SpawnSpec{
			Manifest: coreworker.WorkerManifest{
				ID:          id,
				Type:        "timer",
				Description: "Timers and reminders: one-shot timeouts, delayed and absolute reminders, repeating timers, list and cancel.",
			},
			Connect: directConnect(ctx, id),
			Build:   build,
		},
	}
}
