package baseworker

import (
	"context"

	"github.com/niq-run/niq/core/kit/mailboxtest"
)

// withTestMailbox injects the lightweight test mailbox required by BaseWorker.
func withTestMailbox(w BaseWorker) BaseWorker {
	ch := w.LegacyChannel()
	w.SetInboxOpener(func(ctx context.Context, _ string) (InboxBackend, error) {
		return mailboxtest.New(ctx, ch)
	})
	return w
}
