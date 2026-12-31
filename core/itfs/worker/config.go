package worker

import (
	"context"
	"errors"
)

// ConfigPatcher is the per-worker handle for editing the worker's own declared
// configuration. It replaces the old overloaded Control name. Validation,
// Subscribe/SubscribeAllow checks and persistence belong to the injected
// implementation; the worker only supplies a partial patch.
type ConfigPatcher interface {
	PatchConfig(ctx context.Context, patch map[string]any) error
}

// ErrConfigUnavailable reports that no declaration/config writer is wired for
// this worker or activation.
var ErrConfigUnavailable = errors.New("config updates are not available for this worker")
