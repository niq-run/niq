package workspace

import (
	"fmt"
	"sort"
	"strings"
)

// registerReadme declares the generic worker.readme capability: the guide
// describes the tools this backend actually provides, the path boundary, and
// the current mounts/mode.
func (w *WorkspaceWorker) registerReadme() {
	w.RegisterReadme(
		"Read this worker's usage guide: its file and shell tools, path boundaries, "+
			"mount/mode controls, and current mounts.",
		w.readmeText, nil)
}

// readmeText is the guide plus the worker's live mounts, mode and tool set.
func (w *WorkspaceWorker) readmeText() string {
	var mounts []string
	if mm, ok := w.backend.(MountManager); ok {
		mounts = mm.Mounts()
	}
	w.mu.Lock()
	mode := modeName(w.mode)
	tools := make([]string, 0, len(w.handlers))
	for name := range w.handlers {
		tools = append(tools, name)
	}
	w.mu.Unlock()
	sort.Strings(tools)

	mountList := "(none)"
	primary := "(none)"
	if len(mounts) > 0 {
		mountList = strings.Join(mounts, ", ")
		primary = mounts[0]
	}
	approver := w.approverID()
	if approver == "" {
		approver = "none (escapes fail immediately; mount.add applies directly)"
	}
	toolList := "(none)"
	if len(tools) > 0 {
		toolList = strings.Join(tools, ", ")
	}

	return fmt.Sprintf(
		"%s\n\n## Current\n\n- mode: %s\n- mounts: %s\n- primary mount: %s\n- approver: %s\n- tools available: %s\n- MCP servers: %s\n\n## Skills\n\n%s\n",
		workspaceReadme, mode, mountList, primary, approver, toolList, w.mcpSummary(), w.skillSummary())
}

// workspaceReadme is the agent-facing usage guide returned by worker.readme.
const workspaceReadme = `# workspace — files and shell

This worker is a filesystem and shell boundary: every path it touches must fall
inside one of its mounted directories. Use it to read, inspect and change the
project on disk, and to run commands there.

## Tools

File and search:
- read { path, offset?, limit? } — file content with line numbers.
- readImg { path } — an image file as a viewable image (png/jpeg/gif).
- write { path, content } — write a whole file, creating parents.
- edit { path, edits: [{old_text,new_text}] } — find-and-replace edits.
- ls { path? } — directory entries marked [file] / [dir].
- grep { pattern, path?, include?, exclude? } — recursive regex search.
- find { pattern, path? } — find paths by a name glob.
- bash { command, cwd?, timeout? } — run a shell command; returns exit code,
  stdout and stderr. Output is capped at 20KB (head + tail); a timeout kills the
  process and preserves the partial output.

Workspace skills:
- skills { query?, mount? } — list the skills (directories containing SKILL.md)
  inside the mounts, with name, description and path. Pass mount (a root from
  mount.list) to scan only that mounted directory. This returns metadata only;
  read the skill's path when a task matches its description.

Local (stdio) MCP servers:
- mcp.server.list {} — list configured local MCP servers (name, command, status,
  tool count).
- mcp.tool.list { server, refresh? } — list one server's tools (names and short
  descriptions only).
- mcp.tool.desc { server, tools: [...] } — fetch input/output schemas for the
  chosen tools.
- mcp.tool.call { server, tool, arguments } — invoke a tool on that server.
- mcp.server.add { name, command, args?, cwd?, env?, allowed_tools? } — add and
  persist a stdio server (starts it and lists its tools). Non-approver requests
  wait for the approver's consent; requires readwrite mode.
- mcp.server.update { name, ...fields } — change, reconnect and persist a server;
  same approval and mode rules as add.
- mcp.server.remove { name } — remove a server, terminate its process and
  persist.

Boundary and mode:
- mount.add { path } — mount an extra directory. A non-approver's request waits
  for approval; the approver's own request applies directly.
- mount.list {} — the current mount set (the first is the primary).
- mount.remove { path } — unmount; the last remaining mount cannot be removed.
- elicitation.response { request_id, action: accept|decline|cancel, note? } — the responder's answer to a
  pending elicitation.request; accepting mounts the path and retries the parked
  call. Only the request's approver (or the current one) may decide.
- approver.set { approver } — hand the approval role to another worker (e.g. a
  reason worker that decides out-of-mount requests itself). Only the current
  approver may reassign it; an empty approver disables the flow.
- mode.set { mode: "readwrite" | "readonly" } — readonly rejects write/edit/bash
  while keeping every tool declared and listening.

## Path rules

- Relative paths resolve against the primary (first) mount.
- Absolute paths are accepted when they fall inside any mounted directory.
- A path that escapes every mount fails; with an approver configured it becomes
  an elicitation.request, and once accepted that path is mounted and the call is
  retried. The request's payload carries a "reply" block with the exact answer
  (event, target, request_id, payload template) — an automated approver can
  decide from the request alone.
- The tool set can vary with the backend: only tools this backend supports are
  announced.

## Notes

- Skills live in the mounts as directories with a SKILL.md entry. Call 'skills'
  before a filesystem task to see whether a skill already covers it; do not
  assume an installed skill will be found without looking.
- Local MCP servers run as host subprocesses with host privileges: the mount
  boundary constrains files and cwd, not what the server process itself can
  reach. Adding/updating a server is privileged and approval-gated; calling MCP
  tools and starting servers require readwrite mode (read-only allows
  server.list and cached tool discovery only).
- A non-zero exit code from bash is a result, not a tool failure — read the exit
  code and stderr to decide what happened.
- mount.add / mount.remove / approver.set are configuration: they change this
  worker's declaration, so they survive a restart and a params edit sees them.
  mode.set rides the worker's state instead. All of them survive a restart.`

// ReadmeText is the static part of the workspace guide: tool names, the path
// boundary and the controls, without live mounts/mode. A reason worker bound to
// a workspace seeds it into its transcript, so it does not spend a discovery
// round learning the tools it was given.
const ReadmeText = workspaceReadme
