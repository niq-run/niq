package credential

import "github.com/niq-run/niq/core/kit/baseworkertest"

func withTestMailbox(w baseworkertest.InboxSetter) {
	baseworkertest.Install(w)
}
