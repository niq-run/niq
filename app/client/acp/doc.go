// Package acp is niq's Agent Client Protocol adapter: an independent binary an
// IDE spawns as an agent subprocess. It translates between ACP (JSON-RPC over
// stdio) and a running niq project, reached through the gateway exactly like the
// TUI or WebUI. It is not a runtime: it builds no bus, no workers, no domain.
//
// M1 scope: initialize, session/new, session/prompt, session/cancel. The
// ide_worker (IDE fs/terminal on the bus) and model config options are later
// milestones; see doc/ and the design note.
package acp
