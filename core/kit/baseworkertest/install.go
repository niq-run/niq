// Package baseworkertest wires test-only runtime collaborators into
// BaseWorker-based workers. It must not be imported by production code.
package baseworkertest

import (
	"context"

	corebus "github.com/niq-run/niq/core/itfs/bus"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
	"github.com/niq-run/niq/core/kit/baseworker"
	"github.com/niq-run/niq/core/kit/mailboxtest"
)

// MailboxSetter is the BaseWorker injection method, promoted to every worker
// embedding BaseWorker.
type MailboxSetter interface {
	SetMailboxOpener(baseworker.MailboxOpener)
}

// Install injects the in-memory test mailbox into w.
func Install(w MailboxSetter) {
	w.SetMailboxOpener(func(ctx context.Context, _ string, ch corebus.WorkerSideChannel, patcher coreworker.ConfigPatcher) (baseworker.Mailbox, error) {
		return mailboxtest.New(ctx, ch, patcher)
	})
}
