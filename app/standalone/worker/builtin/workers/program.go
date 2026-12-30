package workers

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/niq-run/niq/app/standalone/worker/builtin"
	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
	programpkg "github.com/niq-run/niq/core/itfs/program"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
	"github.com/niq-run/niq/core/workers/directory"
	programworker "github.com/niq-run/niq/core/workers/program"
	"github.com/niq-run/niq/core/workers/program/pgbackend"
	"github.com/niq-run/niq/core/workers/program/quickjsexec"
)

// directProgram builds the project programs data plane from the assembly's
// injected ProgramsRoot. The filesystem Store and in-process QuickJS Executor
// sit behind the worker as before; custom program roots are no longer a
// declarative worker parameter.
func directProgram(ctx builtin.BuildContext) (builtin.Direct, error) {
	id := builtin.DefaultProgramWorkerID
	root := ctx.ProgramsRoot
	if root == "" {
		return builtin.Direct{}, fmt.Errorf("program: programs root is not configured")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return builtin.Direct{}, fmt.Errorf("program: bad root: %w", err)
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return builtin.Direct{}, fmt.Errorf("program: create root: %w", err)
	}

	// Publish "*" because the script-program executor relays script-initiated
	// calls under this worker's identity; target validation lives in the
	// executor and the directory probe, not in this ACL.
	pub := []event.PublishPattern{
		event.NewPublishPattern("request.*"),
		event.NewPublishPattern("worker.ready"),
		event.NewPublishPattern("*"),
	}
	sub := []event.EventPattern{event.NewPattern("worker.health")}
	build := func(ch corebus.WorkerSideChannel) coreworker.ManagedWorker {
		return programworker.New(programworker.Config{
			ID:                 id,
			Bus:                ch,
			Backend:            programpkg.Compose(pgbackend.New(abs), quickjsexec.New(quickjsexec.Options{})),
			DirectoryProbeType: directory.TypeSearch,
		})
	}
	return builtin.Direct{
		ID:             id,
		Type:           "program",
		Protected:      true,
		PublishAllow:   pub,
		SubscribeAllow: sub,
		Spec: coreworker.SpawnSpec{
			Manifest: coreworker.WorkerManifest{
				ID:          id,
				Type:        "program",
				Description: "Project programs: filesystem store and in-process QuickJS script execution.",
			},
			Connect: directConnect(ctx, id),
			Build:   build,
		},
	}, nil
}
