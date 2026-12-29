package helper

import (
	"strings"

	"github.com/niq-run/niq/core/itfs/event"
)

// PatternMatches reports whether an event type matches a subscription pattern.
// Supports:
//   - "*"            — matches any event type
//   - exact match     — e.g. "request.completed"
//   - "Prefix.*"      — prefix wildcard, also matches the bare prefix
//     (e.g. "github.*" matches "github" and "github.issue.new")
//
// An empty pattern matches nothing, so an accidental empty subscription fails
// closed instead of silently matching everything. Use "*" for match-all.
//
// This is the single source of truth for pattern matching; both the bus
// (broadcast routing) and workers (event converter dispatch) use it. The rule
// lives here rather than in core/itfs/event so the contract package stays value
// types + interfaces only; kit/helper may import itfs, not the other way round.
func PatternMatches(pattern string, eventType event.EventType) bool {
	if pattern == "*" {
		return true
	}
	et := string(eventType)
	if pattern == et {
		return true
	}
	if prefix, ok := strings.CutSuffix(pattern, ".*"); ok {
		return et == prefix || strings.HasPrefix(et, prefix+".")
	}
	return false
}

// EventPatternMatches reports whether a fully-routed event satisfies p.
// Event.WorkerId is set by the bus to the sender, so source matching is
// authoritative regardless of who forwarded the event.
func EventPatternMatches(p event.EventPattern, evt event.Event) bool {
	if !PatternMatches(string(p.Type), evt.Type) {
		return false
	}
	if !unrestrictedSource(p) && evt.WorkerId != p.SourceID {
		return false
	}
	return true
}

// EventPatternCovers reports whether allow matches every event that want
// matches (pattern language inclusion). It is the check behind
// "Subscribe ⊆ SubscribeAllow": a runtime subscription may only narrow the
// identity's durable grant, never widen it. An empty want matches no event and
// is vacuously covered; an empty allow covers only that empty want.
func EventPatternCovers(allow, want event.EventPattern) bool {
	if want.Type == "" {
		return true
	}
	if !eventTypePatternCovers(allow.Type, want.Type) {
		return false
	}
	if unrestrictedSource(allow) {
		return true
	}
	if unrestrictedSource(want) {
		return false
	}
	return allow.SourceID == want.SourceID
}

// PublishPatternMatchesType reports whether a published event type satisfies p's
// type rule (target-agnostic).
func PublishPatternMatchesType(p event.PublishPattern, typ event.EventType) bool {
	return PatternMatches(string(p.Type), typ)
}

// PublishPatternBroadcastAllowed reports whether p permits broadcasting typ.
// Only an unrestricted grant (Target "*") authorizes a broadcast, since a
// broadcast addresses every matching subscriber, not one target.
func PublishPatternBroadcastAllowed(p event.PublishPattern, typ event.EventType) bool {
	return p.Target == "*" && PublishPatternMatchesType(p, typ)
}

// PublishPatternSendAllowed reports whether p permits a directed send of typ to
// target. An unrestricted grant allows any target; a targeted grant only that
// worker.
func PublishPatternSendAllowed(p event.PublishPattern, typ event.EventType, target string) bool {
	if !PublishPatternMatchesType(p, typ) {
		return false
	}
	return p.Target == "*" || p.Target == target
}

// unrestrictedSource reports whether set accepts events from any source: an
// omitted source ("") and the canonical wildcard ("*") both do.
func unrestrictedSource(p event.EventPattern) bool {
	return p.SourceID == "" || p.SourceID == "*"
}

// eventTypePatternCovers reports whether every event type matched by want is
// also matched by allow, under PatternMatches semantics ("*", exact, "Prefix.*").
func eventTypePatternCovers(allow, want event.EventType) bool {
	if allow == "*" {
		return true
	}
	if want == "*" {
		return false
	}
	if prefix, ok := strings.CutSuffix(string(allow), ".*"); ok {
		w := string(want)
		if wPrefix, wok := strings.CutSuffix(w, ".*"); wok {
			// allow prefix.* covers want wPrefix.* iff the allow prefix is an
			// ancestor of (or equal to) the want prefix.
			return wPrefix == prefix || strings.HasPrefix(wPrefix, prefix+".")
		}
		// want is an exact type: covered if it equals the bare prefix or lies
		// below it.
		return w == prefix || strings.HasPrefix(w, prefix+".")
	}
	return allow == want
}
