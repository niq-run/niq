package reason

import (
	"log"

	"github.com/niq-run/niq/core/itfs/event"
)

// processExtension routes everything that is not a core lifecycle/tool/input
// branch to the registered extension handlers (provider.*, readme, program.*,
// workspace.*, context.compress, message/request capabilities, etc.). It runs
// with w.mu held by process.
func (w *BaseReasonWorker) processExtension(evt event.Event) {
	if !w.DispatchExtension(evt) {
		log.Printf("[reason %s] no extension for event %s", w.ID(), evt.Type)
	}
}
