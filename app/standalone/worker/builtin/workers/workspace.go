package workers

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/niq-run/niq/app/standalone/helper"
	"github.com/niq-run/niq/app/standalone/worker/builtin"
	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
	wsbackend "github.com/niq-run/niq/core/kit/wsbackend"
	"github.com/niq-run/niq/core/workers/workspace"
)

// isUnder reports whether path is dir itself or lies beneath it, comparing
// path components so /a/proj does not match /a/project2.
func isUnder(path, dir string) bool {
	path = filepath.Clean(path)
	dir = filepath.Clean(dir)
	if path == dir {
		return true
	}
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !filepath.IsAbs(rel) && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// ── workspace ──

func buildWorkspaceSpec(ctx builtin.BuildContext, cfg coreworker.WorkerManifest) (coreworker.SpawnSpec, error) {
	p := cfg.Params
	mounts, err := parseMountsParam(p)
	if err != nil {
		return coreworker.SpawnSpec{}, err
	}
	if len(mounts) == 0 {
		return coreworker.SpawnSpec{}, fmt.Errorf("workspace: at least one mount is required")
	}
	// Use the id passed in from the project/config definition. Only fall back to
	// a path-derived id when none was given (bare workspace).
	id := cfg.ID
	if id == "" {
		id = "ws-" + helper.SafeName(mounts[0])
	}
	approver := approverParam(p)
	mcpServers, err := workspace.ParseMCPServersParam(p)
	if err != nil {
		return coreworker.SpawnSpec{}, fmt.Errorf("workspace: %w", err)
	}
	params := p
	params["mounts"] = mounts
	params["approver"] = approver
	cfg.ID = id
	cfg.Params = params

	// PublishAllow: the workspace replies to tool calls (request.*), asks its
	// approver to expand the boundary (elicitation.request), and announces
	// presence. SubscribeAllow: worker.discover, so the workspace re-announces
	// its tools to joiners. Tool calls arrive directed; the workspace consumes
	// no other broadcasts.
	connect := specConnect(ctx, id, "workspace")
	build := func(ch corebus.WorkerSideChannel) coreworker.ManagedWorker {
		// The default mount ({project}/workspace) is seeded from a template but
		// never created on disk, so project-owned mounts are created before the
		// backend uses them as a bash cwd — otherwise commands fail with a
		// confusing "fork/exec /bin/sh: no such file or directory" from the chdir
		// step. External mounts (e.g. ~/.agents) are used when they exist but are
		// never created just by being mounted: mounting grants scope, not
		// existence, and a mount to a user's home must not seed it.
		projectDir := ""
		if ctx.ProgramsRoot != "" {
			projectDir = filepath.Dir(ctx.ProgramsRoot)
		}
		for _, m := range mounts {
			if projectDir != "" && !isUnder(m, projectDir) {
				continue
			}
			if err := os.MkdirAll(m, 0o755); err != nil {
				log.Printf("[project] workspace %s: create mount %q: %v", id, m, err)
			}
		}
		return workspace.New(workspace.Config{
			ID:         id,
			Bus:        ch,
			Backend:    wsbackend.NewEmbeddedBackend(mounts),
			Approver:   approver,
			MCPServers: mcpServers,
			// The mount set and the approval role are configuration: a runtime
			// mount.add / mount.remove / approver.set patches params.mounts /
			// params.approver, so the declaration and the live worker stay one
			// source of truth (the same arrangement as the reason worker's
			// provider switch and programs).
			PatchConfig: ctx.ConfigPatch(id),
			// The mode and the parked approvals still ride the state snapshot.
			OnDurableChange: func() {
				if err := ctx.Manager.Checkpoint(id); err != nil {
					log.Printf("[project] checkpoint %s: %v", id, err)
				}
			},
		})
	}
	cfg.Type = "workspace"
	return coreworker.SpawnSpec{
		Manifest: cfg,
		Connect:  connect,
		Build:    build,
	}, nil
}

// approverParam resolves a workspace's approval role from its params. The key
// absent means "the default", the human's user worker; the key present and
// empty is a decision the approver.set event persists verbatim — the flow is
// off, and a restart must not quietly turn it back on.
func approverParam(p map[string]any) string {
	if v, present := p["approver"]; present {
		s, _ := v.(string)
		return s
	}
	return builtin.DefaultUserWorkerID
}

// ── spawn contract ──
var spawnParamsWorkspace = []builtin.ParamSpec{{Name: "mounts"}, {Name: "path"}, {Name: "approver"}, {Name: "mcp_servers"}}

func workspaceIdentitySeed() corebus.IdentitySeed {
	// The workspace replies to tool calls (request.*), asks its approver to
	// expand the boundary (elicitation.request), and announces presence. Tool
	// calls arrive directed; it consumes only the worker health broadcast.
	return corebus.IdentitySeed{
		PublishAllow: []event.PublishPattern{
			event.NewPublishPattern("request.*"),
			event.NewPublishPattern("worker.ready"),
			event.NewPublishPattern(event.TypeElicitationRequest),
		},
		SubscribeAllow: []event.EventPattern{event.NewPattern("worker.health")},
	}
}

func registerWorkspace(ctx builtin.BuildContext, reg *builtin.Registry) {
	reg.RegisterType("workspace", spawnParamsWorkspace, ctx, workspaceIdentitySeed(), buildWorkspaceSpec)
}
