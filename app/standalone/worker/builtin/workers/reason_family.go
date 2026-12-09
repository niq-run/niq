package workers

import (
	"context"
	"fmt"
	"strings"

	providerpkg "github.com/niq-run/niq/app/standalone/provider"
	"github.com/niq-run/niq/app/standalone/worker/builtin"
	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/itfs/llm"
	programpkg "github.com/niq-run/niq/core/itfs/program"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
	"github.com/niq-run/niq/core/workers/reason"
)

// ── reason family: resolved inputs ──

// reasonFamilyIn is the computed construction input shared by every
// reason-family worker (the generic reason worker and the coding worker). It
// keeps the two builders on one code path: same param parsing, provider
// resolution, program seeding, budget knobs and durable-checkpoint hook.
type reasonFamilyIn struct {
	id               string
	pubAllow         []event.PublishPattern
	subAllow         []event.EventPattern
	programs         []programpkg.Program
	events           []reason.EventConverter
	providerSources  reason.ProviderSources
	pname, pmodel    string
	budgetSoft       float64
	budgetHard       float64
	tailTokens       int
	compactDirective string
	whoami           string
	focus            string
	// reasoningEffort is the declared thinking intensity (nil = default medium).
	reasoningEffort  *llm.ReasoningEffort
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
	if ctx.ProviderLoad == nil {
		return nil, fmt.Errorf("%s: provider config is not wired", typ)
	}
	providerCfg, err := ctx.ProviderLoad()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", typ, err)
	}
	p := cfg.Params

	// The provider is a NAME in provider.json; model is one of its models.
	// Endpoint and credentials live on that entry — a worker carries neither.
	provider, _ := p["provider"].(string)
	model, _ := p["model"].(string)
	if provider != "" {
		if _, ok := providerpkg.Find(providerCfg, provider); !ok {
			return nil, fmt.Errorf("%s: provider %q is not configured in provider.json", typ, provider)
		}
	}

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
			return nil, fmt.Errorf("%s: reasoning_effort %q is not one of minimal|low|medium|high", typ, raw)
		}
		reasoningEffort = &e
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
			label, _ := patch["label"].(string)
			_, err := ctx.WorkerBackend.Update(context.Background(), id,
				coreworker.WorkerPatch{Label: &label})
			return err
		}
	}

	providerSources := providerpkg.NewProviderSources(ctx.ProviderLoad, provider, model)
	pname, pmodel := providerpkg.InitialProviderInfo(providerCfg, provider, model)

	return &reasonFamilyIn{
		id:               id,
		pubAllow:         pubAllow,
		subAllow:         subAllow,
		programs:         programs,
		events:           events,
		providerSources:  providerSources,
		pname:            pname,
		pmodel:           pmodel,
		budgetSoft:       budgetSoft,
		budgetHard:       budgetHard,
		tailTokens:       tailTokens,
		compactDirective: compactDirective,
		whoami:           whoami,
		focus:            focus,
		reasoningEffort:  reasoningEffort,
		allowLabelUpdate: allowLabelUpdate,
		patchConfig:      patchConfig,
		collaborators:    collaborators,
	}, nil
}

// ── program / event seeding ──
