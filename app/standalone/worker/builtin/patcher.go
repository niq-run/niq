package builtin

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/niq-run/niq/core/itfs/event"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
)

// manifestConfigPatcher is the standalone ConfigPatcher implementation. It
// translates the flat self-service patch map used by workers into a
// WorkerPatch and delegates validation, ACL checks, locking and persistence to
// the ManifestController.
//
// Reserved top-level keys are "label", "tags", "description" and
// "subscribe". Every other key is a construction param and therefore goes
// into WorkerPatch.Params (with nil meaning "delete that param").
type manifestConfigPatcher struct {
	id        string
	manifests coreworker.ManifestController
}

// NewConfigPatcher returns the per-worker ConfigPatcher over manifests. A nil
// ManifestController yields nil, which callers treat as config unavailable.
func NewConfigPatcher(manifests coreworker.ManifestController, id string) coreworker.ConfigPatcher {
	if manifests == nil {
		return nil
	}
	return &manifestConfigPatcher{id: id, manifests: manifests}
}

func (p *manifestConfigPatcher) PatchConfig(ctx context.Context, patch map[string]any) error {
	wp, err := workerPatchFromMap(patch)
	if err != nil {
		return err
	}
	_, err = p.manifests.Update(ctx, p.id, wp)
	return err
}

// workerPatchFromMap splits a flat self-service patch into the declaration
// patch fields. Validation of subscribe against SubscribeAllow happens in
// ManifestController.Update, so every writer shares the same ACL gate.
func workerPatchFromMap(patch map[string]any) (coreworker.WorkerPatch, error) {
	var wp coreworker.WorkerPatch
	params := map[string]any{}
	for k, v := range patch {
		switch k {
		case "label":
			s, err := stringOrClear("label", v)
			if err != nil {
				return coreworker.WorkerPatch{}, err
			}
			wp.Label = &s
		case "description":
			s, err := stringOrClear("description", v)
			if err != nil {
				return coreworker.WorkerPatch{}, err
			}
			wp.Description = &s
		case "tags":
			tags, err := tagsFromAny(v)
			if err != nil {
				return coreworker.WorkerPatch{}, err
			}
			wp.Tags = tags
		case "subscribe":
			patterns, err := patternsFromAny(v)
			if err != nil {
				return coreworker.WorkerPatch{}, err
			}
			wp.Subscribe = patterns
		default:
			params[k] = v
		}
	}
	if len(params) > 0 {
		wp.Params = params
	}
	return wp, nil
}

func stringOrClear(key string, v any) (string, error) {
	if v == nil {
		return "", nil
	}
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("%s must be a string, got %T", key, v)
	}
	return s, nil
}

func tagsFromAny(v any) ([]string, error) {
	if v == nil {
		return []string{}, nil
	}
	if tags, ok := v.([]string); ok {
		return append([]string{}, tags...), nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("tags: %w", err)
	}
	var tags []string
	if err := json.Unmarshal(b, &tags); err != nil {
		return nil, fmt.Errorf("tags must be a string array: %w", err)
	}
	if tags == nil {
		tags = []string{}
	}
	return tags, nil
}

func patternsFromAny(v any) ([]event.EventPattern, error) {
	if v == nil {
		return []event.EventPattern{}, nil
	}
	if patterns, ok := v.([]event.EventPattern); ok {
		out := make([]event.EventPattern, len(patterns))
		copy(out, patterns)
		return out, nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("subscribe: %w", err)
	}
	var patterns []event.EventPattern
	if err := json.Unmarshal(b, &patterns); err != nil {
		return nil, fmt.Errorf("subscribe: %w", err)
	}
	if patterns == nil {
		patterns = []event.EventPattern{}
	}
	return patterns, nil
}
