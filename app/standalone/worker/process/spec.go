// Package process owns the process side of the worker subsystem: supervising
// OS processes the host launches (placement managed-process) and ensuring the
// bus identity/ACL for both process placements. Worker credentials belong to
// the gateway auth module.
//
// It deliberately does not depend on the declaration model in the parent
// worker package. Callers lower a Manifest into the two input types below
// (Spec for supervision, IdentitySpec for provisioning), so this package can be
// tested with real child processes and a fake credential store, and the
// lifecycle controller remains its only orchestrator.
package process

import "github.com/niq-run/niq/core/itfs/event"

// Spec is everything the supervisor needs to launch and supervise one worker
// process.
type Spec struct {
	ID   string
	Type string
	// Command is the argv of the child (required).
	Command []string
	// Env is merged into the child's environment on top of the host's.
	Env map[string]string
	// Cwd is the child's working directory (empty = inherit).
	Cwd string
	// Credential is optional (NIQ_WORKER_CREDENTIAL). A local host-launched
	// child connects to the project loopback bus and leaves it empty; an
	// externally provisioned child may be given a gateway credential.
	Credential string
}

// IdentitySpec is the bus-facing input for provisioning: the worker's identity,
// and the grants to seed it with when it has no durable record yet. Empty
// grants mean the placement's default.
type IdentitySpec struct {
	ID   string
	Type string
	// Subscriptions / Publish are the broadcast/publish grants already lowered
	// to bus patterns. Empty means the placement's default.
	Subscriptions []event.EventPattern
	Publish       []event.PublishPattern
	// AcceptFrom is the inbound caller allowlist (empty = unrestricted).
	AcceptFrom []string
}
