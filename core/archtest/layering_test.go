package archtest

import (
	"os/exec"
	"sort"
	"strings"
	"testing"
)

const module = "github.com/niq-run/niq/"

// layer ranks a core package by its group. A package may import packages in
// its own group or a lower one, never a higher one:
//
//	itfs    contracts: no implementation, no IO
//	kit     parts: something a worker holds or embeds; starts nothing on its own
//	runtime mechanisms: make workers exist, connect and recover; never a worker
//	workers finished workers: they may use everything below
func layer(pkg string) int {
	switch {
	case strings.HasPrefix(pkg, "core/itfs/"):
		return 0
	case strings.HasPrefix(pkg, "core/kit/"):
		return 1
	case strings.HasPrefix(pkg, "core/runtime/"):
		return 2
	case strings.HasPrefix(pkg, "core/workers/"):
		return 3
	}
	return -1
}

// workerEdges lists the worker -> worker imports that have been declared. The
// default is still "a peer is reached over the bus": importing another worker
// pins you to its Go implementation and removes the option of replacing it, so
// an edge needs a reason recorded here — and the test fails until one is. This
// is a declaration point, not a ban: a genuine need is expected to appear and
// be justified, case by case, rather than be reasoned away.
var workerEdges = map[[2]string]string{
	// reason-family pure engines share the transcript model and prompt/context
	// helpers as implementation libraries, not as independent workers.
	{"core/workers/reason/compactor", "core/workers/reason/prompt"}:     "compactor uses workspace-guide prompt helpers for digest placement",
	{"core/workers/reason/compactor", "core/workers/reason/transcript"}: "compactor consumes transcript.Fork and the shared transcript estimator",
	{"core/workers/reason/context", "core/workers/reason/prompt"}:       "context breakdown attributes system-prompt and program sections",
	{"core/workers/reason/context", "core/workers/reason/transcript"}:   "context breakdown uses transcript.EstimateByKind and transcript estimation",
}

func isUnder(pkg, parent string) bool {
	return pkg == parent || strings.HasPrefix(pkg, parent+"/")
}

func TestCoreLayering(t *testing.T) {
	out, err := exec.Command(
		"go", "list", "-f", `{{.ImportPath}} {{join .Imports " "}}`,
		module+"core/...",
	).Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}

	var violations []string
	pkgs, edges := 0, 0
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || !strings.HasPrefix(fields[0], module) {
			continue
		}
		pkg := strings.TrimPrefix(fields[0], module)
		if layer(pkg) < 0 { // core/archtest itself
			continue
		}
		pkgs++
		for _, imp := range fields[1:] {
			if !strings.HasPrefix(imp, module+"core/") {
				continue
			}
			dep := strings.TrimPrefix(imp, module)
			if layer(dep) < 0 {
				continue
			}
			edges++

			if layer(dep) > layer(pkg) {
				violations = append(violations, pkg+" -> "+dep+" (higher layer)")
				continue
			}
			// Both are workers: only family-internal edges are allowed.
			if layer(pkg) == 3 && layer(dep) == 3 && !isUnder(pkg, dep) && !isUnder(dep, pkg) {
				if _, ok := workerEdges[[2]string{pkg, dep}]; !ok {
					violations = append(violations, pkg+" -> "+dep+" (worker -> worker)")
				}
			}
		}
	}

	sort.Strings(violations)
	for _, v := range violations {
		t.Errorf("layering violation: %s", v)
	}

	// A pass with nothing parsed would be vacuous: go list must really have
	// produced the package graph and the internal edges we claim to check.
	if pkgs < 20 || edges < 50 {
		t.Fatalf("go list parsed too little: %d packages, %d internal edges", pkgs, edges)
	}
}
