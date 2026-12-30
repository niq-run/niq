// Package bus defines the core protocol interfaces for the niq event bus.
//
// The bus protocol has three layers:
//
//   - Identity: registration of worker identity and capabilities
//   - Channel: runtime connection between a worker and the bus
//   - Subscription: matching event types to interested subscribers
//
// These interfaces are transport-agnostic. Implementations may use
// in-process channels, HTTP/SSE, Unix sockets, or any other transport.
package bus

import (
	"github.com/niq-run/niq/core/itfs/event"
)

// IdentitySeed initializes a worker's bus ACL when the identity is first
// created. It is deliberately separate from a worker declaration: the bus
// control plane owns the durable ACL, and an existing identity keeps its stored
// grants. Empty lists leave initialization to the worker type's defaults.
type IdentitySeed struct {
	PublishAllow   []event.PublishPattern `json:"publish_allow,omitempty"`
	SubscribeAllow []event.EventPattern   `json:"subscribe_allow,omitempty"`
	// AcceptFrom is an inbound caller allowlist (empty = unrestricted).
	AcceptFrom []string `json:"accept_from,omitempty"`
}

// ResolveIdentitySeed merges a type's defaults with explicit creation overrides.
// A non-empty explicit field wins; an empty field falls back to the default.
// The result owns copies of the slices.
func ResolveIdentitySeed(defaults, seed IdentitySeed) IdentitySeed {
	out := IdentitySeed{
		PublishAllow:   append([]event.PublishPattern(nil), defaults.PublishAllow...),
		SubscribeAllow: append([]event.EventPattern(nil), defaults.SubscribeAllow...),
		AcceptFrom:     append([]string(nil), defaults.AcceptFrom...),
	}
	if len(seed.PublishAllow) > 0 {
		out.PublishAllow = append([]event.PublishPattern(nil), seed.PublishAllow...)
	}
	if len(seed.SubscribeAllow) > 0 {
		out.SubscribeAllow = append([]event.EventPattern(nil), seed.SubscribeAllow...)
	}
	if len(seed.AcceptFrom) > 0 {
		out.AcceptFrom = append([]string(nil), seed.AcceptFrom...)
	}
	return out
}

// Identity is the public view of a worker's registered identity on the bus.
//
// Identity is created offline by the control plane and persists independently
// of any runtime connection. When a worker disconnects and reconnects, its
// identity remains unchanged. Credentials are deliberately not part of this
// view: credential issuance/verification/revocation belongs to the ingress
// gateway (standalone gateway; distributed bus-gateway). The current
// IdentityController still exposes credential entry points as a migration
// stopgap.
//
// The SubscribeAllow list determines which events the bus delivers
// to this worker via Broadcast. The PublishAllow list determines
// which event types this worker may publish via Send or Broadcast.
type Identity struct {
	// WorkerID is the unique identifier for this worker.
	WorkerID string `json:"worker_id"`

	// Type is the worker type label (e.g. "reason", "workspace", "hiw", "timer").
	// Populated at registration time by the project assembly.
	Type string `json:"type,omitempty"`

	// Remote reports whether this identity may connect over the HTTP/SSE
	// remote transport. In-process managed workers leave it false (they only
	// ever attach via the in-process listener); worker identities that are
	// provisioned with a token (third-party processes we launch, or
	// remotely-connected peers) set it true. The transport server rejects any
	// SSE connection whose derived id is not remote-connectable, which is the
	// guard that stops a remote caller from claiming a managed worker's id.
	Remote bool `json:"remote,omitempty"`

	// PublishAllow lists what this worker may publish: event types, each
	// optionally restricted to a specific target worker for directed sends.
	// Supports "*" (all), "Prefix.*" (prefix), and exact match on type.
	PublishAllow []event.PublishPattern `json:"publish_allow"`

	// SubscribeAllow lists the event patterns this worker subscribes to.
	// Each pattern may restrict by type ("*", "Prefix.*", exact) and by
	// optional source worker.
	SubscribeAllow []event.EventPattern `json:"subscribe_allow"`

	// AcceptFrom, when non-empty, is an inbound allowlist: only these worker ids
	// may directed-send an event to this identity. Empty means "anyone the
	// publish ACL already admits". It is the target-side complement to
	// PublishAllow (the sender-side grant), used for session-scoped workers that
	// must not be callable by the rest of the fleet.
	AcceptFrom []string `json:"accept_from,omitempty"`
}
