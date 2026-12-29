package worker

import "context"

// ConfigPatcher is the per-worker handle for editing the worker's own declared
// configuration. It replaces the old overloaded Control name. Validation,
// Subscribe/SubscribeAllow checks and persistence belong to the injected
// implementation; the worker only supplies a partial patch.
type ConfigPatcher interface {
	PatchConfig(ctx context.Context, patch map[string]any) error
}
