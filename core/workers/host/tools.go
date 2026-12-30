package host

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/itfs/worker"
	"github.com/niq-run/niq/core/kit/baseworker"
)

// The host worker's tools, each its own event type.
const (
	TypeSpawn   event.EventType = "spawn"
	TypeSuspend event.EventType = "suspend"
	TypeResume  event.EventType = "resume"
	TypeRestart event.EventType = "restart"
	TypeDestroy event.EventType = "destroy"
	// TypeUpdate edits a worker's DECLARATION (display metadata and construction
	// params). It is not a lifecycle step: nothing is started or stopped, and a
	// params edit follows the worker into its next start.
	TypeUpdate event.EventType = "update"
	// TypeArchive moves a worker in or out of the archived set: one operation,
	// because "stop it, hide its declaration, drop its identity" is one intent.
	TypeArchive event.EventType = "archive"
)

// registerExtensions declares the host tools: each is an extension served by
// its own event type, announced to peers via AnnounceReady.
func (w *HostWorker) registerExtensions() {
	obj := func(props map[string]any) map[string]any {
		return map[string]any{"type": "object", "properties": props}
	}

	w.Register(baseworker.Extension{
		Event:       TypeSpawn,
		Response:    baseworker.ObjectSchema(map[string]any{"worker_id": map[string]any{"type": "string"}, "status": map[string]any{"type": "string", "enum": []string{"created"}}, "type": map[string]any{"type": "string"}, "placement": map[string]any{"type": "string"}}),
		Description: "Create a worker and start it immediately. `type` selects the kind (reason, workspace, mcp, ...); `placement` selects where it runs: in-process (default, host builds it), managed-process (host launches the command and supervises the OS process), or unmanaged-process (a third party dials in on its own; nothing is launched here). Type-specific construction arguments go in `params` — the same bag the declaration stores — and nothing else is accepted at the top level besides the fixed fields (type/id/placement/command/cwd/label/tags/description). For managed-process, every `params` key becomes a child environment variable. Parameters are validated per type: one the type does not read fails the call and the error lists what that type accepts. For a type's exact parameters, discover {\"cap\":[\"spawn.<type>\"]}.",
		Parameters: obj(map[string]any{
			"type": map[string]any{
				"type":        "string",
				"description": "Worker type label (reason, workspace, mcp, timer, ...). It names the identity and, for in-process placement, the builder to run.",
			},
			"id": map[string]any{
				"type":        "string",
				"description": "Optional worker ID. Builders may derive a default (e.g. workspace from path); the reply carries the id actually used.",
			},
			"placement": map[string]any{
				"type":        "string",
				"enum":        []string{"in-process", "managed-process", "unmanaged-process"},
				"description": "Where the worker runs. in-process (default): built by the host and runs inside the host process. managed-process: the host launches `command` as an OS process and supervises it (crash restart, start/stop). unmanaged-process: the third party starts itself and dials the bus; the host only declares it and issues a bus credential, which is NOT returned here.",
			},
			"command": map[string]any{
				"type":        "array",
				"description": "Required for placement=managed-process: argv of the process, e.g. [\"npx\",\"-y\",\"@modelcontextprotocol/server-filesystem\",\"/data\"]. Rejected for other placements.",
				"items":       map[string]any{"type": "string"},
			},
			"cwd": map[string]any{
				"type":        "string",
				"description": "Working directory for a managed-process child (must exist).",
			},
			"params": map[string]any{
				"type":        "object",
				"description": "Type-specific construction arguments, as this type's spawn contract defines them: the keys a reason worker reads (`programs`, `whoami`, `model`, …), a workspace's `mounts`/`path`/`approver`, an mcp's `servers`, and so on. An unknown key fails the call and the error lists what the type accepts. For managed-process every key becomes a child environment variable; unmanaged-process takes none.",
			},
			"tags": map[string]any{
				"type":        "array",
				"description": "Optional slash-path labels that group this worker in the WebUI selector (e.g. [\"ops/backup\", \"work\"]). Display metadata only; carried to the declaration so it can be found and filtered-by in the UI. A comma-separated string is also accepted.",
				"items":       map[string]any{"type": "string"},
			},
			"description": map[string]any{
				"type":        "string",
				"description": "Optional short note explaining what this worker is for. Display metadata only.",
			},
			"label": map[string]any{
				"type":        "string",
				"description": "Optional display name (备注名) shown in the WebUI in place of the worker id. Display metadata only; the id stays the identity on the bus.",
			},
		}),
	}, func(evt event.Event) {
		tc := baseworker.ParseToolCall(evt)
		result, err := w.handleSpawn(tc)
		w.reply(evt, result, err)
	})

	w.Register(baseworker.Extension{
		Event:       TypeSuspend,
		Response:    baseworker.ObjectSchema(map[string]any{"worker_id": map[string]any{"type": "string"}, "status": map[string]any{"type": "string", "enum": []string{"suspended"}}}),
		Description: "Suspend a running worker: an in-process worker is snapshotted, stopped and its bus connection released; a managed-process worker's OS process is stopped (it persists its own state). The worker stays declared and can be resumed.",
		Parameters: obj(map[string]any{
			"worker_id": map[string]any{
				"type":        "string",
				"description": "ID of the worker to suspend.",
			},
		}),
	}, func(evt event.Event) {
		tc := baseworker.ParseToolCall(evt)
		result, err := w.handleSuspend(tc)
		w.reply(evt, result, err)
	})

	w.Register(baseworker.Extension{
		Event:       TypeResume,
		Response:    baseworker.ObjectSchema(map[string]any{"worker_id": map[string]any{"type": "string"}, "status": map[string]any{"type": "string", "enum": []string{"running"}}}),
		Description: "Resume a worker that is declared but not running: an in-process worker reconnects and restores its snapshot; a managed-process worker is relaunched; an unmanaged-process worker only gets its bus identity re-ensured (it starts itself).",
		Parameters: obj(map[string]any{
			"worker_id": map[string]any{
				"type":        "string",
				"description": "ID of the worker to resume.",
			},
		}),
	}, func(evt event.Event) {
		tc := baseworker.ParseToolCall(evt)
		result, err := w.handleResume(tc)
		w.reply(evt, result, err)
	})

	w.Register(baseworker.Extension{
		Event:       TypeRestart,
		Response:    baseworker.ObjectSchema(map[string]any{"worker_id": map[string]any{"type": "string"}, "status": map[string]any{"type": "string", "enum": []string{"running"}}}),
		Description: "Restart a worker from its declaration. Construction params follow the declaration edit; what the worker itself persisted survives (an in-process worker's snapshot, a managed-process worker's own state directory).",
		Parameters: obj(map[string]any{
			"worker_id": map[string]any{
				"type":        "string",
				"description": "ID of the worker to restart.",
			},
		}),
	}, func(evt event.Event) {
		tc := baseworker.ParseToolCall(evt)
		result, err := w.handleRestart(tc)
		w.reply(evt, result, err)
	})

	w.Register(baseworker.Extension{
		Event:       TypeDestroy,
		Response:    baseworker.ObjectSchema(map[string]any{"worker_id": map[string]any{"type": "string"}, "status": map[string]any{"type": "string", "enum": []string{"destroyed"}}}),
		Description: "Destroy a worker: stop it, delete its declaration, its persisted state, its bus connection and its identity. This is irreversible. The removal happens immediately.",
		Parameters: obj(map[string]any{
			"worker_id": map[string]any{
				"type":        "string",
				"description": "ID of the worker to destroy.",
			},
		}),
	}, func(evt event.Event) {
		tc := baseworker.ParseToolCall(evt)
		result, err := w.handleDestroy(tc)
		w.reply(evt, result, err)
	})

	w.Register(baseworker.Extension{
		Event:       TypeUpdate,
		Response:    baseworker.ObjectSchema(map[string]any{"worker_id": map[string]any{"type": "string"}, "status": map[string]any{"type": "string", "enum": []string{"updated"}}}),
		Description: "Edit a worker's declaration without touching its runtime state. `label`/`tags`/`description` are display metadata (cosmetic, visible immediately). `params` MERGES into the worker's construction params: only the given keys change, and a null value clears that key, so naming one field never clobbers the rest. Params take effect on the worker's NEXT start (they are build input; use restart to apply them now). Bus ACL is not editable here: publish/subscribe grants belong to the bus identity layer, not to a worker's lifecycle.",
		Parameters: obj(map[string]any{
			"worker_id": map[string]any{
				"type":        "string",
				"description": "ID of the worker to edit.",
			},
			"label": map[string]any{
				"type":        "string",
				"description": "Display name shown in place of the worker id. Display metadata only.",
			},
			"tags": map[string]any{
				"type":        "array",
				"description": "Slash-path labels that group this worker in the UI. Replaces the whole set; an empty list clears it. Omit to leave it unchanged.",
				"items":       map[string]any{"type": "string"},
			},
			"description": map[string]any{
				"type":        "string",
				"description": "Short note explaining what this worker is for. Display metadata only.",
			},
			"params": map[string]any{
				"type":        "object",
				"description": "Merge into the construction params of the worker's type. Only the given keys change; a null value clears that key. Applied on the next start.",
			},
		}),
	}, func(evt event.Event) {
		tc := baseworker.ParseToolCall(evt)
		result, err := w.handleUpdate(tc)
		w.reply(evt, result, err)
	})

	w.Register(baseworker.Extension{
		Event:       TypeArchive,
		Response:    baseworker.ObjectSchema(map[string]any{"worker_id": map[string]any{"type": "string"}, "archived": map[string]any{"type": "boolean"}}),
		Description: "Move a worker in or out of the archived set. Archiving stops a live worker (an in-process one is snapshotted first) and drops its bus identity, but KEEPS its declaration in workers.archived.json so it can be restored unchanged. Unarchiving moves the declaration back and starts the worker again. Not a delete: use destroy for that.",
		Parameters: obj(map[string]any{
			"worker_id": map[string]any{
				"type":        "string",
				"description": "ID of the worker to archive or restore.",
			},
			"archived": map[string]any{
				"type":        "boolean",
				"description": "true archives the worker; false restores it.",
			},
		}),
	}, func(evt event.Event) {
		tc := baseworker.ParseToolCall(evt)
		result, err := w.handleArchive(tc)
		w.reply(evt, result, err)
	})

}

// reply answers a tool invocation with request.completed / request.failed.
func (w *HostWorker) reply(evt event.Event, result any, err error) {
	if err != nil {
		w.ReplyFailed(evt.WorkerId, evt.RequestId, err.Error(), evt.TraceID)
		return
	}
	w.ReplyCompleted(evt.WorkerId, evt.RequestId, result, evt.TraceID)
}

// liftDisplayMeta strips the display-only spawn arguments (label / tags /
// description) out of the construction params and returns them, so builders
// never see them. They travel on typed fields and land in the project manifest
// for the WebUI selector/filter; the params map is mutated in place
// and keeps every type-specific key.
func liftDisplayMeta(args map[string]any) (label string, tags []string, desc string) {
	label = strings.TrimSpace(baseworker.ArgString(args, "label"))
	tags = baseworker.ArgStrings(args, "tags")
	desc = baseworker.ArgString(args, "description")
	delete(args, "label")
	if tags != nil {
		delete(args, "tags")
	}
	if desc != "" {
		delete(args, "description")
	}
	return label, tags, desc
}

// liftPlacement strips the placement/launch arguments out of the params map:
// they describe HOW the worker runs, not what type it is, so a builder must
// never see them.
// liftACL pulls the optional publish/subscriptions grants out of the spawn
// args. They are identity data, not construction params.
func liftACL(args map[string]any) (pub []event.PublishPattern, sub []event.EventPattern) {
	if raw, ok := args["publish"]; ok {
		b, _ := json.Marshal(raw)
		_ = json.Unmarshal(b, &pub)
		delete(args, "publish")
	}
	if raw, ok := args["subscriptions"]; ok {
		b, _ := json.Marshal(raw)
		_ = json.Unmarshal(b, &sub)
		delete(args, "subscriptions")
	}
	return pub, sub
}

func liftPlacement(args map[string]any) (placement worker.Placement, command []string, cwd string) {
	placement = worker.Placement(strings.TrimSpace(baseworker.ArgString(args, "placement")))
	command = baseworker.ArgStrings(args, "command")
	cwd = baseworker.ArgString(args, "cwd")
	delete(args, "placement")
	delete(args, "command")
	delete(args, "cwd")
	return placement, command, cwd
}

func (w *HostWorker) handleSpawn(tc baseworker.ToolCall) (any, error) {
	typ := baseworker.ArgString(tc.Args, "type")
	if typ == "" {
		return "", fmt.Errorf("type is required")
	}
	id := baseworker.ArgString(tc.Args, "id")
	// type/id are identity fields, not construction params. The manifest carries
	// them; a builder must not see them inside params (and a managed-process
	// child must not receive them as env).
	delete(tc.Args, "type")
	delete(tc.Args, "id")

	label, tags, desc := liftDisplayMeta(tc.Args)
	placement, command, cwd := liftPlacement(tc.Args)
	publish, subscribe := liftACL(tc.Args)
	ephemeral, _ := tc.Args["ephemeral"].(bool)
	delete(tc.Args, "ephemeral")
	acceptFrom := baseworker.ArgStrings(tc.Args, "accept_from")
	delete(tc.Args, "accept_from")
	params, err := takeParams(tc.Args)
	if err != nil {
		return "", err
	}
	// Anything left is neither a control field nor inside `params`. Reject it:
	// accepting it would look like a successful spawn that initialised nothing.
	if len(tc.Args) > 0 {
		return "", fmt.Errorf("unknown spawn field(s) %s: type-specific arguments go in \"params\"", quotedKeys(tc.Args))
	}
	if err := w.validateSpawnParams(typ, params); err != nil {
		return "", err
	}

	manifest := worker.WorkerManifest{
		ID:          id,
		Type:        typ,
		Params:      params,
		Label:       label,
		Tags:        tags,
		Description: desc,
		Placement:   placement,
		Command:     command,
		Cwd:         cwd,
	}
	opts := worker.CreateOptions{
		Identity: worker.IdentitySeed{
			PublishAllow:   publish,
			SubscribeAllow: subscribe,
			AcceptFrom:     acceptFrom,
		},
		Ephemeral: ephemeral,
	}
	info, err := w.manifest.Create(context.Background(), manifest, opts)
	if err != nil {
		return "", err
	}
	if _, err := w.lifecycle.EnsureActive(context.Background(), info.ID, worker.WakeReason{Kind: worker.WakeControl, Note: "spawn"}); err != nil {
		// Roll back the declaration so a failed spawn does not leave a dead worker.
		_ = w.manifest.Delete(context.Background(), info.ID)
		return "", err
	}
	return map[string]any{
		"worker_id": info.ID,
		"status":    "created",
		"type":      info.Type,
		"placement": string(info.Placement),
	}, nil
}

// takeParams pulls the type-specific construction arguments out of a spawn
// request. They live in one `params` object — the same bag the declaration, the
// update tool and the create form use — so a parameter can never shadow a
// control field like `placement` or `cwd`, and a flat caller is caught rather
// than silently spawning a worker that ignored its arguments.
func takeParams(args map[string]any) (map[string]any, error) {
	raw, ok := args["params"]
	if !ok {
		return nil, nil
	}
	delete(args, "params")
	params, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("params must be an object, got %T", raw)
	}
	return params, nil
}

// quotedKeys renders a request's leftover fields for an error message.
func quotedKeys(m map[string]any) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	quoted := make([]string, len(keys))
	for i, k := range keys {
		quoted[i] = fmt.Sprintf("%q", k)
	}
	return strings.Join(quoted, ", ")
}

// workerIDArg pulls the target id out of a lifecycle call.
func workerIDArg(tc baseworker.ToolCall) (string, error) {
	id := baseworker.ArgString(tc.Args, "worker_id")
	if id == "" {
		return "", fmt.Errorf("worker_id is required")
	}
	return id, nil
}

func (w *HostWorker) handleSuspend(tc baseworker.ToolCall) (any, error) {
	id, err := workerIDArg(tc)
	if err != nil {
		return "", err
	}
	if err := w.lifecycle.Suspend(context.Background(), id); err != nil {
		return "", err
	}
	return map[string]any{"worker_id": id, "status": "suspended"}, nil
}

func (w *HostWorker) handleResume(tc baseworker.ToolCall) (any, error) {
	id, err := workerIDArg(tc)
	if err != nil {
		return "", err
	}
	if err := w.lifecycle.Resume(context.Background(), id); err != nil {
		return "", err
	}
	return map[string]any{"worker_id": id, "status": "running"}, nil
}

func (w *HostWorker) handleDestroy(tc baseworker.ToolCall) (any, error) {
	id, err := workerIDArg(tc)
	if err != nil {
		return "", err
	}
	if w.manifest.Protected(id) {
		return "", fmt.Errorf("worker %s is protected and cannot be destroyed", id)
	}
	if err := w.lifecycle.Destroy(context.Background(), id); err != nil {
		return "", err
	}
	if err := w.manifest.Delete(context.Background(), id); err != nil {
		return "", err
	}
	return map[string]any{"worker_id": id, "status": "destroyed"}, nil
}

func (w *HostWorker) handleRestart(tc baseworker.ToolCall) (any, error) {
	id, err := workerIDArg(tc)
	if err != nil {
		return "", err
	}
	if err := w.lifecycle.Restart(context.Background(), id); err != nil {
		return "", err
	}
	return map[string]any{"worker_id": id, "status": "running"}, nil
}

func (w *HostWorker) handleUpdate(tc baseworker.ToolCall) (any, error) {
	id, err := workerIDArg(tc)
	if err != nil {
		return "", err
	}
	// A patch field counts as "given" only when the caller actually sent it:
	// an omitted key leaves that part of the manifest alone, while an empty
	// string / list / object clears it.
	patch := worker.WorkerPatch{}
	if v, ok := tc.Args["label"]; ok {
		s, _ := v.(string)
		patch.Label = &s
	}
	if v, ok := tc.Args["description"]; ok {
		s, _ := v.(string)
		patch.Description = &s
	}
	if v, ok := tc.Args["tags"]; ok {
		patch.Tags = baseworker.ArgStrings(map[string]any{"tags": v}, "tags")
		if patch.Tags == nil {
			patch.Tags = []string{}
		}
	}
	if v, ok := tc.Args["params"]; ok {
		m, _ := v.(map[string]any)
		if m == nil {
			m = map[string]any{}
		}
		patch.Params = m
	}
	if _, err := w.manifest.Update(context.Background(), id, patch); err != nil {
		return "", err
	}
	return map[string]any{"worker_id": id, "status": "updated"}, nil
}

func (w *HostWorker) handleArchive(tc baseworker.ToolCall) (any, error) {
	id, err := workerIDArg(tc)
	if err != nil {
		return "", err
	}
	archived, _ := tc.Args["archived"].(bool)
	if w.manifest.Protected(id) {
		return "", fmt.Errorf("worker %s is protected and cannot be archived", id)
	}
	if archived {
		if err := w.lifecycle.Deactivate(context.Background(), id); err != nil {
			return "", err
		}
	}
	if err := w.manifest.Archive(context.Background(), id, archived); err != nil {
		return "", err
	}
	if !archived {
		if _, err := w.lifecycle.EnsureActive(context.Background(), id, worker.WakeReason{Kind: worker.WakeRestore, Note: "unarchive"}); err != nil {
			return "", err
		}
	}
	return map[string]any{"worker_id": id, "archived": archived}, nil
}
