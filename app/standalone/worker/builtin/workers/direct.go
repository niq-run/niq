package workers

import (
	"github.com/niq-run/niq/app/standalone/worker/builtin"
)

// Direct returns the assembly-injected infrastructure workers in startup
// order. Their ids, types, grants and construction are fixed in code: none is
// registered as a spawnable type, none has a workers.json declaration, and
// removing one here removes it from every project on the next start.
//
// The declarative types (reason, workspace, niq, mcp) remain in Register.
func Direct(ctx builtin.BuildContext) ([]builtin.Direct, error) {
	program, err := directProgram(ctx)
	if err != nil {
		return nil, err
	}
	ds := []builtin.Direct{
		directHost(ctx),
		directDirectory(ctx),
		directHistory(ctx),
		directTimer(ctx),
		program,
	}
	for i := range ds {
		ds[i].Spec = ctx.WithMailbox(ds[i].Spec)
	}
	return ds, nil
}
