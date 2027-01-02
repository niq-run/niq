package eventbus

import (
	"fmt"
	"sync"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/kit/helper"
)

// RouteRejectReason names why RouteTable refused one target.
type RouteRejectReason string

const (
	RouteRejectPublishDenied RouteRejectReason = "publish_denied"
	RouteRejectAcceptFrom    RouteRejectReason = "accept_from"
)

// RouteRejection is one target refused by RouteTable.
type RouteRejection struct {
	Target  string
	Reason  RouteRejectReason
	Message string
}

// RouteDecision is the pure result of evaluating routing rules for an event:
// allowed target ids plus per-target rejections. It contains no queue,
// transport or activation state; the router/gateway executes the decision.
type RouteDecision struct {
	PublishAllowed bool
	Targets        []string
	Rejected       []RouteRejection
}

// RouteTable holds the pure routing rules: publisher ACL, target AcceptFrom,
// subscription matching and runtime attention narrowing. It owns no queue and
// performs no delivery; it can be embedded in a Router or a WorkerGateway.
type RouteTable struct {
	registry IdentityTable

	attentionMu sync.RWMutex
	attention   func(workerID string) []event.EventPattern
}

// NewRouteTable creates a rule table over registry. attention, when non-nil,
// supplies the worker's runtime subscription (manifest.Subscribe); an empty
// result means no additional narrowing beyond identity.SubscribeAllow.
func NewRouteTable(registry IdentityTable, attention func(workerID string) []event.EventPattern) *RouteTable {
	return &RouteTable{registry: registry, attention: attention}
}

// SetAttentionResolver installs/replaces the runtime attention resolver.
func (t *RouteTable) SetAttentionResolver(fn func(workerID string) []event.EventPattern) {
	t.attentionMu.Lock()
	t.attention = fn
	t.attentionMu.Unlock()
}

func (t *RouteTable) attentionFor(workerID string) []event.EventPattern {
	t.attentionMu.RLock()
	fn := t.attention
	t.attentionMu.RUnlock()
	if fn == nil {
		return nil
	}
	return fn(workerID)
}

// matchesSubscription reports whether workerID's effective subscription matches
// evt: identity.SubscribeAllow ∩ runtime attention (when attention is non-empty).
func (t *RouteTable) matchesSubscription(workerID string, evt event.Event) bool {
	identity, ok := t.registry.Lookup(workerID)
	if !ok {
		return false
	}
	if !patternMatchesAny(evt, identity.SubscribeAllow) {
		return false
	}
	attention := t.attentionFor(workerID)
	if len(attention) == 0 {
		return true
	}
	return patternMatchesAny(evt, attention)
}

// DecideSend evaluates a directed send for target ids. PublishAllowed reports
// whether the sender passed its own publish ACL; per-target AcceptFrom and
// delegation checks are represented in Rejected.
func (t *RouteTable) DecideSend(from string, evt event.Event, targets []string) RouteDecision {
	d := RouteDecision{PublishAllowed: t.publishSendAllowed(from, evt.Type, "")}
	for _, target := range targets {
		if !t.publishSendAllowedDelegated(from, evt, target) {
			d.Rejected = append(d.Rejected, RouteRejection{
				Target:  target,
				Reason:  RouteRejectPublishDenied,
				Message: fmt.Sprintf("publish denied: %s may not send %s to %s", from, evt.Type, target),
			})
			continue
		}
		if !t.acceptsFrom(target, from) {
			d.Rejected = append(d.Rejected, RouteRejection{
				Target:  target,
				Reason:  RouteRejectAcceptFrom,
				Message: fmt.Sprintf("worker %s does not accept calls from %s", target, from),
			})
			continue
		}
		d.Targets = append(d.Targets, target)
	}
	if len(d.Targets) > 0 {
		d.PublishAllowed = true
	}
	return d
}

// DecideBroadcast evaluates whether from may broadcast evt and resolves the
// matching candidate subscribers.
func (t *RouteTable) DecideBroadcast(from string, evt event.Event, candidates []string) RouteDecision {
	if !t.publishBroadcastAllowedDelegated(from, evt) {
		return RouteDecision{PublishAllowed: false}
	}
	return RouteDecision{
		PublishAllowed: true,
		Targets:        t.MatchBroadcast(evt, candidates),
	}
}

// MatchBroadcast filters candidates by ExcludeWorkerID and effective
// subscription. It does not check publisher ACL (bus-authored presence uses it).
func (t *RouteTable) MatchBroadcast(evt event.Event, candidates []string) []string {
	targets := make([]string, 0, len(candidates))
	for _, workerID := range candidates {
		if evt.ExcludeWorkerID == workerID {
			continue
		}
		if !t.matchesSubscription(workerID, evt) {
			continue
		}
		targets = append(targets, workerID)
	}
	return targets
}

// acceptsFrom enforces a target's inbound allowlist. An identity with no
// AcceptFrom accepts anyone the sender-side publish ACL already admits.
func (t *RouteTable) acceptsFrom(target, from string) bool {
	id, ok := t.registry.Lookup(target)
	if !ok || len(id.AcceptFrom) == 0 {
		return true
	}
	for _, allowed := range id.AcceptFrom {
		if allowed == from {
			return true
		}
	}
	return false
}

// publishSendAllowed reports whether from may directed-send an event of typ to
// the given target worker, per its PublishAllow grants.
func (t *RouteTable) publishSendAllowed(from string, typ event.EventType, target string) bool {
	id, ok := t.registry.Lookup(from)
	if !ok {
		return false
	}
	for _, p := range id.PublishAllow {
		if helper.PublishPatternSendAllowed(p, typ, target) {
			return true
		}
	}
	return false
}

// publishBroadcastAllowed reports whether from may broadcast an event of typ.
func (t *RouteTable) publishBroadcastAllowed(from string, typ event.EventType) bool {
	id, ok := t.registry.Lookup(from)
	if !ok {
		return false
	}
	for _, p := range id.PublishAllow {
		if helper.PublishPatternBroadcastAllowed(p, typ) {
			return true
		}
	}
	return false
}

// publishSendAllowedDelegated applies the delegation rule to a directed send:
// when the event names a delegator other than the sender, both must allow it.
func (t *RouteTable) publishSendAllowedDelegated(from string, evt event.Event, target string) bool {
	if !t.publishSendAllowed(from, evt.Type, target) {
		return false
	}
	if isReplyType(evt.Type) {
		return true
	}
	if evt.DelegatorID == "" || evt.DelegatorID == from {
		return true
	}
	return t.publishSendAllowed(evt.DelegatorID, evt.Type, target)
}

// publishBroadcastAllowedDelegated is the broadcast form of the intersection
// delegation rule.
func (t *RouteTable) publishBroadcastAllowedDelegated(from string, evt event.Event) bool {
	if !t.publishBroadcastAllowed(from, evt.Type) {
		return false
	}
	if evt.DelegatorID == "" || evt.DelegatorID == from {
		return true
	}
	return t.publishBroadcastAllowed(evt.DelegatorID, evt.Type)
}

// patternMatchesAny reports whether a routed event matches any subscription
// pattern (identity or attention).
func patternMatchesAny(evt event.Event, patterns []event.EventPattern) bool {
	for _, p := range patterns {
		if helper.EventPatternMatches(p, evt) {
			return true
		}
	}
	return false
}
