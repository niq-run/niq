// Package worker abstracts worker execution for worker-runtime. A later
// adapter can build real workers from core/impl/workers/* without changing
// the runtime service.
package worker

import (
	"context"

	"github.com/niq-run/niq/app/cluster/pkg/contract"
)

// Instance is a running worker hosted by a runtime.
type Instance interface {
	Start(ctx context.Context) error
	Stop() error
}

// Factory builds an instance from a manifest.
type Factory interface {
	Build(m contract.Manifest) (Instance, error)
}
