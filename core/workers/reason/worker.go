package reason

// Worker is the generic reason-family worker: it embeds the shared reasoning
// mechanism BaseReasonWorker (the reasoning round, budget, tool dispatch,
// system prompt, lifecycle) and is registered as a "reason" worker, layering
// on the built-in subscriptions and converters.
//
// Start/Stop/Snapshot/Restore and the whole reasoning behavior are inherited
// from BaseReasonWorker; this worker only assembles a Worker from Config.
type Worker struct {
	*BaseReasonWorker
}

// NewWorker creates a generic reason Worker from the given configuration.
//
// The generic worker is the shared mechanism plus the default extension
// toolkit (send_message / request / context.compress). The context op is this
// worker's own strategy — it responds to the context.compress convention event
// by forking its transcript, summarizing off-lock and folding the summarized
// prefix back in (see compactor.go / compaction.go), not by installing a
// compactor object into the mechanism. The compaction directive override is
// this worker's own config, not the mechanism's.
func NewWorker(cfg Config) *Worker {
	// Default: preload the program and directory workers' schemas alongside our
	// own, so the model starts knowing how to run code and find peers without a
	// discovery round (see preload.go). A caller can override via
	// Config.PreloadTargets.
	if len(cfg.PreloadTargets) == 0 {
		for _, id := range []string{cfg.ProgramWorkerID, cfg.DirectoryWorkerID} {
			if id != "" {
				cfg.PreloadTargets = append(cfg.PreloadTargets, id)
			}
		}
	}
	base := NewBaseReasonWorker(cfg)
	registerDefaultExtensions(base, cfg.CompactDirective)
	// Workspace attach/detach is a base reason-worker capability: any reason
	// worker may mount workspace workers at runtime (and is seeded with its
	// bound workspaces through Config.WorkspaceGuides).
	registerWorkspaceExtensions(base)
	return &Worker{BaseReasonWorker: base}
}
