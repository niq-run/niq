# archtest — the executable layering rule

`archtest` is a **test-only package: it carries no production code.** `doc.go`
exists only so the package builds and can hold its doc; the entire behavior lives
in `layering_test.go`. It turns the `core/` ladder (`itfs ← kit ← runtime ←
workers`) from a convention into a rule the build enforces: the compiler catches
import cycles, this test catches an edge that points the wrong way.

## What it reads

`TestCoreLayering` shells out to `go list -f '{{.ImportPath}} {{join .Imports " "}}'
github.com/niq-run/niq/core/...` and walks the **direct, non-test** import edges
of the tree. `layer()` ranks each package by prefix — `core/itfs/` → 0, `core/kit/`
→ 1, `core/runtime/` → 2, `core/workers/` → 3, anything else (e.g. `archtest`
itself) → -1, skipped.

## What it forbids

For each internal edge `pkg → dep`, an edge is a violation when `layer(dep) >
layer(pkg)` (an upward import). A worker → worker edge (`layer == 3` for both) is
additionally a violation unless one package is `isUnder` the other (same family,
e.g. `reason/transcript` under `reason`) or the pair is declared in `workerEdges`.
The test also **refuses to pass vacuously**: if `go list` parsed fewer than 20
packages or 50 internal edges, it fails rather than reporting zero violations.

## Declaring a worker → worker edge

A cross-family worker import needs one line in the `workerEdges`
`map[[2]string]string`, keyed `{importer, imported}` with its reason. It is a
declaration point, not a ban — a genuine need is expected to appear and be
justified, not reasoned away. Today it holds only the reason family: `coding →
reason` (reuses the engine and default toolkit) and `coding → reason/transcript`
(builds a transcript from the shared type).

```go
var workerEdges = map[[2]string]string{
	{"core/workers/coding", "core/workers/reason"}:            "reason family: ...",
	{"core/workers/coding", "core/workers/reason/transcript"}: "reason family: ...",
}
```
