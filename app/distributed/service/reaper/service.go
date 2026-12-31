// Package reaper will detect dead workers and request revival. Not
// implemented yet; the service only holds the deployment slot.
package reaper

import (
	"context"
	"log"

	"github.com/niq-run/niq/app/distributed/pkg/config"
)

// Run starts the reaper placeholder.
func Run(ctx context.Context, _ config.Config) error {
	log.Printf("[reaper] not implemented (skeleton)")
	<-ctx.Done()
	return nil
}
