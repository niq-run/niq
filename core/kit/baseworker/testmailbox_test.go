package baseworker

import (
	"context"

	corebus "github.com/niq-run/niq/core/itfs/bus"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
	"github.com/niq-run/niq/core/kit/mailboxtest"
)

// withTestMailbox injects the lightweight test mailbox required by BaseWorker.
func withTestMailbox(w BaseWorker) BaseWorker {
	w.SetMailboxOpener(func(ctx context.Context, _ string, ch corebus.WorkerSideChannel, patcher coreworker.ConfigPatcher) (Mailbox, error) {
		return mailboxtest.New(ctx, ch, patcher)
	})
	return w
}
