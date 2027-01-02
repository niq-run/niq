package baseworker

import (
	"context"

	"github.com/niq-run/niq/core/kit/mailboxtest"
)

// withTestMailbox injects the lightweight test mailbox required by BaseWorker.
func withTestMailbox(w BaseWorker) BaseWorker {
	ch := w.LegacyChannel()
	w.SetMailboxOpener(func(ctx context.Context, _ string) (Mailbox, error) {
		return mailboxtest.New(ctx, ch)
	})
	return w
}
