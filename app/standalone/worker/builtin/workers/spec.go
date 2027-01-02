package workers

import (
	"github.com/niq-run/niq/app/standalone/worker/builtin"
	corebus "github.com/niq-run/niq/core/itfs/bus"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
)

// runtimeSpec picks the standalone internal runtime build path when the
// assembly injected its inbox dispatcher, and keeps the legacy direct-channel
// closure for isolated unit tests that construct a partial BuildContext.
func runtimeSpec(
	ctx builtin.BuildContext,
	manifest coreworker.WorkerManifest,
	lazy bool,
	connect func() (corebus.WorkerSideChannel, error),
	build func(corebus.EventSender) coreworker.ManagedWorker,
) coreworker.SpawnSpec {
	if ctx.WorkerRuntime != nil {
		id := manifest.ID
		return coreworker.SpawnSpec{
			Manifest:     manifest,
			LazyRestore:  lazy,
			BuildRuntime: func() coreworker.ManagedWorker { return build(ctx.EventSender(id)) },
		}
	}
	return coreworker.SpawnSpec{
		Manifest:    manifest,
		LazyRestore: lazy,
		Connect:     connect,
		Build: func(ch corebus.WorkerSideChannel) coreworker.ManagedWorker {
			return build(ch)
		},
	}
}
