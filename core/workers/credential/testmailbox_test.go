package credential

import "github.com/niq-run/niq/core/kit/baseworkertest"

func withTestMailbox(w baseworkertest.MailboxSetter) {
	baseworkertest.Install(w)
}
