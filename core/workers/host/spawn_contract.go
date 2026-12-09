package host

import (
	"fmt"
	"sort"
	"strings"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/itfs/worker"
	"github.com/niq-run/niq/core/kit/baseworker"
)

// registerSpawnContracts registers one documentation-only capability per injected
// worker type: spawn.<type>. discover({"cap":["spawn.<type>"]}) returns that
// type's structured spawn-parameter schema. These are never real actions: calling
// one replies failed with a pointer to `spawn`.
func (w *HostWorker) registerSpawnContracts() {
	for typ, specs := range w.spawnContracts {
		typ, specs := typ, specs
		if typ == "" {
			continue
		}
		w.Register(baseworker.Extension{
			Event: event.EventType("spawn." + typ),
			Description: "Documentation only: the spawn parameters for type \"" + typ + "\". " +
				"Not callable — call spawn with type=\"" + typ + "\" and these fields inside `params`.",
			Parameters: spawnParamSchema(specs),
		}, func(evt event.Event) {
			tc := baseworker.ParseToolCall(evt)
			w.ReplyFailed(tc.CallerID, tc.CallID,
				fmt.Sprintf("spawn.%s is documentation only; call spawn with type=%q and these fields in params", typ, typ),
				tc.TraceID)
		})
	}
}

// spawnParamSchema renders a type's param contract as a JSON-Schema object: one
// property per parameter (typed + described with group/required/default), and a
// `required` list when any are required.
func spawnParamSchema(specs []worker.SpawnParam) map[string]any {
	props := make(map[string]any, len(specs))
	var required []any
	for _, s := range specs {
		p := map[string]any{"description": spawnParamDescription(s)}
		if s.Type != "" {
			p["type"] = s.Type
		}
		props[s.Name] = p
		if s.Required {
			required = append(required, s.Name)
		}
	}
	schema := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

func spawnParamDescription(s worker.SpawnParam) string {
	var parts []string
	if s.Group != "" {
		parts = append(parts, "["+s.Group+"]")
	}
	if s.Required {
		parts = append(parts, "required")
	}
	if s.Default != "" {
		parts = append(parts, "default "+s.Default)
	}
	if s.Secret {
		parts = append(parts, "secret (sealed to the vault)")
	}
	return strings.Join(parts, "; ")
}

// validateSpawnParams pre-checks a spawn's params against the injected contract.
// The backend still validates at the write boundary (defense in depth).
func (w *HostWorker) validateSpawnParams(typ string, params map[string]any) error {
	specs, ok := w.spawnContracts[typ]
	if !ok {
		return nil // no contract injected for this type: the backend validates
	}
	valid := make(map[string]bool, len(specs))
	names := make([]string, 0, len(specs))
	var required []string
	for _, s := range specs {
		valid[s.Name] = true
		names = append(names, s.Name)
		if s.Required {
			required = append(required, s.Name)
		}
	}
	sort.Strings(names)

	var unknown []string
	for k := range params {
		if !valid[k] {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return fmt.Errorf("unknown spawn parameter(s) %s; %s accepts: %s",
			strings.Join(unknown, ", "), typ, strings.Join(names, ", "))
	}

	var missing []string
	for _, name := range required {
		if _, ok := params[name]; !ok {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("%s requires spawn parameter(s): %s", typ, strings.Join(missing, ", "))
	}
	return nil
}
