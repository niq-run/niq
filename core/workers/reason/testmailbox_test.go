package reason

import "github.com/niq-run/niq/core/kit/baseworkertest"

// withTestMailbox injects the test mailbox required by BaseWorker before a
// worker starts.
func withTestMailbox(w baseworkertest.MailboxSetter) {
	baseworkertest.Install(w)
}
