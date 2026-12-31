package worker

import (
	"context"
	"time"
)

// WorkerCredentialOptions controls one worker credential issuance. Managed vs
// unmanaged is not a credential property: the caller chooses TTL and whether
// the secret is persisted in the gateway (ephemeral) or survives restarts.
type WorkerCredentialOptions struct {
	TTL       time.Duration
	Ephemeral bool
	IssuedBy  string
}

// IssuedWorkerCredential is the one-time secret handed to the worker/UI.
type IssuedWorkerCredential struct {
	ID        string
	Secret    string
	ExpiresAt *time.Time
}

// WorkerCredentialManager is the project-side client of the gateway credential
// module. The gateway owns storage, verification and revocation; the project
// only requests issuance for a worker it declared.
type WorkerCredentialManager interface {
	IssueWorkerCredential(ctx context.Context, projectID, workerID string, opts WorkerCredentialOptions) (IssuedWorkerCredential, error)
	RevokeWorkerCredential(ctx context.Context, projectID, workerID string) error
}
