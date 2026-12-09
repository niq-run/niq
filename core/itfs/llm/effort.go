package llm

import "strings"

// ReasoningEffort is niq's provider-neutral "thinking intensity". It is a small,
// fixed vocabulary the whole system shares so a switch, a spawn param, a
// snapshot and the UI all speak the same language. Each provider adapter maps
// this canonical value to whatever the underlying API actually accepts (OpenAI
// passes it through as reasoning_effort / reasoning.effort; Anthropic turns it
// into a thinking-token budget).
//
// Ordering matters: they are listed shallow → deep so a caller can clamp a
// declared-support subset without a lookup table.
type ReasoningEffort string

const (
	ReasoningEffortMinimal ReasoningEffort = "minimal"
	ReasoningEffortLow     ReasoningEffort = "low"
	ReasoningEffortMedium  ReasoningEffort = "medium"
	ReasoningEffortHigh    ReasoningEffort = "high"
)

// DefaultReasoningEffort is the value a worker starts on when neither its
// declaration nor its snapshot says otherwise.
const DefaultReasoningEffort = ReasoningEffortMedium

// ReasoningEffortLevels is the canonical set in increasing depth order.
var ReasoningEffortLevels = []ReasoningEffort{
	ReasoningEffortMinimal,
	ReasoningEffortLow,
	ReasoningEffortMedium,
	ReasoningEffortHigh,
}

// Valid reports whether e is one of the canonical values.
func (e ReasoningEffort) Valid() bool {
	switch e {
	case ReasoningEffortMinimal, ReasoningEffortLow, ReasoningEffortMedium, ReasoningEffortHigh:
		return true
	}
	return false
}

// ParseReasoningEffort normalizes a raw string (trimmed, lowercased) into a
// canonical effort. ok is false for anything outside the vocabulary, so a
// caller can reject it rather than guess.
func ParseReasoningEffort(s string) (ReasoningEffort, bool) {
	e := ReasoningEffort(strings.ToLower(strings.TrimSpace(s)))
	return e, e.Valid()
}

// ReasoningEfforts returns the canonical list as plain strings — the wire/UI
// form used in capability metadata.
func ReasoningEfforts() []string {
	out := make([]string, len(ReasoningEffortLevels))
	for i, e := range ReasoningEffortLevels {
		out[i] = string(e)
	}
	return out
}

// ClampReasoningEffort returns e when it is in allowed, or the closest allowed
// value (by depth order). allowed empty means "no restriction": e is returned
// unchanged. Used to reconcile a stored preference with a model that declares a
// narrower support set. Unknown strings are normalized first; an unparseable e
// with a non-empty allowed set falls back to the allowed set's smallest value.
func ClampReasoningEffort(e ReasoningEffort, allowed []string) ReasoningEffort {
	if len(allowed) == 0 {
		return e
	}
	for _, a := range allowed {
		if ReasoningEffort(a) == e {
			return e
		}
	}
	// Build the allowed subset in canonical order, then pick the nearest by
	// index distance to e (or the first allowed when e is unknown).
	best := ReasoningEffort("")
	bestDist := -1
	eIdx := indexOfLevel(e)
	for _, a := range allowed {
		ae := ReasoningEffort(a)
		aIdx := indexOfLevel(ae)
		if aIdx < 0 {
			continue
		}
		var dist int
		if eIdx < 0 {
			dist = aIdx // unknown e: prefer the shallowest allowed
		} else if aIdx >= eIdx {
			dist = aIdx - eIdx
		} else {
			dist = eIdx - aIdx
		}
		if bestDist < 0 || dist < bestDist {
			best, bestDist = ae, dist
		}
	}
	if best != "" {
		return best
	}
	// allowed had no canonical members: leave the caller's value untouched.
	return e
}

// indexOfLevel returns the depth index of e in ReasoningEffortLevels, or -1.
func indexOfLevel(e ReasoningEffort) int {
	for i, l := range ReasoningEffortLevels {
		if l == e {
			return i
		}
	}
	return -1
}
