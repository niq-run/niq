package workspace

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sort"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/itfs/worker"
	"github.com/niq-run/niq/core/kit/baseworker"
	backend "github.com/niq-run/niq/core/kit/wsbackend"
)

// buildHandlers probes the backend's low-level interfaces and assembles
// tool handlers using backend helper functions. The worker checks what the
// backend can do and registers accordingly.
// maxBashTimeoutSec is the global hard cap on the bash tool's timeout
// argument: no caller can run a command longer than this, whatever they pass.
const maxBashTimeoutSec = 300 // 5 minutes

// defaultBashTimeoutSec is applied when a bash call does not pass a timeout.
// A caller can override it per-call (capped at maxBashTimeoutSec) or pass 0
// to disable the timeout entirely.
const defaultBashTimeoutSec = 30

type toolSpec struct {
	desc   string
	params map[string]any
	// resp documents the reply shape (the capability's Response half), so a
	// caller — or a PTC script written before the call — knows what it gets.
	resp map[string]any
}

var toolSpecs = map[string]toolSpec{
	"read": {
		resp: baseworker.StringSchema("file content with line numbers"),
		desc: "Read the contents of a file within the workspace. Returns content with line numbers. Supports offset/limit pagination for large files.",
		params: map[string]any{"type": "object", "properties": map[string]any{
			"path":   map[string]any{"type": "string", "description": "Path to the file. Relative paths resolve against the primary mount (the first mount); absolute paths are accepted when they fall inside any mounted directory."},
			"offset": map[string]any{"type": "integer", "description": "1-indexed line number to start reading from. Defaults to 1."},
			"limit":  map[string]any{"type": "integer", "description": "Maximum number of lines to read. Defaults to 2000."},
		}, "required": []any{"path"}},
	},
	"readImg": {
		resp: baseworker.ObjectSchema(map[string]any{"content": baseworker.ArraySchema(baseworker.ObjectSchema(map[string]any{"type": map[string]any{"type": "string", "enum": []string{"image"}}, "mime": map[string]any{"type": "string"}, "data": map[string]any{"type": "string", "description": "bare base64 (no data: prefix)"}}))}),
		desc: "Read an image file within the workspace and return it to the model as a viewable image (not text). Supports png/jpeg/gif; the long edge is capped at 1568px and the image is re-encoded, so it is a normalized snapshot rather than a byte-exact copy. Use this to let the model see screenshots, UI mockups, diagrams, and charts.",
		params: map[string]any{"type": "object", "properties": map[string]any{
			"path": map[string]any{"type": "string", "description": "Path to the image. Relative paths resolve against the primary mount (the first mount); absolute paths are accepted when they fall inside any mounted directory."},
		}, "required": []any{"path"}},
	},
	"write": {
		resp: baseworker.StringSchema("confirmation that the file was written"),
		desc: "Write content to a file within the workspace. Overwrites the entire file. Creates parent directories if needed.",
		params: map[string]any{"type": "object", "properties": map[string]any{
			"path":    map[string]any{"type": "string", "description": "Path to the file. Relative paths resolve against the primary mount (the first mount); absolute paths are accepted when they fall inside any mounted directory."},
			"content": map[string]any{"type": "string", "description": "Full content to write to the file."},
		}, "required": []any{"path", "content"}},
	},
	"edit": {
		resp: baseworker.StringSchema("confirmation listing the applied edits"),
		desc: "Edit a file by applying one or more find-and-replace operations. Each edit specifies old_text and new_text. Uses fuzzy Unicode quote normalization as fallback.",
		params: map[string]any{"type": "object", "properties": map[string]any{
			"path": map[string]any{"type": "string", "description": "Path to the file. Relative paths resolve against the primary mount (the first mount); absolute paths are accepted when they fall inside any mounted directory."},
			"edits": map[string]any{"type": "array", "description": "Array of {old_text, new_text} objects to apply.", "items": map[string]any{
				"type": "object", "properties": map[string]any{
					"old_text": map[string]any{"type": "string", "description": "The exact text to find."},
					"new_text": map[string]any{"type": "string", "description": "The replacement text."},
				}, "required": []any{"old_text", "new_text"}},
			},
		}, "required": []any{"path", "edits"}},
	},
	"bash": {
		resp: baseworker.StringSchema("\"Exit code: <n>\\nSTDOUT:\\n<out>\\nSTDERR:\\n<err>\"; output over 20KB is truncated to head + tail; a timeout keeps the partial output and appends a notice"),
		desc: "Run a shell command within the workspace. Returns exit code, stdout, and stderr. Output larger than 20KB is truncated to its head and tail. On timeout the command is killed and the partial output is preserved alongside a timeout notice.",
		params: map[string]any{"type": "object", "properties": map[string]any{
			"command": map[string]any{"type": "string", "description": "The shell command to execute."},
			"cwd":     map[string]any{"type": "string", "description": "Working directory. Relative paths resolve against the primary mount (the first mount); absolute paths are accepted when they fall inside any mounted directory. Defaults to the primary mount."},
			"timeout": map[string]any{"type": "integer", "description": "Timeout in seconds (optional, defaults to 30, capped at 300; 0 disables the timeout)."},
		}, "required": []any{"command"}},
	},
	"grep": {
		resp: baseworker.StringSchema("matching lines as file:line:content"),
		desc: "Search files recursively using grep -rn. Returns file:line:content matches.",
		params: map[string]any{"type": "object", "properties": map[string]any{
			"pattern": map[string]any{"type": "string", "description": "Regex pattern to search for."},
			"path":    map[string]any{"type": "string", "description": "Directory to search. Defaults to the primary mount."},
			"include": map[string]any{"type": "string", "description": "File glob to include (e.g. *.go)."},
			"exclude": map[string]any{"type": "string", "description": "File glob to exclude (e.g. *_test.go)."},
		}, "required": []any{"pattern"}},
	},
	"find": {
		resp: baseworker.StringSchema("matching paths, one per line"),
		desc: "Find files by name glob using find -name.",
		params: map[string]any{"type": "object", "properties": map[string]any{
			"path":    map[string]any{"type": "string", "description": "Directory to search. Defaults to the primary mount."},
			"pattern": map[string]any{"type": "string", "description": "Filename glob pattern (e.g. *.go)."},
		}, "required": []any{"pattern"}},
	},
	"ls": {
		resp: baseworker.StringSchema("one entry per line, marked [file] or [dir]"),
		desc: "List directory contents. Returns a structured summary with entries marked as [file] or [dir].",
		params: map[string]any{"type": "object", "properties": map[string]any{
			"path": map[string]any{"type": "string", "description": "Directory to list. Defaults to the primary mount."},
		}},
	},
}

// SchemaDump renders the declared tool schemas as discover's detail entries:
// {event, desc, parameters, response}. A reason worker bound to this workspace
// seeds it into the transcript so it starts with the full contract, not just
// the prose guide.
func SchemaDump() []map[string]any {
	names := make([]string, 0, len(toolSpecs))
	for name := range toolSpecs {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]map[string]any, 0, len(names))
	for _, name := range names {
		spec := toolSpecs[name]
		entry := map[string]any{"event": name, "desc": spec.desc}
		if len(spec.params) > 0 {
			entry["parameters"] = spec.params
		}
		if len(spec.resp) > 0 {
			entry["response"] = spec.resp
		}
		out = append(out, entry)
	}
	// Skills is a discovery extension (skills.go), not a file tool, so it is not
	// in toolSpecs; include it here so a reason worker seeding this contract also
	// learns it exists.
	out = append(out, skillSchemaEntry())
	// Local stdio MCP discovery/management extensions (mcp.go), same reason.
	out = append(out, mcpSchemaEntries()...)
	return out
}

func (w *WorkspaceWorker) buildHandlers() {
	m := make(map[string]worker.ToolFunc)

	// ── File tools ──
	if fo, ok := w.backend.(backend.FileOperator); ok {
		m["read"] = func(ctx context.Context, args map[string]any) (any, error) {
			path, _ := args["path"].(string)
			if path == "" {
				return "", fmt.Errorf("path is required")
			}
			content, err := fo.Read(ctx, path, backend.GetIntArg(args, "offset", 0), backend.GetIntArg(args, "limit", 0))
			if err != nil {
				return "", err
			}
			return backend.FormatRead(path, content, args), nil
		}

		// readImg returns an image as a neutral `{content:[{type:image, mime,
		// data}]}` payload the reason worker decodes into a ContentImage block, so
		// the model actually sees the image. It resizes / re-encodes the bytes so
		// oversized or non-JPEG files don't blow up the token budget.
		m["readImg"] = func(ctx context.Context, args map[string]any) (any, error) {
			path, _ := args["path"].(string)
			if path == "" {
				return nil, errors.New("path is required")
			}
			raw, err := fo.ReadBinary(ctx, path)
			if err != nil {
				return nil, err
			}
			return readImagePayload(raw)
		}

		if w.mode != ModeReadOnly {
			m["write"] = func(ctx context.Context, args map[string]any) (any, error) {
				path, _ := args["path"].(string)
				content, _ := args["content"].(string)
				if path == "" {
					return "", fmt.Errorf("path is required")
				}
				if err := fo.Write(ctx, path, content); err != nil {
					return "", err
				}
				return fmt.Sprintf("wrote %d bytes to %s", len(content), path), nil
			}

			m["edit"] = func(ctx context.Context, args map[string]any) (any, error) {
				path, _ := args["path"].(string)
				if path == "" {
					return "", fmt.Errorf("path is required")
				}
				rawEdits, ok := args["edits"].([]any)
				if !ok || len(rawEdits) == 0 {
					return "", fmt.Errorf("edits is required and must be a non-empty array")
				}
				for i, raw := range rawEdits {
					em, ok := raw.(map[string]any)
					if !ok {
						return "", fmt.Errorf("edit[%d]: expected object", i)
					}
					oldText, _ := em["old_text"].(string)
					newText, _ := em["new_text"].(string)
					if oldText == "" {
						return "", fmt.Errorf("edit[%d]: old_text is required", i)
					}
					if err := fo.Edit(ctx, path, oldText, newText); err != nil {
						return "", fmt.Errorf("edit[%d]: %w", i, err)
					}
				}
				return fmt.Sprintf("applied %d edit(s) to %s", len(rawEdits), path), nil
			}
		}
	}

	// ── Bash ──
	if bo, ok := w.backend.(backend.BashOperator); ok && w.mode == ModeFull {
		m["bash"] = func(ctx context.Context, args map[string]any) (any, error) {
			command, _ := args["command"].(string)
			if command == "" {
				return "", fmt.Errorf("command is required")
			}
			cwd, _ := args["cwd"].(string)

			timeoutSec := backend.GetIntArg(args, "timeout", defaultBashTimeoutSec)
			if timeoutSec > maxBashTimeoutSec {
				timeoutSec = maxBashTimeoutSec
			}
			if timeoutSec > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, time.Duration(timeoutSec)*time.Second)
				defer cancel()
			}

			var result backend.BashResult
			var err error

			limits := backend.BashLimits{MaxBytes: backend.MaxBashBytes, MaxLines: backend.MaxBashLines}
			onUpdate := backend.OnUpdate(ctx)
			if onUpdate != nil {
				result, err = bo.BashStream(ctx, command, cwd, onUpdate, limits)
			} else {
				result, err = bo.Bash(ctx, command, cwd, limits)
			}
			if err != nil {
				// Interrupted before completion (timeout/cancel) is not an
				// execution failure: the command was killed, but the partial
				// output it already produced is still valuable — retain it
				// alongside a clear notice rather than returning a bare
				// context error.
				if errors.Is(err, context.DeadlineExceeded) {
					return fmt.Sprintf("command timed out after %ds and was killed (process group); partial output preserved:\n%s",
						timeoutSec, backend.FormatBash(result)), nil
				}
				if errors.Is(err, context.Canceled) {
					return "command was cancelled before completion; partial output preserved:\n" + backend.FormatBash(result), nil
				}
				return "", err
			}
			return backend.FormatBash(result), nil
		}
	}

	// ── Search tools ──
	if gop, ok := w.backend.(backend.GrepOperator); ok {
		m["grep"] = func(ctx context.Context, args map[string]any) (any, error) {
			pattern, _ := args["pattern"].(string)
			if pattern == "" {
				return "", fmt.Errorf("pattern is required")
			}
			path, _ := args["path"].(string)
			include, _ := args["include"].(string)
			exclude, _ := args["exclude"].(string)
			return gop.Grep(ctx, pattern, path, include, exclude)
		}
	}

	if fop, ok := w.backend.(backend.FindOperator); ok {
		m["find"] = func(ctx context.Context, args map[string]any) (any, error) {
			pattern, _ := args["pattern"].(string)
			if pattern == "" {
				return "", fmt.Errorf("pattern is required")
			}
			path, _ := args["path"].(string)
			return fop.Find(ctx, path, pattern)
		}
	}

	if dl, ok := w.backend.(backend.DirLister); ok {
		m["ls"] = func(ctx context.Context, args map[string]any) (any, error) {
			dirPath, _ := args["path"].(string)
			if dirPath == "" {
				dirPath = "."
			}
			entries, err := dl.List(ctx, dirPath)
			if err != nil {
				return "", err
			}
			return backend.FormatLs(entries), nil
		}
	}

	w.handlers = m
	w.registerExtensions()
}

// ── Bus publishing ──

func (w *WorkspaceWorker) publishCompleted(callerID, callID, toolName, result, traceID string) {
	evt := event.New(event.TypeRequestCompleted, w.ID(), map[string]any{
		"worker_id": callerID,
		"name":      toolName,
		"result":    result,
	})
	evt.RequestId = callID
	evt.TraceID = traceID
	_ = w.Channel.Send(context.Background(), evt, callerID)
	log.Printf("[workspace %s] completed %s", w.ID(), callID)
}

func (w *WorkspaceWorker) publishFailed(callerID, callID, toolName string, err error, traceID string) {
	evt := event.New(event.TypeRequestFailed, w.ID(), map[string]any{
		"worker_id": callerID,
		"name":      toolName,
		"error":     err.Error(),
	})
	evt.RequestId = callID
	evt.TraceID = traceID
	_ = w.Channel.Send(context.Background(), evt, callerID)
}

// registerExtensions declares each available workspace tool as an extension
// served by its own event type (the tool name), announced to peers via
// AnnounceReady. Only tools whose handler is present (the mode/backend
// supports them) are registered.
func (w *WorkspaceWorker) registerExtensions() {
	for name, sp := range toolSpecs {
		if _, ok := w.handlers[name]; !ok {
			continue
		}
		name := name
		w.Register(baseworker.Extension{Event: event.EventType(name), Description: sp.desc, Parameters: sp.params, Response: sp.resp}, func(evt event.Event) {
			tc := baseworker.ParseToolCall(evt)
			// Every tool runs on its own goroutine: none of them may stall the
			// worker's single event loop, and concurrent tool calls execute in
			// parallel. bash/grep/find spawn subprocesses (bash is essentially a
			// sh -c "grep ..."), so this matters for them; the rest are fast local
			// I/O but async costs nothing and keeps dispatch uniform. The worker
			// and backend are safe for concurrent calls (guarded by w.mu / the
			// backend's per-path locks; replies go through a thread-safe channel
			// send).
			go w.dispatchHandler(w.callContext(), tc)
		})
	}

	w.registerMountExtensions()
	w.registerModeExtension()
	w.registerSkillsExtension()
	w.registerMCPExtensions()
	w.registerApproverExtension()
	w.registerElicitationResponseExtension()
	w.registerReadme()
}

func workspaceArgShape(args map[string]any) []string {
	if len(args) == 0 {
		return nil
	}
	keys := make([]string, 0, len(args))
	for k := range args {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		switch v := args[k].(type) {
		case nil:
			out = append(out, k+"=null")
		case string:
			out = append(out, fmt.Sprintf("%s=string(%d)", k, len(v)))
		default:
			out = append(out, fmt.Sprintf("%s=%T", k, v))
		}
	}
	return out
}

// dispatchHandler serves a tool call through the registered handler map.
// Two dispatch-time gates run before the handler: read-only mode rejects the
// mutating tools (they stay registered and listening — the error says why),
// and a boundary escape is converted into an approval request instead of a
// plain failure.
func (w *WorkspaceWorker) dispatchHandler(ctx context.Context, tc baseworker.ToolCall) {
	handler, ok := w.handlers[tc.Name]
	if !ok {
		w.ReplyFailed(tc.CallerID, tc.CallID, "unknown tool: "+tc.Name, tc.TraceID)
		return
	}
	w.mu.Lock()
	readOnly := w.mode == ModeReadOnly
	w.mu.Unlock()
	if readOnly && mutatingTools[tc.Name] {
		w.ReplyFailed(tc.CallerID, tc.CallID,
			"read-only mode: "+tc.Name+" is not allowed (switch back with mode.set)", tc.TraceID)
		return
	}
	callCtx := ctx
	var active *activeToolCall
	if tc.CallID != "" {
		var cancel context.CancelFunc
		callCtx, cancel = context.WithCancel(ctx)
		active = w.trackActiveCall(tc.CallID, cancel, tc.CallerID, tc.TraceID, tc.Name)
		defer func() {
			w.untrackActiveCall(tc.CallID)
			cancel()
		}()
	}
	if tc.Name == "bash" && tc.CallerID != "" {
		reporter := newBashProgressReporter(w, tc, w.effectiveBashProgressWindow())
		callCtx = backend.WithOnUpdate(callCtx, reporter.Add)
		defer reporter.Close()
	}
	result, err := handler(callCtx, tc.Args)
	if active != nil && active.wasCanceled() {
		payload := map[string]any{"status": "canceled"}
		if err != nil {
			payload["error"] = err.Error()
		} else if result != nil {
			payload["result"] = result
		}
		w.ReplyCanceled(tc.CallerID, tc.CallID, payload, tc.TraceID)
		return
	}
	if err != nil {
		var esc *backend.EscapeError
		if errors.As(err, &esc) {
			w.requestApproval(ctx, tc, esc.Path)
			return
		}
		log.Printf("[workspace %s] %s failed: %v (args=%d shape=%v)", w.ID(), tc.Name, err, len(tc.Args), workspaceArgShape(tc.Args))
		w.ReplyFailed(tc.CallerID, tc.CallID, err.Error(), tc.TraceID)
		return
	}
	w.ReplyCompleted(tc.CallerID, tc.CallID, result, tc.TraceID)
}
