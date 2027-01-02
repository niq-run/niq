// Package baseworkertest wires test-only runtime collaborators into
// BaseWorker-based workers. It must not be imported by production code.
package baseworkertest

import (
	"context"

	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/kit/baseworker"
	"github.com/niq-run/niq/core/kit/mailboxtest"
)

// MailboxSetter is the BaseWorker injection method, promoted to every worker
// embedding BaseWorker.
type MailboxSetter interface {
	SetMailboxOpener(baseworker.MailboxOpener)
}

type legacyChannelProvider interface {
	LegacyChannel() corebus.WorkerSideChannel
}

// Install injects the in-memory test mailbox into w, using its transitional
// direct channel while the standalone adapter is still on the legacy path.
func Install(w MailboxSetter) {
	var ch corebus.WorkerSideChannel
	if p, ok := any(w).(legacyChannelProvider); ok {
		ch = p.LegacyChannel()
	}
	w.SetMailboxOpener(func(ctx context.Context, _ string) (baseworker.Mailbox, error) {
		return mailboxtest.New(ctx, ch)
	})
}
