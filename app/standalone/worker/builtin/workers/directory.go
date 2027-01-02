package workers

import (
	"github.com/niq-run/niq/app/standalone/worker/builtin"
	"github.com/niq-run/niq/app/standalone/worker/directoryregistry"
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
	var roster directory.RosterSource
	if ctx.Directory != nil {
		roster = directoryRoster{reg: ctx.Directory}
	}
	build := func(port coreworker.Outbox) coreworker.ManagedWorker {
		return directory.New(directory.Config{ID: id, Events: port, Roster: roster, Params: nil})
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

// directoryRoster adapts the local DirectoryRegistry to the DirectoryWorker's
// read-only roster view. It returns every profile with state; DirectoryWorker
// treats active/running as present and other states as authoritative absence,
// while legacy external workers without profiles are filled from bus presence.
type directoryRoster struct {
	reg *directoryregistry.Registry
}

func (r directoryRoster) Roster() []directory.Record {
	if r.reg == nil {
		return nil
	}
	profiles := r.reg.Profiles()
	out := make([]directory.Record, 0, len(profiles))
	for _, p := range profiles {
		out = append(out, directory.Record{
			WorkerID:    p.WorkerID,
			Type:        p.Type,
			Description: p.Description,
			State:       p.State,
		})
	}
	return out
}
