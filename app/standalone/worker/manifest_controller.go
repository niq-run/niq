package worker

import (
	"context"
	"errors"
	"fmt"
	"github.com/niq-run/niq/app/standalone/worker/builtin"
	"github.com/niq-run/niq/app/standalone/worker/process"
	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
	"github.com/niq-run/niq/core/kit/helper"
	"os"
	"strings"
	"unicode"
)

// Protected implements worker.ManifestController.
func (b *manifestController) Protected(id string) bool { return b.isProtected(id) }

// Create validates and records a declaration for a worker, seeding the bus
// identity from opts.Identity first (a creation-only seed that never overwrites
// a durable ACL). It does not start an instance or provision a credential;
// callers compose activation through EnsureActive.
func (b *manifestController) Create(ctx context.Context, spec coreworker.WorkerManifest, opts coreworker.CreateOptions) (coreworker.WorkerInfo, error) {
	placement := placementOfSpec(spec)
	if err := b.validateCreate(spec, placement); err != nil {
		return coreworker.WorkerInfo{}, err
	}
	if err := b.checkParamRefs(spec.Params); err != nil {
		return coreworker.WorkerInfo{}, err
	}
	if spec.ID != "" {
		l := b.idLock(spec.ID)
		l.Lock()
		defer l.Unlock()
	}
	if opts.Ephemeral {
		info, err := b.createEphemeral(spec, opts)
		if err == nil {
			b.ephemeralMu.Lock()
			b.ephemeral[spec.ID] = true
			b.ephemeralMu.Unlock()
		}
		return info, err
	}
	if placement == coreworker.PlacementInProcess && spec.ID == "" {
		// The builder may derive the id (e.g. a workspace from its path). Resolve it
		// before writing the declaration so the manifest and reply use the same id.
		resolved, err := b.types.Build(spec)
		if err != nil {
			return coreworker.WorkerInfo{}, err
		}
		spec = resolved.Manifest
		if err := b.validateCreate(spec, placement); err != nil {
			return coreworker.WorkerInfo{}, err
		}
	}
	m := b.manifestFromSpec(spec)
	m.Placement = placement
	rollbackIdentity, err := b.seedIdentity(spec, opts, placement)
	if err != nil {
		return coreworker.WorkerInfo{}, err
	}
	if err := b.manifests.Add(&m); err != nil {
		rollbackIdentity()
		return coreworker.WorkerInfo{}, err
	}
	return b.infoFor(&m), nil
}

// seedIdentity initializes a durable bus identity from the creation-only seed
// before the declaration is written. The identity is the durable ACL owner:
// an empty seed leaves field defaults to the type's connect-time or process
// provisioning path, while a supplied seed is written once here and never
// overwritten by later activation. The returned rollback removes the identity
// if the manifest write fails.
func (b *manifestController) seedIdentity(spec coreworker.WorkerManifest, opts coreworker.CreateOptions, placement coreworker.Placement) (func(), error) {
	noop := func() {}
	seed := opts.Identity
	if len(seed.PublishAllow) == 0 && len(seed.SubscribeAllow) == 0 && len(seed.AcceptFrom) == 0 {
		return noop, nil
	}
	if b.bus == nil {
		return noop, fmt.Errorf("worker %s: no bus identity control plane", spec.ID)
	}
	var idt corebus.Identity
	if placement == coreworker.PlacementInProcess {
		idt = corebus.Identity{
			WorkerID:       spec.ID,
			Type:           spec.Type,
			PublishAllow:   seed.PublishAllow,
			SubscribeAllow: seed.SubscribeAllow,
			AcceptFrom:     seed.AcceptFrom,
		}
	} else {
		idt = process.BuildRemoteIdentity(&process.IdentitySpec{
			ID:            spec.ID,
			Type:          spec.Type,
			Publish:       seed.PublishAllow,
			Subscriptions: seed.SubscribeAllow,
			AcceptFrom:    seed.AcceptFrom,
		})
	}
	if err := b.bus.Register(idt); err != nil {
		return noop, err
	}
	return func() { _ = b.bus.Unregister(spec.ID) }, nil
}

// validateWorkerID accepts any name that can serve as a bus identity and an
// event map key. Only characters that would make the id unaddressable or
// ambiguous are rejected: whitespace, path separators, '@' (the mention
// prefix), control characters, and the two relative-path names.
func validateWorkerID(id string) error {
	if id == "." || id == ".." {
		return fmt.Errorf("id %q is reserved", id)
	}
	for _, r := range id {
		if unicode.IsSpace(r) || unicode.IsControl(r) || r == '/' || r == '\\' || r == '@' {
			return fmt.Errorf("id must not contain whitespace, slashes, '@' or control characters")
		}
	}
	return nil
}

func (b *manifestController) validateCreate(spec coreworker.WorkerManifest, placement coreworker.Placement) error {
	if spec.Type == "" {
		return fmt.Errorf("type is required")
	}
	if builtin.IsDirectBuiltinType(spec.Type) {
		return fmt.Errorf("type %q is a built-in infrastructure worker provided by the assembly and cannot be declared", spec.Type)
	}
	// An explicit id must be usable as a bus identity and an event map key. An
	// empty one is only legal where a builder can derive it (a workspace from its
	// path), so the non-in-process placements — which have no builder — require
	// it. The id is not restricted to ASCII: state and log directories encode it
	// with helper.DirName, which stays collision-free for any string.
	if spec.ID == "" {
		if placement != coreworker.PlacementInProcess {
			return fmt.Errorf("id is required for placement %s", placement)
		}
	} else if err := validateWorkerID(spec.ID); err != nil {
		return err
	}
	if spec.ID != "" && b.isBuiltin(spec.ID) {
		return fmt.Errorf("worker %s is a built-in worker provided by the assembly", spec.ID)
	}
	if err := ValidateMeta(Manifest{Label: spec.Label, Tags: spec.Tags, Description: spec.Description}); err != nil {
		return err
	}
	if spec.ID != "" {
		if _, ok, err := b.manifests.Get(spec.ID); err != nil {
			return err
		} else if ok {
			return fmt.Errorf("worker %s already exists", spec.ID)
		}
		if b.manager != nil && b.manager.Has(spec.ID) {
			return fmt.Errorf("worker %s already exists", spec.ID)
		}
		if b.bus != nil {
			if _, ok := b.bus.Lookup(spec.ID); ok {
				return fmt.Errorf("worker %s already exists", spec.ID)
			}
		}
	}
	switch placement {
	case coreworker.PlacementInProcess:
		if len(spec.Command) > 0 || spec.Cwd != "" {
			return fmt.Errorf("placement in-process does not take command/cwd")
		}
		return b.types.Validate(spec)
	case coreworker.PlacementManagedProcess:
		if b.supervisor == nil {
			return fmt.Errorf("placement managed-process needs a bus: no process supervisor configured")
		}
		if len(spec.Command) == 0 {
			return fmt.Errorf("command is required for placement managed-process")
		}
		if err := validateProcessLaunch(spec); err != nil {
			return err
		}
		return builtin.ValidateProcessParams(spec.Params)
	case coreworker.PlacementUnmanagedProcess:
		if len(spec.Command) > 0 {
			return fmt.Errorf("placement unmanaged-process must not carry a command: it starts itself")
		}
		if len(spec.Params) > 0 {
			return fmt.Errorf("placement unmanaged-process cannot carry params: the host has no channel to pass them to a self-started worker")
		}
		if b.signer == nil || b.bus == nil {
			return fmt.Errorf("placement unmanaged-process needs a bus identity control plane")
		}
		return nil
	}
	return nil
}

func validateProcessLaunch(spec coreworker.WorkerManifest) error {
	if strings.TrimSpace(spec.Command[0]) == "" {
		return fmt.Errorf("command[0] is empty")
	}
	if spec.Cwd != "" {
		info, err := os.Stat(spec.Cwd)
		if err != nil {
			return fmt.Errorf("cwd %q: %w", spec.Cwd, err)
		}
		if !info.IsDir() {
			return fmt.Errorf("cwd %q is not a directory", spec.Cwd)
		}
	}
	return nil
}

// createEphemeral declares no manifest and writes no durable identity: it mints
// a credential into the in-memory identity tier and returns. The worker
// disappears when its connection closes (the assembly revokes temp identities on
// worker.gone), so session-scoped helpers do not accumulate.
func (b *manifestController) createEphemeral(spec coreworker.WorkerManifest, opts coreworker.CreateOptions) (coreworker.WorkerInfo, error) {
	if spec.ID == "" {
		return coreworker.WorkerInfo{}, fmt.Errorf("ephemeral worker requires an id")
	}
	if b.signer == nil {
		return coreworker.WorkerInfo{}, fmt.Errorf("ephemeral worker %s: no token signer configured", spec.ID)
	}
	if spec.Placement != "" && spec.Placement != coreworker.PlacementUnmanagedProcess {
		return coreworker.WorkerInfo{}, fmt.Errorf("ephemeral worker %s must use unmanaged-process", spec.ID)
	}
	tok, err := b.signer.Mint(spec.ID, 0) // no expiry: lifetime is the connection
	if err != nil {
		return coreworker.WorkerInfo{}, err
	}
	r, ok := b.bus.(interface {
		RememberEphemeral(workerID, credential string) error
	})
	if !ok {
		return coreworker.WorkerInfo{}, fmt.Errorf("ephemeral worker %s: bus identity controller cannot hold ephemeral credentials", spec.ID)
	}
	if err := r.RememberEphemeral(spec.ID, tok); err != nil {
		return coreworker.WorkerInfo{}, err
	}
	idt := process.BuildRemoteIdentity(&process.IdentitySpec{
		ID:            spec.ID,
		Type:          spec.Type,
		Publish:       opts.Identity.PublishAllow,
		Subscriptions: opts.Identity.SubscribeAllow,
		AcceptFrom:    opts.Identity.AcceptFrom,
	})
	if err := process.RegisterTempIdentity(b.registry, idt); err != nil {
		if f, ok := b.bus.(interface{ ForgetEphemeral(string) }); ok {
			f.ForgetEphemeral(spec.ID)
		}
		return coreworker.WorkerInfo{}, err
	}
	return coreworker.WorkerInfo{
		ID:        spec.ID,
		Type:      spec.Type,
		Placement: coreworker.PlacementUnmanagedProcess,
		State:     "running",
	}, nil
}

// Update applies a partial edit to a worker's manifest. Nothing is (re)started:
// params are construction input, so a running instance follows the edit on its
// next start, and display metadata is cosmetic.
//
// `params` MERGES: only the given keys change, and a nil value removes that key
// (JSON null clears). A call that repoints one field therefore cannot clobber
// the rest by omission, which is what makes a self-service edit (a niq worker
// repointing its link) safe against a concurrent edit made elsewhere.
func (b *manifestController) Update(_ context.Context, id string, patch coreworker.WorkerPatch) (coreworker.WorkerInfo, error) {
	l := b.idLock(id)
	l.Lock()
	defer l.Unlock()
	if b.isBuiltin(id) {
		return coreworker.WorkerInfo{}, fmt.Errorf("worker %s is a built-in worker and cannot be modified", id)
	}

	m, err := b.manifest(id)
	if err != nil {
		return coreworker.WorkerInfo{}, err
	}
	next := *m
	if patch.Label != nil {
		next.Label = *patch.Label
	}
	if patch.Tags != nil {
		next.Tags = patch.Tags
	}
	if patch.Description != nil {
		next.Description = *patch.Description
	}
	if patch.Subscribe != nil {
		next.Subscribe = append([]event.EventPattern(nil), patch.Subscribe...)
	}
	if patch.Params != nil {
		merged := make(map[string]any, len(m.Params)+len(patch.Params))
		for k, v := range m.Params {
			merged[k] = v
		}
		for k, v := range patch.Params {
			if v == nil {
				delete(merged, k)
				continue
			}
			merged[k] = v
		}
		if len(merged) == 0 {
			next.Params = nil
		} else {
			next.Params = merged
		}
	}
	// Validate the RESULT, not the patch: metadata limits apply to the whole
	// manifest, and params are checked by the placement that consumes them.
	if err := ValidateMeta(next); err != nil {
		return coreworker.WorkerInfo{}, err
	}
	if err := b.validateParams(next); err != nil {
		return coreworker.WorkerInfo{}, err
	}
	if err := b.checkParamRefs(next.Params); err != nil {
		return coreworker.WorkerInfo{}, err
	}
	if patch.Subscribe != nil {
		if err := b.validateSubscribe(id, patch.Subscribe); err != nil {
			return coreworker.WorkerInfo{}, err
		}
	}
	if err := b.manifests.Update(&next); err != nil {
		return coreworker.WorkerInfo{}, err
	}
	b.logf("[worker %s] updated %s", b.projectID, id)
	return b.infoFor(&next), nil
}

// validateSubscribe checks every runtime subscription is covered by the
// identity's durable SubscribeAllow.
func (b *manifestController) validateSubscribe(id string, patterns []event.EventPattern) error {
	if b.bus == nil {
		return nil
	}
	idt, ok := b.bus.Lookup(id)
	if !ok {
		return fmt.Errorf("worker %s has no bus identity", id)
	}
	for _, want := range patterns {
		covered := false
		for _, allow := range idt.SubscribeAllow {
			if helper.EventPatternCovers(allow, want) {
				covered = true
				break
			}
		}
		if !covered {
			return fmt.Errorf("subscribe %+v is not covered by SubscribeAllow", want)
		}
	}
	return nil
}

// manifestFromSpec lowers a spec into a manifest for THIS project, resolving
// the template-layer "{project}" placeholder. Every manifest the controller writes
// goes through it, so a worker created from a form and a worker seeded from a
// template end up with identical, fully-resolved params.
func (b *localState) manifestFromSpec(spec coreworker.WorkerManifest) Manifest {
	return Instantiate(spec, b.projectID)
}

// validateParams checks a manifest's params against whatever consumes them: a
// type's builder for in-process workers, the child environment for
// managed-process, and nothing at all for a self-started worker.
func (b *localState) validateParams(m Manifest) error {
	switch PlacementOf(m) {
	case coreworker.PlacementUnmanagedProcess:
		if len(m.Params) > 0 {
			return fmt.Errorf("placement unmanaged-process cannot carry params: the host has no channel to pass them to a self-started worker")
		}
		return nil
	case coreworker.PlacementManagedProcess:
		return builtin.ValidateProcessParams(m.Params)
	default:
		if b.types == nil {
			return fmt.Errorf("worker %s: no type registry to validate params", m.ID)
		}
		return b.types.Validate(m)
	}
}

// checkParamRefs validates every credential reference in params: a `vault://`
// entry must exist, a `file:////` path must be readable. `env://` is not checked
// (the launch environment decides). Literals pass, and nothing is rewritten:
// the declaration stores exactly what the caller gave it.
//
// The walk is recursive because a credential can live inside a nested structure
// (mcp's servers[].headers). It is driven by the reference syntax itself, not by
// a per-type declaration: a schema field saying "this is secret" would have to
// be matched by every writer, and the value already says so.
func (b *localState) checkParamRefs(params map[string]any) error {
	if b.secrets == nil || len(params) == 0 {
		return nil
	}
	var errs []error
	var walk func(path string, v any)
	walk = func(path string, v any) {
		switch node := v.(type) {
		case string:
			if err := b.secrets.Check(node); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", path, err))
			}
		case map[string]any:
			for k, child := range node {
				walk(path+"."+k, child)
			}
		case []any:
			for i, child := range node {
				walk(fmt.Sprintf("%s[%d]", path, i), child)
			}
		}
	}
	for k, v := range params {
		walk(k, v)
	}
	return errors.Join(errs...)
}

// Archive moves a declaration in or out of the archived set. It does not stop
// or start the runtime instance; callers compose LifecycleController.Deactivate
// before archiving and EnsureActive after restoring.
func (b *manifestController) Archive(_ context.Context, id string, archived bool) error {
	l := b.idLock(id)
	l.Lock()
	defer l.Unlock()
	if b.isProtected(id) {
		return fmt.Errorf("worker %s is protected and cannot be archived", id)
	}
	if archived {
		if b.isArchived(id) {
			return nil
		}
		if _, err := b.manifest(id); err != nil {
			return err
		}
		if err := b.manifests.Archive(id, true); err != nil {
			return err
		}
		b.dropRuntimeIdentity(id)
		b.logf("[worker %s] archived %s", b.projectID, id)
		return nil
	}
	if !b.isArchived(id) {
		if _, err := b.manifest(id); err != nil {
			return err
		}
		return nil
	}
	if err := b.manifests.Archive(id, false); err != nil {
		return err
	}
	b.logf("[worker %s] unarchived %s", b.projectID, id)
	return nil
}

// Delete removes a declaration and unregisters its durable bus identity. The
// runtime instance must already be torn down by LifecycleController.Destroy.
func (b *manifestController) Delete(_ context.Context, id string) error {
	l := b.idLock(id)
	l.Lock()
	defer l.Unlock()
	if b.isProtected(id) {
		return fmt.Errorf("worker %s is protected and cannot be destroyed", id)
	}
	if b.isBuiltin(id) {
		return fmt.Errorf("worker %s is a built-in worker and cannot be deleted", id)
	}
	if err := b.manifests.Delete(id); err != nil {
		return err
	}
	if b.engine != nil && b.engine.Channel(id) != nil {
		b.engine.Disconnect(id)
	}
	if b.bus != nil {
		if err := b.bus.Unregister(id); err != nil {
			return err
		}
	}
	b.logf("[worker %s] deleted %s", b.projectID, id)
	return nil
}

func (b *manifestController) infoFor(m *Manifest) coreworker.WorkerInfo {
	vi := coreworker.WorkerInfo{
		ID:          m.ID,
		Type:        m.Type,
		Placement:   PlacementOf(*m),
		State:       "stopped",
		Label:       m.Label,
		Tags:        m.Tags,
		Description: m.Description,
		Params:      m.Params,
		Subscribe:   append([]event.EventPattern(nil), m.Subscribe...),
		Protected:   b.isProtected(m.ID),
	}
	switch vi.Placement {
	case coreworker.PlacementManagedProcess:
		if b.supervisor != nil {
			if st, ok := b.supervisor.Get(m.ID); ok {
				vi.State = st.State
			}
		}
	case coreworker.PlacementUnmanagedProcess:
		// Nothing local to report: it is "stopped" from this host's point of
		// view (whether it is connected is the registry's business).
	default:
		if b.manager != nil {
			for _, wi := range b.manager.List("") {
				if wi.ID == m.ID {
					vi.State = wi.State
				}
			}
		}
	}
	return vi
}

// Get returns one active worker's view. An archived worker is not part of the
// active set and reports ok=false; restore it through Archive(id, false).
func (b *manifestController) Get(id string) (coreworker.WorkerInfo, bool, error) {
	if e, ok := b.builtin(id); ok {
		return b.builtinInfo(e), true, nil
	}
	m, ok, err := b.manifests.Get(id)
	if err != nil {
		return coreworker.WorkerInfo{}, false, err
	}
	if ok {
		return b.infoFor(m), true, nil
	}
	// Not active. An archived worker keeps a suspended entry (archiving keeps
	// its snapshot so a restore can resume), and it must not resurface in the
	// active view.
	if b.isArchived(id) {
		return coreworker.WorkerInfo{}, false, nil
	}
	// A live worker that has no manifest yet (a spawn in flight).
	if b.manager != nil {
		for _, wi := range b.manager.List("") {
			if wi.ID == id {
				return coreworker.WorkerInfo{ID: wi.ID, Type: wi.Type, Placement: coreworker.PlacementInProcess, State: wi.State}, true, nil
			}
		}
	}
	if b.supervisor != nil {
		if st, ok := b.supervisor.Get(id); ok {
			return coreworker.WorkerInfo{ID: st.ID, Type: st.Type, Placement: coreworker.PlacementManagedProcess, State: st.State}, true, nil
		}
	}
	return coreworker.WorkerInfo{}, false, nil
}

// List returns the manifests of one set (active or archived) plus any live
// worker not (yet) declared. An archived worker is materialized in the archived
// view with Archived=true so a display layer can tell the two apart.
func (b *manifestController) List(archived bool) []coreworker.WorkerInfo {
	manifests, err := b.manifests.List(archived)
	if err != nil {
		b.logf("[worker %s] list manifests: %v", b.projectID, err)
	}
	archivedIDs := map[string]bool{}
	if !archived {
		if other, err := b.manifests.List(true); err == nil {
			for _, m := range other {
				archivedIDs[m.ID] = true
			}
		}
	}
	seen := make(map[string]bool, len(manifests))
	out := make([]coreworker.WorkerInfo, 0, len(manifests))
	if !archived {
		for _, vi := range b.builtinInfos() {
			seen[vi.ID] = true
			out = append(out, vi)
		}
	}
	for _, m := range manifests {
		if seen[m.ID] {
			continue
		}
		seen[m.ID] = true
		vi := b.infoFor(m)
		vi.Archived = archived
		out = append(out, vi)
	}
	if archived {
		return out
	}
	if b.manager != nil {
		for _, wi := range b.manager.List("") {
			if seen[wi.ID] || archivedIDs[wi.ID] {
				continue
			}
			out = append(out, coreworker.WorkerInfo{ID: wi.ID, Type: wi.Type, Placement: coreworker.PlacementInProcess, State: wi.State})
		}
	}
	if b.supervisor != nil {
		for _, st := range b.supervisor.List() {
			if seen[st.ID] || archivedIDs[st.ID] {
				continue
			}
			out = append(out, coreworker.WorkerInfo{ID: st.ID, Type: st.Type, Placement: coreworker.PlacementManagedProcess, State: st.State})
		}
	}
	return out
}

// manifestController is the standalone ManifestController implementation. It
// embeds the shared local state for low-level dependencies and owns the
// declaration-side behavior directly (no forwarding facade).
type manifestController struct{ *localState }

var _ coreworker.ManifestController = (*manifestController)(nil)
