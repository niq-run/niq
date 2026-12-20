package mcp

import (
	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/kit/baseworker"
)

// registerNotes attaches the optional prose that discover({"cap": ...})
// renders as "notes". Every event gets a static usage guide: the way an MCP
// event is used does not depend on which server or tool is involved.
func (w *Worker) registerNotes() {
	w.RegisterCapabilityNotes(map[event.EventType]baseworker.CapabilityNoteFunc{
		EvtServerList:              staticNote(serverListHelp),
		EvtServerAdd:               staticNote(serverAddHelp),
		EvtServerRemove:            staticNote(serverRemoveHelp),
		EvtServerUpdate:            staticNote(serverUpdateHelp),
		EvtToolList:                staticNote(toolListHelp),
		EvtToolDesc:                staticNote(toolDescHelp),
		EvtToolCall:                staticNote(toolCallHelp),
		EvtEventList:               staticNote(eventListHelp),
		EvtEventSubscribe:          staticNote(eventSubscribeHelp),
		EvtEventUnsubscribe:        staticNote(eventUnsubscribeHelp),
		EvtEventSubscriptions:      staticNote(eventSubscriptionsHelp),
		evtApproverSet:             staticNote(approverSetHelp),
		event.TypeApprovalDecision: staticNote(approvalDecisionHelp),
	})
}

// staticNote adapts a fixed usage guide to a CapabilityNoteFunc.
func staticNote(text string) baseworker.CapabilityNoteFunc {
	return func(map[string]any) string { return text }
}

const serverListHelp = `# mcp.server.list

List the remote MCP servers this worker fronts: name, url, protocol, status
(configured or connected), and cached tool count.

Request: {} — no arguments.

Start here when you do not know which servers are available, then:
- mcp.tool.list {server} — that server's tool names and short descriptions;
- mcp.tool.desc {server, tools: [...]} — the input/output schemas of the tools
  you name;
- mcp.tool.call {server, tool, arguments} — call one.`

const serverAddHelp = `# mcp.server.add

Add and connect a remote MCP server at runtime. The change is persisted and the
server's tools become callable; mcp.tool.list then shows them.

` + "```json" + `
{"name": "github", "url": "https://api.example.com/mcp", "protocol": "streamable-http", "headers": {"Authorization": "Bearer ${env://GITHUB_TOKEN}"}, "allowed_tools": ["search"]}
` + "```" + `

- name (required) and url (required) — identity and endpoint.
- protocol (optional) — remote transport.
- headers (optional) — values are credential references, not secrets: env://NAME /
  vault://NAME / file://PATH as the whole value, or inside a template such as
  "Bearer ${env://GITHUB_TOKEN}". Values are stored as declared; a missing
  reference is rejected when the declaration is written.
- allowed_tools (optional) — the allowlist for THIS server; empty = all of its
  tools.

Notes:
- The name must be unique; adding an existing name fails.
- Adding a server is privileged: it connects to an arbitrary URL and turns that
  server's tools into callable capabilities.
- An unreachable server rolls the add back and returns the connection error.`

const serverRemoveHelp = `# mcp.server.remove

Remove a configured server, disconnect it, and withdraw its tools. Persisted.

` + "```json" + `
{"name": "github"}
` + "```" + `

- name (required) — the server to remove. An unknown name fails.`

const serverUpdateHelp = `# mcp.server.update

Change a configured server's endpoint or credentials, reconnect it, and re-list
its tools. Persisted.

` + "```json" + `
{"name": "github", "url": "https://new.example.com/mcp", "headers": {"Authorization": "Bearer ${env://GITHUB_TOKEN}"}}
` + "```" + `

- name (required) — which server to update.
- url / protocol / headers / allowed_tools (optional) — only the fields you
  provide change; headers replace the previous map and allowed_tools replaces
  the previous list rather than merging.
- The server reconnects and its tool cache refreshes in the background.`

const toolListHelp = `# mcp.tool.list

List one server's tools: name and one-line description only. The schemas are
deliberately left out — a registry of fully described tools is often far too
large for a prompt. Fetch the ones you need with mcp.tool.desc (single or
batch).

` + "```json" + `
{"server": "<name from mcp.server.list>"}
` + "```" + `

## Workflow

1. mcp.server.list {} — which servers exist.
2. mcp.tool.list {server} — which tools it exposes.
3. mcp.tool.desc {server, tools: [...]} — how to call the tools you picked.
4. mcp.tool.call {server, tool, arguments} — call it.

## Notes

- Tools absent from this list are not callable; an allowed_tools allowlist may
  narrow the surface.
- The list is served from the worker's cache: it is fetched once per server and
  reused. Pass refresh: true to re-fetch, or use mcp.server.update (which
  refreshes it automatically).`

const toolDescHelp = `# mcp.tool.desc

Return the full definitions of the tools you name: name, description, input
JSON schema, and the declared output schema when the server publishes one. The
reply is an array in request order.

` + "```json" + `
{"server": "<name from mcp.server.list>", "tools": ["search", "fetch_content"]}
` + "```" + `

## Notes

- Describe only the tools you are about to call, not the whole registry.
- A name that is unknown or filtered out by an allowed_tools allowlist appears
  in its slot as {"name": "<name>", "error": "..."}; the other definitions are
  still returned, so check each item before using it.
- The definitions come from the cached tool list; a reconnect or
  mcp.server.update refreshes it.`

const eventListHelp = `# mcp.event.list

List the event types one remote MCP server offers through the MCP Events
extension (requires protocol 2026-07-28+ and server capability
io.modelcontextprotocol/events).

` + "```json" + `
{"server": "<name from mcp.server.list>"}
` + "```" + `

Each row has name, delivery (subset of poll/push/webhook), optional title,
description, input_schema and payload_schema. mcp.event.subscribe currently
supports poll delivery only.`

const eventSubscribeHelp = `# mcp.event.subscribe

Subscribe to one remote event type for the CALLING worker using poll delivery.
Events are sent back as directed mcp.event notifications to the subscriber
(not broadcast), with payload {server, subscription_id, event_id, name,
timestamp, data, cursor} (and truncated:true on gaps).

` + "```json" + `
{"server": "github", "event": "pull_request.opened", "arguments": {"repo": "niq-run/niq"}}
` + "```" + `

- server / event (required) — from mcp.event.list; event must list "poll".
- arguments (optional) — subscription arguments matching input_schema.
- cursor (optional) — resume position; omitted/null starts from now.
- max_age_ms / max_events (optional) — passed through to events/poll.

The reply carries subscription_id; use mcp.event.unsubscribe to stop it.
Subscriptions are runtime state; a worker restart starts from now.`

const eventUnsubscribeHelp = `# mcp.event.unsubscribe

Cancel one of your event subscriptions and stop its poll loop.

` + "```json" + `
{"subscription_id": "sub_..."}
` + "```" + `

Only the worker that created the subscription may cancel it.`

const eventSubscriptionsHelp = `# mcp.event.subscriptions

List active event subscriptions, optionally filtered by server. Each row shows
subscription_id, server, event, subscriber, arguments, state, cursor,
truncated, last_error and last_poll_at.`

const approverSetHelp = `# approver.set

Hand the MCP elicitation approval role to another worker (persisted to
params.approver). The approver receives approval.request for server
elicitation/create and answers approval.decision.

` + "```json" + `
{"approver": "user"}
` + "```" + `

- Only the current approver may reassign it; no worker may make itself approver.
- An explicit empty approver disables the flow: elicitation requests are
  immediately declined.`

const approvalDecisionHelp = `# approval.decision

Decide a pending MCP elicitation approval (the request_id carried by the
approval.request reply block). Approved=true returns ElicitResult action=accept
to the remote server and the original MCP call retries; approved=false returns
decline.

` + "```json" + `
{"request_id": "evt_...", "approved": true, "content": {"ticket": "INC-42"}}
` + "```" + `

content is optional form data matching requested_schema (or action:
accept/decline/cancel to set the action explicitly). Only the approver that
received the request, or the current approver, may decide it.`

const toolCallHelp = `# mcp.tool.call

Call one tool on a remote MCP server.

` + "```json" + `
{"server": "github", "tool": "search_issues", "arguments": {"query": "open bugs"}}
` + "```" + `

- server — a name from mcp.server.list.
- tool — a tool name from mcp.tool.list for that server.
- arguments — an object matching the remote tool's input schema. Fetch it with
  mcp.tool.desc first (mcp.tool.list carries names and descriptions only).

## Notes

- The reply is the remote tool's content as text; structured output, when the
  server declares it, follows the text as JSON.
- A dropped session reconnects on the next call.
- Tools hidden by an allowed_tools allowlist are rejected as not allowed by
  config.
- If the remote tool raises an elicitation (elicitation/create), the worker
  asks its configured approver via approval.request/approval.decision and
  retries the call with the verdict; a remote isError:true becomes
  request.failed.`
