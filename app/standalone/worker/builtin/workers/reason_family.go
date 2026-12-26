package workers

import (
	"context"
	"fmt"
	"math"
	"strings"

	"github.com/niq-run/niq/app/standalone/worker/builtin"
	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/itfs/llm"
	programpkg "github.com/niq-run/niq/core/itfs/program"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
	"github.com/niq-run/niq/core/kit/helper"
	"github.com/niq-run/niq/core/workers/reason"
)

// ── reason family: resolved inputs ──

// reasonFamilyIn is the computed construction input for the reason worker. It
// keeps param parsing, provider resolution, program seeding, budget knobs and
// durable-checkpoint hook in one place.
type reasonFamilyIn struct {
	id               string
	sessionID        string
	pubAllow         []event.PublishPattern
	subAllow         []event.EventPattern
	programs         []programpkg.Program
	events           []reason.EventConverter
	providers        llm.Binding
	pname, pmodel    string
	budgetSoft       float64
	budgetHard       float64
	tailTokens       int
	compactDirective string
	whoami           string
	focus            string
	// reasoningEffort is the declared thinking intensity (nil = default medium).
	reasoningEffort *llm.ReasoningEffort
	// contextWindow is the optional worker-selected context-window cap
	// (params.context_window); 0 means use the model maximum.
	contextWindow    int
	allowLabelUpdate bool
	patchConfig      func(map[string]any) error
	// collaborators is the reason-worker collaboration whitelist; nil means
	// every reason peer is visible (see reason.Config.Collaborators).
	collaborators []string
}

// resolveReasonFamily computes the shared inputs from a worker config. typ is
// the worker type label used for validation messages and the bus identity.
func resolveReasonFamily(ctx builtin.BuildContext, cfg coreworker.WorkerConfig, typ string) (*reasonFamilyIn, error) {
	id := cfg.ID
	if id == "" {
		return nil, fmt.Errorf("%s: id is required", typ)
	}
	if ctx.NewProviderBinding == nil {
		return nil, fmt.Errorf("%s: provider catalog is not wired", typ)
	}
	p := cfg.Params

	// The provider is a NAME in provider.json; model is one of its models.
	// Endpoint and credentials live on that entry — a worker carries neither.
	provider, _ := p["provider"].(string)
	model, _ := p["model"].(string)

	// SubscribeAllow: only broadcast delivery needs listing. Directed events
	// (tool calls, their request.* replies, timer.timeout, management
	// requests) reach the worker regardless; broadcast traffic to a reason
	// worker is just the worker presence lifecycle and worker.input (hiw
	// broadcasts when untargeted). The declaration's explicit ACL wins; this
	// is only the type default.
	//
	// PublishAllow default stays "*": a reason-family worker forwards tool
	// invocations to whichever peers it discovers, under the peers' own event
	// types — an inherently dynamic set that cannot be enumerated statically.
	pubAllow, subAllow := aclFor(cfg,
		[]event.PublishPattern{event.NewPublishPattern("*")},
		[]event.EventPattern{
			event.NewPattern("worker.ready"),
			event.NewPattern("worker.gone"),
			event.NewPattern("worker.health"),
			event.NewPattern("worker.abort"),
			event.NewPattern("worker.retry"),
			event.NewPattern("worker.input"),
		})
	programs := ParsePrograms(p, id)
	events := parseEvents(p)

	budgetSoft, _ := p["budget_soft"].(float64)
	budgetHard, _ := p["budget_hard"].(float64)
	// Tail retention is a token budget now, not a fixed message count.
	tailTokens := pInt(p, "tail_tokens")
	compactDirective, _ := p["compact_directive"].(string)
	whoami, _ := p["whoami"].(string)
	focus, _ := p["focus"].(string)
	// reasoning_effort is optional; when present it must be one of the canonical
	// values, so a typo in a declaration fails fast rather than being ignored.
	var reasoningEffort *llm.ReasoningEffort
	if raw, ok := p["reasoning_effort"].(string); ok && strings.TrimSpace(raw) != "" {
		e, ok := llm.ParseReasoningEffort(raw)
		if !ok {
			return nil, fmt.Errorf("%s: reasoning_effort %q is not one of none|minimal|low|medium|high|xhigh|max|ultra", typ, raw)
		}
		reasoningEffort = &e
	}
	contextWindow, err := parseContextWindowParam(p, typ)
	if err != nil {
		return nil, err
	}
	allowLabelUpdate, _ := p["allow_label_update"].(bool)
	// collaborators: absent = unrestricted; present (even []) = whitelist.
	collaborators := pStrings(p, "collaborators")

	// The declaration writer the worker uses for a self label update. The
	// worker sends {"label": "..."}; validation, locking and persistence stay
	// with the control plane.
	var patchConfig func(map[string]any) error
	if ctx.WorkerBackend != nil {
		patchConfig = func(patch map[string]any) error {
			var wp coreworker.WorkerPatch
			// Display metadata and construction params are separate fields on a
			// declaration, so the patch is split here: the worker hands over a
			// flat map and the control plane stays the one that knows the shape.
			if label, ok := patch["label"].(string); ok {
				wp.Label = &label
			}
			params := map[string]any{}
			for _, k := range []string{"provider", "model", "context_window", "programs", "workspaces"} {
				if v, ok := patch[k]; ok {
					params[k] = v
				}
			}
			if len(params) > 0 {
				wp.Params = params
			}
			_, err := ctx.WorkerBackend.Update(context.Background(), id, wp)
			return err
		}
	}

	// The binding is this worker's selection over the global catalog. It holds
	// metadata only: every LLM request builds a client from the current entry,
	// so a rotated credential or an edited endpoint applies immediately.
	binding, err := ctx.NewProviderBinding(provider, model)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", typ, err)
	}
	pname, pmodel := binding.Current()

	return &reasonFamilyIn{
		id:               id,
		sessionID:        helper.SessionID(ctx.ProjectID, id),
		pubAllow:         pubAllow,
		subAllow:         subAllow,
		programs:         programs,
		events:           events,
		providers:        binding,
		pname:            pname,
		pmodel:           pmodel,
		budgetSoft:       budgetSoft,
		budgetHard:       budgetHard,
		tailTokens:       tailTokens,
		compactDirective: compactDirective,
		whoami:           whoami,
		focus:            focus,
		reasoningEffort:  reasoningEffort,
		contextWindow:    contextWindow,
		allowLabelUpdate: allowLabelUpdate,
		patchConfig:      patchConfig,
		collaborators:    collaborators,
	}, nil
}

// parseContextWindowParam reads the optional params.context_window cap. Absent
// or null means the model maximum (0); a positive value must be an integer of
// at least reason.MinContextWindow, matching provider.switch's guardrail, so a
// declaration typo fails at spawn rather than producing a tiny window later.
func parseContextWindowParam(p map[string]any, typ string) (int, error) {
	raw, ok := p["context_window"]
	if !ok || raw == nil {
		return 0, nil
	}
	var n int
	switch v := raw.(type) {
	case int:
		n = v
	case int64:
		n = int(v)
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || v != math.Trunc(v) {
			return 0, fmt.Errorf("%s: context_window must be an integer", typ)
		}
		n = int(v)
	default:
		return 0, fmt.Errorf("%s: context_window must be a number", typ)
	}
	if n < 0 || (n > 0 && n < reason.MinContextWindow) {
		return 0, fmt.Errorf("%s: context_window must be 0 (model maximum) or at least %d (got %d)", typ, reason.MinContextWindow, n)
	}
	return n, nil
}

// ── lazy restore wiring ──

type restoreTriggered interface {
	SetRestoreTrigger(func() error)
	Restore([]byte) error
}

// wireRestoreTrigger injects the assembly's restore trigger into a newly built
// worker. The trigger does one thing: point-load this worker's persisted
// snapshot and call its normal Restore method synchronously. nil Loader keeps
// the worker eager.
func wireRestoreTrigger(ctx builtin.BuildContext, id string, w restoreTriggered) {
	if ctx.LoadStateSnapshot == nil {
		return
	}
	w.SetRestoreTrigger(func() error {
		snapshot, ok, err := ctx.LoadStateSnapshot(id)
		if err != nil || !ok || len(snapshot) == 0 {
			return err
		}
		return w.Restore(snapshot)
	})
}

// ── program / event seeding ──
