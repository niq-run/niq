// Package migrate converts legacy project and template files to the schema-2
// layout:
//
//	project.json            metadata only
//	workers.json            active declarations
//	workers.archived.json   archived declarations
//	root_secret             token-signing secret (project root, not id/)
//
// It is the ONLY code that reads the legacy shape. The runtime reads schema 2
// exclusively, so compatibility branches do not leak into the worker model or
// project storage.
package migrate

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/niq-run/niq/app/standalone/credentials"
	"github.com/niq-run/niq/app/standalone/helper"
	"github.com/niq-run/niq/app/standalone/store/identity"
	projworker "github.com/niq-run/niq/app/standalone/worker"
	projbuiltin "github.com/niq-run/niq/app/standalone/worker/builtin"
	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
)

const schemaVersion = 2

// SecretsCompatibilityVersion is the one-time conversion of the shared vault
// from legacy raw string files to versioned structured secret envelopes
// (niq.secret.v1). The marker lives next to the vault directory, never inside
// it, so it never appears in the credential list.
const SecretsCompatibilityVersion = 1

// CompatibilityVersion is the current compatibility protocol version. It is
// one number covering every on-disk shape a project (or a templates directory)
// carries — project.json, workers.json, workers.archived.json, identities.json
// and worker state snapshots. Bump it whenever a one-time in-place rewrite is
// added below; a directory whose marker already carries this version is left
// alone at startup.
//
// The marker is one file, <dir>/.compatibility, holding the decimal version.
// It is written only after every migration step finishes; a step skipped
// because a derivative state file was temporarily unreadable leaves the marker
// at its old version so the next startup retries. When the migration code is
// retired at release, this file and the compatibility gate go with it.
const CompatibilityVersion = 6

// compatibilityFile is the single version marker for all file shapes in dir.
const compatibilityFile = ".compatibility"

// Migration is triggered at startup (gateway start scans every project and the
// shared templates; a project process also ensures its own directory before
// reading it). The marker makes the steady state one small read per startup.
// Two processes can still enter the slow path for the same directory at once
// (startup plus a linked project, or an externally started runtime), and the
// steps rewrite the same files, so the slow path holds a per-directory lock.
const (
	migrateLockName  = ".migrate.lock"
	migrateLockWait  = 20 * time.Second
	migrateLockStale = 2 * time.Minute
)

func compatibilityPath(dir string) string { return filepath.Join(dir, compatibilityFile) }

// compatible reports whether dir already carries a marker at or beyond the
// current compatibility version. A missing, unreadable or malformed marker
// reads as not compatible and falls through to the migration.
func compatible(dir string) bool {
	raw, err := os.ReadFile(compatibilityPath(dir))
	if err != nil {
		return false
	}
	v, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	return err == nil && v >= CompatibilityVersion
}

func markCompatible(dir string) error {
	path := compatibilityPath(dir)
	return writeFileAtomic(path, []byte(strconv.Itoa(CompatibilityVersion)+"\n"))
}

// EnsureProject brings dir's compatibility state up to date. In steady state
// this is one read of the marker; only when the marker is missing or older
// does it take the per-directory lock, run the idempotent migration steps, and
// write the new marker.
//
// It is idempotent and leaves project.json.bak / identities.json.bak behind
// for inspection. It holds a per-directory lock for the whole conversion:
// concurrent callers (another process, another goroutine) would otherwise race
// on the read-modify-write of workers.json / identities.json and surface a
// transient "project not found" from a read that happened mid-migration.
func EnsureProject(dir string) error {
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		// No project directory: nothing to migrate (and creating a lock here
		// would bring a phantom project into existence).
		return nil
	}
	if compatible(dir) {
		return nil
	}
	unlock, err := lockProject(dir)
	if err != nil {
		return err
	}
	defer unlock()
	if compatible(dir) {
		return nil
	}
	complete, err := ensureProjectLocked(dir)
	if err != nil {
		return err
	}
	if !complete {
		// A derivative state file was unreadable; leave the marker alone so the
		// next startup retries those state moves.
		return nil
	}
	return markCompatible(dir)
}

// EnsureSecrets converts the shared vault at vaultDir to the structured
// secret envelope (kind=token) exactly once. It is safe to call before any
// worker resolves or writes credentials: a marker next to the vault makes the
// steady state one small read. Every legacy entry becomes kind=token with its
// original trimmed value; no content sniffing is performed, so a user's JSON
// credential stays a token literal.
func EnsureSecrets(vaultDir string) error {
	if vaultDir == "" {
		return nil
	}
	parent := filepath.Dir(vaultDir)
	base := filepath.Base(vaultDir)
	marker := filepath.Join(parent, "."+base+".compatibility")
	if versionFileAtLeast(marker, SecretsCompatibilityVersion) {
		return nil
	}
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return fmt.Errorf("migrate: create secrets parent: %w", err)
	}
	unlock, err := lockAt(filepath.Join(parent, "."+base+".migrate.lock"), vaultDir)
	if err != nil {
		return err
	}
	defer unlock()
	if versionFileAtLeast(marker, SecretsCompatibilityVersion) {
		return nil
	}
	store := credentials.New(vaultDir)
	metas, err := store.ListEntries()
	if err != nil {
		return err
	}
	for _, meta := range metas {
		entry, err := store.GetEntry(meta.Name)
		if err != nil {
			return fmt.Errorf("migrate: secrets %s: %w", meta.Name, err)
		}
		if err := store.PutEntry(meta.Name, entry); err != nil {
			return fmt.Errorf("migrate: secrets %s: %w", meta.Name, err)
		}
	}
	return writeFileAtomic(marker, []byte(strconv.Itoa(SecretsCompatibilityVersion)+"\n"))
}

func versionFileAtLeast(path string, want int) bool {
	raw, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	v, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	return err == nil && v >= want
}

// EnsureProjects runs EnsureProject over every project directory under root,
// for the gateway's startup pass. A bad project is logged and skipped so one
// broken directory cannot keep the others from being migrated or the gateway
// from starting.
func EnsureProjects(root string) error {
	entries, err := os.ReadDir(root)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("migrate: read projects %s: %w", root, err)
	}
	var errs []error
	for _, e := range entries {
		dir := filepath.Join(root, e.Name())
		fi, err := os.Stat(dir)
		if err != nil || !fi.IsDir() {
			continue
		}
		if err := EnsureProject(dir); err != nil {
			log.Printf("[migrate] %s: %v", dir, err)
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// lockProject takes the per-project migration lock. A lock is a directory,
// which is atomic to create on every supported OS; a crashed holder is
// reclaimed once its lock is older than migrateLockStale.
func lockProject(dir string) (func(), error) {
	return lockAt(filepath.Join(dir, migrateLockName), dir)
}

func lockAt(lock, subject string) (func(), error) {
	deadline := time.Now().Add(migrateLockWait)
	for {
		if err := os.Mkdir(lock, 0o755); err == nil {
			return func() { _ = os.Remove(lock) }, nil
		} else if !os.IsExist(err) {
			return nil, fmt.Errorf("migrate: lock %s: %w", subject, err)
		}
		if fi, err := os.Stat(lock); err == nil && time.Since(fi.ModTime()) > migrateLockStale {
			_ = os.Remove(lock)
			continue
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("migrate: %s is being migrated by another process", subject)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// ensureProjectLocked is EnsureProject without the marker check or lock.
// Caller holds it. complete is false when a derivative state file was
// unreadable and skipped, so the caller must leave the compatibility marker
// alone and retry on the next startup.
func ensureProjectLocked(dir string) (bool, error) {
	projectPath := filepath.Join(dir, "project.json")
	raw, err := os.ReadFile(projectPath)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("migrate: read project.json: %w", err)
	}
	var meta map[string]any
	if err := json.Unmarshal(raw, &meta); err != nil {
		return false, fmt.Errorf("migrate: parse project.json: %w", err)
	}

	workersPath := filepath.Join(dir, "workers.json")
	if version, ok := number(meta["schema_version"]); ok && int(version) >= schemaVersion {
		if _, err := os.Stat(workersPath); err == nil {
			complete := true
			// Already schema 2. Schema 2 is not released yet, so its worker-type
			// vocabulary is still being settled: bring a project written against an
			// older spelling up to date in place. This is a NAME normalization, not
			// a format change, so the schema version stays 2.
			if err := normalizeNames(dir); err != nil {
				return false, err
			}
			// Drop spawn params the reason family no longer accepts (goal/brief/
			// instruction/keep_tail), so an already-migrated project keeps starting.
			if err := stripRetiredParams(dir); err != nil {
				return false, err
			}
			// The retired coding worker is the reason worker now: rewrite its
			// type and normalize its workspace binding (params.workspace folds
			// into params.workspaces; the retired cwd fields are dropped), and
			// carry its label-update behavior over explicitly.
			if err := migrateCodingWorkers(dir); err != nil {
				return false, err
			}
			// A reason worker's provider selection used to ride its state
			// snapshot; the declaration is its home now.
			ok, err := migrateProviderSelection(dir)
			if err != nil {
				return false, err
			}
			complete = complete && ok
			// A reason worker's mounted programs used to ride its state
			// snapshot; the declaration is their home now.
			ok, err = migratePrograms(dir)
			if err != nil {
				return false, err
			}
			complete = complete && ok
			// A workspace's mount set used to ride its state snapshot; the
			// declaration is its home now.
			ok, err = migrateWorkspaceMounts(dir)
			if err != nil {
				return false, err
			}
			complete = complete && ok
			// The approval role used to ride the state snapshot; the
			// declaration is its home now.
			ok, err = migrateApproverToParams(dir)
			if err != nil {
				return false, err
			}
			complete = complete && ok
			// MCP lost its fixed/exposure modes: drop the retired keys so an
			// edited declaration passes the (now smaller) spawn contract.
			if err := stripMCPModes(dir); err != nil {
				return false, err
			}
			// host/directory/history/timer/program are assembly-injected
			// builtins now. Drop their legacy declarations; migration keeps
			// their state directories so the direct timer restores armed timers.
			removedBuiltins, err := stripDirectBuiltinManifests(dir)
			if err != nil {
				return false, err
			}
			// Identity data used to live inline in workers.json. Move it to the
			// bus identity store, which is now its single owner.
			if err := migrateInlineIdentities(dir); err != nil {
				return false, err
			}
			if err := removeRemovedBuiltinIdentities(dir, removedBuiltins); err != nil {
				return false, err
			}
			// Old defaults gave presence workers worker.discover instead of
			// worker.health; without the repair an upgraded project loses
			// host/timer from the directory roster.
			if err := repairPresenceGrants(dir); err != nil {
				return false, err
			}
			// The mcp worker gained credential-worker auth (credential.ensure);
			// extend the legacy default grant once so upgraded projects can use
			// token/OAuth server configs. Customized grants are left alone.
			if err := repairMCPCredentialGrant(dir); err != nil {
				return false, err
			}
			return complete, nil
		}
		// Metadata is already schema 2 but the active file is missing: create
		// an empty one rather than re-running the legacy conversion.
		if err := writeJSON(workersPath, map[string]any{"schema_version": schemaVersion, "workers": []any{}}); err != nil {
			return false, err
		}
		removedBuiltins, err := stripDirectBuiltinManifests(dir)
		if err != nil {
			return false, err
		}
		if err := removeRemovedBuiltinIdentities(dir, removedBuiltins); err != nil {
			return false, err
		}
		return true, nil
	}

	// Legacy project: split out metadata, worker declarations and archive.
	legacyWorkers, _ := meta["workers"].([]any)
	archivedMap, _ := meta["archived"].(map[string]any)
	identities, _ := readIdentities(filepath.Join(dir, "id", "identities.json"))

	active := make([]*projworker.Manifest, 0, len(legacyWorkers))
	archived := make([]*projworker.Manifest, 0)
	var identitiesOut []identity.Record
	var orphans []string
	var removedBuiltins []string
	known := map[string]bool{}

	for _, rawWorker := range legacyWorkers {
		wm, ok := rawWorker.(map[string]any)
		if !ok {
			continue
		}
		if projbuiltin.IsDirectBuiltinType(stringValue(wm["type"])) {
			id := stringValue(wm["id"])
			if id != "" {
				removedBuiltins = append(removedBuiltins, id)
			}
			log.Printf("[migrate] %s: dropping direct builtin declaration %s (type %s)", dir, id, stringValue(wm["type"]))
			continue
		}
		var legacy *legacyIdentity
		if ident, ok := identities[stringValue(wm["id"])]; ok {
			legacy = &ident
		}
		d, idt, err := convertWorker(wm, legacy)
		if err != nil {
			return false, err
		}
		known[d.ID] = true
		if idt != nil {
			identitiesOut = append(identitiesOut, *idt)
		}
		isArchived := boolValue(wm["archived"]) || boolValue(archivedMap[d.ID])
		if isArchived {
			archived = append(archived, &d)
		} else {
			active = append(active, &d)
		}
	}
	for id := range identities {
		if !known[id] {
			orphans = append(orphans, id)
		}
	}
	sort.Strings(orphans)

	// Backups before any write.
	if err := backup(projectPath); err != nil {
		return false, err
	}
	if src := filepath.Join(dir, "id", "identities.json"); fileExists(src) {
		_ = copyTo(src, filepath.Join(dir, "identities.json.bak"))
	}

	// New project metadata: only project-level fields survive.
	newMeta := map[string]any{"schema_version": schemaVersion}
	for _, k := range []string{"id", "created_at", "ports", "upload_dir"} {
		if v, ok := meta[k]; ok {
			newMeta[k] = v
		}
	}
	if err := writeJSON(projectPath, newMeta); err != nil {
		return false, err
	}
	if err := writeJSON(workersPath, map[string]any{"schema_version": schemaVersion, "workers": active}); err != nil {
		return false, err
	}
	if err := writeJSON(filepath.Join(dir, "workers.archived.json"), map[string]any{"schema_version": schemaVersion, "workers": archived}); err != nil {
		return false, err
	}
	if err := identity.MergeRecords(filepath.Join(dir, "identities.json"), identitiesOut); err != nil {
		return false, fmt.Errorf("migrate: write identities: %w", err)
	}
	if err := removeRemovedBuiltinIdentities(dir, removedBuiltins); err != nil {
		return false, err
	}
	complete := true
	if err := migrateCodingWorkers(dir); err != nil {
		return false, err
	}
	ok, err := migrateProviderSelection(dir)
	if err != nil {
		return false, err
	}
	complete = complete && ok
	ok, err = migratePrograms(dir)
	if err != nil {
		return false, err
	}
	complete = complete && ok
	ok, err = migrateWorkspaceMounts(dir)
	if err != nil {
		return false, err
	}
	complete = complete && ok
	ok, err = migrateApproverToParams(dir)
	if err != nil {
		return false, err
	}
	complete = complete && ok
	if err := stripMCPModes(dir); err != nil {
		return false, err
	}

	// root_secret moves from id/ to the project root. The bytes are unchanged,
	// so existing remote tokens keep verifying.
	oldSecret := filepath.Join(dir, "id", "root_secret")
	newSecret := filepath.Join(dir, "root_secret")
	if fileExists(oldSecret) {
		if fileExists(newSecret) {
			// The root copy already exists; the old one is redundant.
			_ = os.Remove(oldSecret)
		} else if err := os.Rename(oldSecret, newSecret); err != nil {
			return false, fmt.Errorf("migrate: move root_secret: %w", err)
		}
	}
	_ = os.Chmod(newSecret, 0600)

	// Remove the old registry and (if empty) the id directory.
	_ = os.Remove(filepath.Join(dir, "id", "identities.json"))
	if entries, err := os.ReadDir(filepath.Join(dir, "id")); err == nil && len(entries) == 0 {
		_ = os.Remove(filepath.Join(dir, "id"))
	}

	if len(orphans) > 0 {
		log.Printf("[migrate] %s: discarded orphan identities: %s", dir, strings.Join(orphans, ", "))
	}
	if err := writeJSON(filepath.Join(dir, "migration-report.json"), map[string]any{
		"schema_version":    schemaVersion,
		"active_workers":    len(active),
		"archived_workers":  len(archived),
		"orphan_identities": orphans,
	}); err != nil {
		return false, err
	}
	if err := repairMCPCredentialGrant(dir); err != nil {
		return false, err
	}
	return complete, nil
}

// EnsureTemplates converts every legacy template.json under dir. Each template
// keeps its workers in the new declaration shape. Like EnsureProject it is
// marker-gated and called at startup, never per template read.
func EnsureTemplates(dir string) error {
	if compatible(dir) {
		return nil
	}
	fi, err := os.Stat(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("migrate: stat templates %s: %w", dir, err)
	}
	if !fi.IsDir() {
		return fmt.Errorf("migrate: templates %s is not a directory", dir)
	}
	unlock, err := lockProject(dir)
	if err != nil {
		return err
	}
	defer unlock()
	if compatible(dir) {
		return nil
	}
	if err := ensureTemplatesLocked(dir); err != nil {
		return err
	}
	return markCompatible(dir)
}

func ensureTemplatesLocked(dir string) error {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("migrate: read templates: %w", err)
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		path := filepath.Join(dir, e.Name(), "template.json")
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var tmpl map[string]any
		if err := json.Unmarshal(raw, &tmpl); err != nil {
			log.Printf("[migrate] template %s: parse: %v", path, err)
			continue
		}
		changed := stripMCPModesSet(tmpl)
		if migrateCodingWorkersSet(tmpl) {
			changed = true
		}
		if stripDirectBuiltinTemplate(tmpl) {
			changed = true
		}
		if changed {
			if err := writeJSON(path, tmpl); err != nil {
				return err
			}
		}
		if version, ok := number(tmpl["schema_version"]); ok && int(version) >= schemaVersion {
			continue
		}
		legacyWorkers, _ := tmpl["workers"].([]any)
		workers := make([]*projworker.Manifest, 0, len(legacyWorkers))
		for _, rawWorker := range legacyWorkers {
			wm, ok := rawWorker.(map[string]any)
			if !ok {
				continue
			}
			d, _, err := convertWorker(wm, nil)
			if err != nil {
				log.Printf("[migrate] template %s: %v", path, err)
				continue
			}
			workers = append(workers, &d)
		}
		if err := backup(path); err != nil {
			return err
		}
		newTmpl := map[string]any{"schema_version": schemaVersion, "workers": workers}
		if v, ok := tmpl["upload_dir"]; ok {
			newTmpl["upload_dir"] = v
		}
		if err := writeJSON(path, newTmpl); err != nil {
			return err
		}
	}
	return nil
}

// stripDirectBuiltinManifests removes declarations for assembly-injected
// infrastructure types from a project's active and archived worker files. The
// declarations are no longer spawnable; standard direct ids are recreated by
// the assembly, while custom ids (e.g. a user-added timer2) are retired. State
// directories are deliberately kept so snapshots (armed timers, etc.) survive.
func stripDirectBuiltinManifests(dir string) ([]string, error) {
	var removed []string
	for _, name := range []string{"workers.json", "workers.archived.json"} {
		path := filepath.Join(dir, name)
		raw, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("migrate: read %s: %w", name, err)
		}
		var file map[string]any
		if err := json.Unmarshal(raw, &file); err != nil {
			return nil, fmt.Errorf("migrate: parse %s: %w", name, err)
		}
		workers, _ := file["workers"].([]any)
		kept := make([]any, 0, len(workers))
		changed := false
		for _, item := range workers {
			wm, _ := item.(map[string]any)
			typ := stringValue(wm["type"])
			if wm != nil && projbuiltin.IsDirectBuiltinType(typ) {
				id := stringValue(wm["id"])
				if id != "" {
					removed = append(removed, id)
				}
				log.Printf("[migrate] %s: %s: dropping direct builtin declaration %s (type %s)", dir, name, id, typ)
				changed = true
				continue
			}
			kept = append(kept, item)
		}
		if changed {
			file["workers"] = kept
			if err := writeJSON(path, file); err != nil {
				return nil, err
			}
		}
	}
	return removed, nil
}

// removeRemovedBuiltinIdentities retires identities of custom direct-builtin
// declarations that migration dropped. Fixed builtin ids are left for the
// assembly to refresh their code-owned grants on boot.
func removeRemovedBuiltinIdentities(dir string, removedIDs []string) error {
	if len(removedIDs) == 0 {
		return nil
	}
	path := filepath.Join(dir, "identities.json")
	if !fileExists(path) {
		return nil
	}
	remove := map[string]bool{}
	for _, id := range removedIDs {
		if id != "" && !projbuiltin.IsDirectBuiltinID(id) {
			remove[id] = true
		}
	}
	if len(remove) == 0 {
		return nil
	}
	store, err := identity.New(path)
	if err != nil {
		return err
	}
	all, err := store.All()
	if err != nil {
		return err
	}
	for _, idt := range all {
		if !remove[idt.WorkerID] {
			continue
		}
		if err := store.Delete(idt.WorkerID); err != nil {
			return fmt.Errorf("migrate: retire builtin identity %s: %w", idt.WorkerID, err)
		}
		log.Printf("[migrate] %s: retired direct builtin identity %s (%s)", dir, idt.WorkerID, idt.Type)
	}
	return nil
}

// stripDirectBuiltinTemplate removes direct-builtin declarations from a
// template map (both schema 2 and pre-conversion), so new projects seeded from
// an upgraded on-disk template also declare only project-owned workers.
func stripDirectBuiltinTemplate(tmpl map[string]any) bool {
	workers, _ := tmpl["workers"].([]any)
	kept := make([]any, 0, len(workers))
	changed := false
	for _, item := range workers {
		wm, _ := item.(map[string]any)
		typ := stringValue(wm["type"])
		if wm != nil && projbuiltin.IsDirectBuiltinType(typ) {
			changed = true
			continue
		}
		kept = append(kept, item)
	}
	if changed {
		tmpl["workers"] = kept
	}
	return changed
}

// convertWorker turns one legacy worker map into a schema-2 manifest, plus the
// bus identity the worker carried inline (nil when it carried none: its
// identity is then seeded from the type default at first connect).
func convertWorker(wm map[string]any, legacy *legacyIdentity) (projworker.Manifest, *identity.Record, error) {
	d := projworker.Manifest{}
	d.ID = stringValue(wm["id"])
	d.Type = stringValue(wm["type"])
	if d.ID == "" || d.Type == "" {
		return d, nil, fmt.Errorf("worker missing id/type: %v", wm)
	}
	d.Label = stringValue(wm["label"])
	d.Tags = stringSlice(wm["tags"])
	d.Description = stringValue(wm["description"])
	d.Placement = placementFromMap(wm)
	idt := identityFromLegacy(d.ID, d.Type, d.Placement, wm, legacy)

	d.Command = stringSlice(wm["command"])
	d.Cwd = stringValue(wm["cwd"])

	// Everything else becomes params: typed construction fields, env, arbitrary
	// keys. A nested params map is merged, and a duplicate key is an error (no
	// silent overrides).
	params := map[string]any{}
	fixed := map[string]bool{
		"id": true, "type": true, "label": true, "tags": true, "description": true,
		"placement": true, "managed": true, "remote": true, "archived": true,
		"publish": true, "subscriptions": true, "credential": true,
		"token_ttl_seconds": true, "command": true, "cwd": true, "env": true, "params": true,
	}
	if nested, ok := wm["params"].(map[string]any); ok {
		for k, v := range nested {
			if fixed[k] {
				log.Printf("[migrate] worker %s: dropping identity/metadata key %q from params", d.ID, k)
				continue
			}
			params[k] = v
		}
	}
	if env, ok := wm["env"].(map[string]any); ok {
		for k, v := range env {
			if existing, dup := params[k]; dup && !sameJSON(existing, v) {
				return d, nil, fmt.Errorf("worker %s: env key %q conflicts with params", d.ID, k)
			}
			params[k] = v
		}
	}
	for k, v := range wm {
		if fixed[k] {
			continue
		}
		if existing, dup := params[k]; dup && !sameJSON(existing, v) {
			return d, nil, fmt.Errorf("worker %s: top-level %q conflicts with params", d.ID, k)
		}
		params[k] = v
	}
	if len(params) > 0 {
		for _, key := range retiredParamKeys {
			delete(params, key)
		}
		if len(params) > 0 {
			d.Params = params
		}
	}
	if d.Placement == projworker.PlacementUnmanagedProcess && len(d.Params) > 0 {
		log.Printf("[migrate] worker %s: unmanaged-process cannot carry params; dropping %d", d.ID, len(d.Params))
		d.Params = nil
	}
	return d, idt, nil
}

type legacyIdentity struct {
	WorkerID       string
	Type           string
	Credential     string
	Remote         bool
	PublishAllow   []event.PublishPattern
	SubscribeAllow []event.EventPattern
}

func readIdentities(path string) (map[string]legacyIdentity, error) {
	out := map[string]legacyIdentity{}
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("read identities: %w", err)
	}
	return out, nil
}

// placementFromMap resolves a legacy worker's placement: an explicit field
// wins, otherwise the managed/remote pair.
func placementFromMap(wm map[string]any) projworker.Placement {
	switch p := stringValue(wm["placement"]); p {
	case "in-process", "managed-process", "unmanaged-process":
		return projworker.Placement(p)
	}
	managed := true
	if raw, ok := wm["managed"]; ok && raw != nil {
		managed = boolValue(raw)
	}
	switch {
	case managed:
		return projworker.PlacementInProcess
	case boolValue(wm["remote"]):
		return projworker.PlacementUnmanagedProcess
	default:
		return projworker.PlacementManagedProcess
	}
}

// identityFromLegacy lifts the inline identity data of a legacy worker into the
// bus identity record. It returns nil when the worker carried no explicit grant
// and no credential — such an identity is seeded from the type default when the
// worker first connects, which is what happened before this split too.
func identityFromLegacy(id, typ string, placement projworker.Placement, wm map[string]any, legacy *legacyIdentity) *identity.Record {
	idt := corebus.Identity{
		WorkerID: id,
		Type:     typ,
		Remote:   placement != projworker.PlacementInProcess,
	}
	seeded := false
	if raw, ok := wm["publish"]; ok {
		_ = jsonRoundTrip(raw, &idt.PublishAllow)
		seeded = true
	} else if legacy != nil && len(legacy.PublishAllow) > 0 {
		idt.PublishAllow = legacy.PublishAllow
		seeded = true
	}
	if raw, ok := wm["subscriptions"]; ok {
		_ = jsonRoundTrip(raw, &idt.SubscribeAllow)
		seeded = true
	} else if legacy != nil && len(legacy.SubscribeAllow) > 0 {
		idt.SubscribeAllow = legacy.SubscribeAllow
		seeded = true
	}
	// Only a self-started worker keeps a durable credential; a host-launched
	// child's credential lives and dies with the child.
	cred := ""
	if placement == projworker.PlacementUnmanagedProcess {
		cred = stringValue(wm["credential"])
		if cred == "" && legacy != nil {
			cred = legacy.Credential
		}
	}
	if !seeded && cred == "" {
		return nil
	}
	return &identity.Record{Identity: idt, Credential: cred}
}

// migrateInlineIdentities moves inline publish/subscriptions/credential fields
// out of a schema-2 project's worker files and into identities.json. It is
// idempotent: the identity file's presence marks the migration done, so the
// per-call cost after the first run is one stat.
func migrateInlineIdentities(dir string) error {
	identityPath := filepath.Join(dir, "identities.json")
	if fileExists(identityPath) {
		return nil
	}
	var ids []identity.Record
	for _, name := range []string{"workers.json", "workers.archived.json"} {
		path := filepath.Join(dir, name)
		raw, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return fmt.Errorf("migrate: read %s: %w", name, err)
		}
		var file struct {
			SchemaVersion int              `json:"schema_version"`
			Workers       []map[string]any `json:"workers"`
		}
		if err := json.Unmarshal(raw, &file); err != nil {
			return fmt.Errorf("migrate: parse %s: %w", name, err)
		}
		changed := false
		for _, wm := range file.Workers {
			id, typ := stringValue(wm["id"]), stringValue(wm["type"])
			if id == "" || typ == "" {
				continue
			}
			if idt := identityFromLegacy(id, typ, placementFromMap(wm), wm, nil); idt != nil {
				ids = append(ids, *idt)
			}
			for _, k := range []string{"publish", "subscriptions", "credential", "token_ttl_seconds"} {
				if _, ok := wm[k]; ok {
					delete(wm, k)
					changed = true
				}
			}
		}
		if changed {
			if err := writeJSON(path, file); err != nil {
				return err
			}
		}
	}
	if err := identity.MergeRecords(identityPath, ids); err != nil {
		return fmt.Errorf("migrate: write identities: %w", err)
	}
	return nil
}

// ── Presence grant repair ──

// presenceHealthRepairs lists, per built-in infrastructure worker, the legacy
// default grant list that must be rewritten to worker.health. Only the lists on
// the health probe's path are repaired: the directory SENDS the probe, host and
// timer ANSWER it. Without this repair an upgraded project silently loses them
// from the directory roster: their ready announcements race the directory's own
// subscription at startup, and the probe that would heal the race is denied by
// the stale grant. Stored grants are authoritative by design (a user's ACL edit
// must survive a restart), so the match is exact: a customized list is left
// alone, and a future legacy shape adds an entry here.
var presenceHealthRepairs = map[string]struct {
	publish   []string // "type|target"; nil = this list is not repaired
	subscribe []string // "type|source"; nil = this list is not repaired
}{
	"directory": {publish: []string{"request.*|*", "worker.ready|*", "worker.discover|*"}},
	"host":      {subscribe: []string{"worker.discover|*"}},
	"timer":     {subscribe: []string{"worker.discover|*"}},
}

// repairPresenceGrants rewrites a legacy worker.discover grant to worker.health
// in identities.json. Idempotent: after the rewrite the list no longer matches
// the legacy shape, so a second run is a no-op (and an untouched file is not
// rewritten at all).
func repairPresenceGrants(dir string) error {
	path := filepath.Join(dir, "identities.json")
	if !fileExists(path) {
		return nil
	}
	store, err := identity.New(path)
	if err != nil {
		return err
	}
	all, err := store.All()
	if err != nil {
		return err
	}
	var changed []corebus.Identity
	for _, idt := range all {
		rep, ok := presenceHealthRepairs[idt.Type]
		if !ok {
			continue
		}
		updated := false
		if rep.publish != nil && sameKeys(publishKeys(idt.PublishAllow), rep.publish) {
			idt.PublishAllow = withHealthPublish(idt.PublishAllow)
			updated = true
		}
		if rep.subscribe != nil && sameKeys(subscribeKeys(idt.SubscribeAllow), rep.subscribe) {
			idt.SubscribeAllow = withHealthSubscribe(idt.SubscribeAllow)
			updated = true
		}
		if updated {
			log.Printf("[migrate] %s: %s (%s): worker.discover grant replaced by worker.health",
				dir, idt.WorkerID, idt.Type)
			changed = append(changed, idt)
		}
	}
	if len(changed) == 0 {
		return nil
	}
	if err := identity.Merge(path, changed); err != nil {
		return fmt.Errorf("migrate: write identities: %w", err)
	}
	return nil
}

// repairMCPCredentialGrant migrates the default publish grants of the
// declarative workers whose elicitation protocol was unified:
//
//   - mcp: legacy default + the earlier v4 extension (approval.request /
//     mcp.event / credential.ensure) become elicitation.request / mcp.event /
//     credential.ensure.
//   - workspace: the old default approval.request grant becomes
//     elicitation.request.
//
// Only the exact legacy default lists are matched, so a user's customized
// grant list stays authoritative (add the new grant manually if needed).
// Idempotent: after migration the list no longer matches a legacy shape.
func repairMCPCredentialGrant(dir string) error {
	path := filepath.Join(dir, "identities.json")
	if !fileExists(path) {
		return nil
	}
	store, err := identity.New(path)
	if err != nil {
		return err
	}
	all, err := store.All()
	if err != nil {
		return err
	}
	mcpLegacy := []string{"request.*|*", "worker.ready|*"}
	mcpV4 := []string{"request.*|*", "worker.ready|*", "approval.request|*", "mcp.event|*", "credential.ensure|*"}
	workspaceLegacy := []string{"request.*|*", "worker.ready|*", "approval.request|*"}
	var changed []corebus.Identity
	for _, idt := range all {
		keys := publishKeys(idt.PublishAllow)
		switch idt.Type {
		case "mcp":
			if !sameKeys(keys, mcpLegacy) && !sameKeys(keys, mcpV4) {
				continue
			}
			idt.PublishAllow = rewritePublishGrants(idt.PublishAllow,
				map[event.EventType]event.EventType{"approval.request": event.TypeElicitationRequest},
				[]event.EventType{"elicitation.request", "mcp.event", "credential.ensure"})
			log.Printf("[migrate] %s: %s (mcp): extended default publish grants", dir, idt.WorkerID)
			changed = append(changed, idt)
		case "workspace":
			if !sameKeys(keys, workspaceLegacy) {
				continue
			}
			idt.PublishAllow = rewritePublishGrants(idt.PublishAllow,
				map[event.EventType]event.EventType{"approval.request": event.TypeElicitationRequest},
				[]event.EventType{"elicitation.request"})
			log.Printf("[migrate] %s: %s (workspace): migrated default publish grant to elicitation.request", dir, idt.WorkerID)
			changed = append(changed, idt)
		}
	}
	if len(changed) == 0 {
		return nil
	}
	if err := identity.Merge(path, changed); err != nil {
		return fmt.Errorf("migrate: write identities: %w", err)
	}
	return nil
}

// rewritePublishGrants renames exact publish-grant types and appends any
// required types not already present. Existing targets are preserved.
func rewritePublishGrants(entries []event.PublishPattern, rename map[event.EventType]event.EventType, ensure []event.EventType) []event.PublishPattern {
	out := make([]event.PublishPattern, 0, len(entries)+len(ensure))
	present := map[event.EventType]bool{}
	for _, e := range entries {
		if to, ok := rename[e.Type]; ok {
			e.Type = to
		}
		// Drop the legacy name if a rename target already exists later/earlier.
		if present[e.Type] {
			continue
		}
		present[e.Type] = true
		out = append(out, e)
	}
	for _, typ := range ensure {
		if present[typ] {
			continue
		}
		present[typ] = true
		out = append(out, event.PublishPattern{Type: typ, Target: "*"})
	}
	return out
}

// publishKeys flattens publish grants to "type|target" (an empty target is the
// canonical "*").
func publishKeys(entries []event.PublishPattern) []string {
	keys := make([]string, len(entries))
	for i, e := range entries {
		target := e.Target
		if target == "" {
			target = "*"
		}
		keys[i] = string(e.Type) + "|" + target
	}
	return keys
}

// subscribeKeys flattens subscription patterns to "type|source".
func subscribeKeys(entries []event.EventPattern) []string {
	keys := make([]string, len(entries))
	for i, e := range entries {
		source := e.SourceID
		if source == "" {
			source = "*"
		}
		keys[i] = string(e.Type) + "|" + source
	}
	return keys
}

// sameKeys compares two grant lists as sets: the stored order is not
// significant, the membership is.
func sameKeys(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	g := append([]string(nil), got...)
	w := append([]string(nil), want...)
	sort.Strings(g)
	sort.Strings(w)
	for i := range g {
		if g[i] != w[i] {
			return false
		}
	}
	return true
}

// withHealthPublish drops worker.discover and appends worker.health, keeping
// every other entry as it was.
func withHealthPublish(entries []event.PublishPattern) []event.PublishPattern {
	out := make([]event.PublishPattern, 0, len(entries)+1)
	for _, e := range entries {
		if e.Type == event.TypeWorkerDiscover {
			continue
		}
		out = append(out, e)
	}
	return append(out, event.NewPublishPattern(event.TypeWorkerHealth))
}

// withHealthSubscribe is withHealthPublish for subscriptions.
func withHealthSubscribe(entries []event.EventPattern) []event.EventPattern {
	out := make([]event.EventPattern, 0, len(entries)+1)
	for _, e := range entries {
		if e.Type == event.TypeWorkerDiscover {
			continue
		}
		out = append(out, e)
	}
	return append(out, event.NewPattern(event.TypeWorkerHealth))
}

func writeJSON(path string, v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("migrate: marshal %s: %w", path, err)
	}
	raw = append(raw, '\n')
	return writeFileAtomic(path, raw)
}

// writeFileAtomic writes raw through a uniquely named temp file in the target
// directory, then renames it into place. A fixed temp name (path+".tmp") is a
// cross-process trap: two writers open the same file and the first rename
// removes it out from under the second.
func writeFileAtomic(path string, raw []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("migrate: temp for %s: %w", path, err)
	}
	tmp := f.Name()
	if _, err := f.Write(raw); err != nil {
		f.Close()
		_ = os.Remove(tmp)
		return fmt.Errorf("migrate: write %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("migrate: write %s: %w", path, err)
	}
	if err := os.Chmod(tmp, 0o644); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("migrate: chmod %s: %w", path, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("migrate: rename %s: %w", path, err)
	}
	return nil
}

func copyTo(src, dst string) error {
	if _, err := os.Stat(dst); err == nil {
		return nil
	}
	raw, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, raw, 0644)
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func backup(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	bak := path + ".bak"
	if _, err := os.Stat(bak); err == nil {
		return nil
	}
	return os.WriteFile(bak, raw, 0644)
}

func jsonRoundTrip(v any, dst any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, dst)
}

func sameJSON(a, b any) bool {
	ra, err1 := json.Marshal(a)
	rb, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && string(ra) == string(rb)
}

func number(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	}
	return 0, false
}

func boolValue(v any) bool {
	b, _ := v.(bool)
	return b
}

func stringValue(v any) string {
	s, _ := v.(string)
	return s
}

func stringSlice(v any) []string {
	switch x := v.(type) {
	case []any:
		out := make([]string, 0, len(x))
		for _, item := range x {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	case []string:
		return x
	}
	return nil
}

// ── Name normalization (schema 2 vocabulary) ──

// renamedTypes maps a retired worker type to the one that replaced it.
//
//	niw   → niq        the worker whose backend is another niq instance
//	hiw   → interface  retired: the WebUI is an app-hosted interface worker now,
//	                   and its far-side identity is a plain niq worker
//	remote-niw → niq   the pseudo-type for "the far side dials in" is gone: that
//	                   is a niq declaration with unmanaged-process placement
var renamedTypes = map[string]string{
	"niw":        "niq",
	"hiw":        "user", // the human's worker: now the app-hosted user worker
	"interface":  "user", // its type label before the rename
	"remote-niw": "niq",
}

// renamedWorkerIDs maps a retired worker id to its replacement. The WebUI's
// worker is `webui` now, and its old id baked in the retired `hiw` type.
var renamedWorkerIDs = map[string]string{
	"webui-hiw": "user",
	"webui":     "user",
}

// normalizeNames rewrites the retired vocabulary in a project's declaration files.
// It is idempotent and touches nothing unless it finds something to rename: an
// already-current project is a single read per file.
//
// What it does NOT do: rewrite free text (a program body that calls niw.status, an
// instruction naming webui-hiw). Those are user content; they are reported instead
// so a human can fix them, because silently rewriting someone's prose is worse
// than telling them.
func normalizeNames(dir string) error {
	changed := false
	for _, name := range []string{"workers.json", "workers.archived.json"} {
		path := filepath.Join(dir, name)
		set, err := readWorkerSet(path)
		if err != nil || set == nil {
			continue
		}
		if rewriteWorkerSet(set) {
			changed = true
			if err := writeJSON(path, set); err != nil {
				return err
			}
		}
	}
	if changed {
		log.Printf("[migrate] %s: worker names normalized (niw→niq, hiw→interface, webui-hiw→webui)", dir)
	}
	return nil
}

// rewriteWorkerSet applies the renames to one declaration set, reporting whether
// anything changed. ACL entries naming a renamed worker are rewritten too: a
// grant to `webui-hiw` would otherwise address a worker that no longer exists.
func rewriteWorkerSet(set map[string]any) bool {
	workers, _ := set["workers"].([]any)
	changed := false
	kept := make([]any, 0, len(workers))
	for _, raw := range workers {
		d, ok := raw.(map[string]any)
		if !ok {
			kept = append(kept, raw)
			continue
		}
		if id, ok := d["id"].(string); ok {
			if next, renamed := renamedWorkerIDs[id]; renamed {
				d["id"] = next
				changed = true
			}
		}
		if typ, ok := d["type"].(string); ok {
			if next, renamed := renamedTypes[typ]; renamed {
				d["type"] = next
				changed = true
			}
		}
		for _, key := range []string{"publish", "subscriptions"} {
			if rewriteACL(d[key]) {
				changed = true
			}
		}
		if params, ok := d["params"].(map[string]any); ok {
			// The approval target is a worker id, not a type.
			if approver, ok := params["approver"].(string); ok {
				if next, renamed := renamedWorkerIDs[approver]; renamed {
					params["approver"] = next
					changed = true
				}
			}
			// A niq link's far-side identity is no longer a pseudo-type.
			if typ, ok := params["type"].(string); ok {
				if next, renamed := renamedTypes[typ]; renamed {
					params["type"] = next
					changed = true
				}
			}
		}
		// The user worker's own declaration is a leftover: it is app-hosted (the
		// assembly joins it and declares its grants in code; its retired ids are
		// "webui" and "webui-hiw"), so keeping the declaration would only make the
		// roster show a phantom "stopped" worker whose start can never succeed —
		// the type has no builder.
		if id, _ := d["id"].(string); id == "user" || id == "webui" {
			changed = true
			continue
		}
		kept = append(kept, d)
	}
	if changed {
		set["workers"] = kept
	}
	return changed
}

// rewriteACL renames worker ids referenced by publish targets / subscription
// sources.
func rewriteACL(v any) bool {
	list, ok := v.([]any)
	if !ok {
		return false
	}
	changed := false
	for _, raw := range list {
		entry, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		for _, key := range []string{"target", "source"} {
			if id, ok := entry[key].(string); ok {
				if next, renamed := renamedWorkerIDs[id]; renamed {
					entry[key] = next
					changed = true
				}
			}
		}
	}
	return changed
}

// retiredParamKeys are spawn params removed from the reason family. Migration
// drops them so older declarations keep starting.
var retiredParamKeys = []string{"goal", "brief", "instruction", "keep_tail"}

// stripRetiredParams rewrites workers.json / workers.archived.json to remove the
// retired params from every worker's params map. It is a no-op when nothing
// changes.
func stripRetiredParams(dir string) error {
	for _, name := range []string{"workers.json", "workers.archived.json"} {
		path := filepath.Join(dir, name)
		set, err := readWorkerSet(path)
		if err != nil {
			return err
		}
		if set == nil {
			continue
		}
		if stripWorkerSetParams(set) {
			if err := writeJSON(path, set); err != nil {
				return err
			}
		}
	}
	return nil
}

func stripWorkerSetParams(set map[string]any) bool {
	workers, _ := set["workers"].([]any)
	changed := false
	for _, raw := range workers {
		d, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		params, ok := d["params"].(map[string]any)
		if !ok {
			continue
		}
		for _, key := range retiredParamKeys {
			if _, present := params[key]; present {
				delete(params, key)
				changed = true
			}
		}
	}
	return changed
}

// readWorkerSet loads one declaration file, returning nil when it does not exist.
func readWorkerSet(path string) (map[string]any, error) {
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("migrate: read %s: %w", path, err)
	}
	var set map[string]any
	if err := json.Unmarshal(raw, &set); err != nil {
		return nil, fmt.Errorf("migrate: parse %s: %w", path, err)
	}
	return set, nil
}

// migrateProviderSelection moves a reason-family worker's runtime provider
// selection out of its state snapshot and into the declaration
// (params.provider / params.model), where it now belongs. A declaration that
// already names a provider wins; the state entry is then removed so there is
// one authority. Idempotent: a second run finds nothing to move.
func migrateProviderSelection(dir string) (bool, error) {
	complete := true
	for _, name := range []string{"workers.json", "workers.archived.json"} {
		path := filepath.Join(dir, name)
		set, err := readWorkerSet(path)
		if err != nil || set == nil {
			continue
		}
		workers, _ := set["workers"].([]any)
		changed := false
		for _, raw := range workers {
			w, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			typ, _ := w["type"].(string)
			if typ != "reason" {
				continue
			}
			id, _ := w["id"].(string)
			if id == "" {
				continue
			}
			params, _ := w["params"].(map[string]any)
			if params == nil {
				params = map[string]any{}
			}
			if p, _ := params["provider"].(string); p != "" {
				continue // already declared: the declaration is authoritative
			}
			statePath := filepath.Join(dir, "workers", helper.DirName(id), "state.json")
			sel, err := readStateSelection(statePath)
			if err != nil {
				// The running project writes its state while this read happens.
				// A state file is derivative: an unreadable one is left for the
				// next startup instead of failing the whole project load.
				log.Printf("[migrate] %s: skip provider selection for %s: %v", dir, id, err)
				complete = false
				continue
			}
			if sel == nil {
				continue
			}
			if err := stripStateSelection(statePath); err != nil {
				log.Printf("[migrate] %s: skip provider selection for %s: %v", dir, id, err)
				complete = false
				continue
			}
			params["provider"] = sel.Name
			if m, _ := params["model"].(string); m == "" && sel.Model != "" {
				params["model"] = sel.Model
			}
			w["params"] = params
			changed = true
		}
		if changed {
			if err := writeJSON(path, set); err != nil {
				return false, err
			}
			log.Printf("[migrate] %s: reason provider selections moved into the declaration", dir)
		}
	}
	return complete, nil
}

type stateSelection struct {
	Name  string `json:"name"`
	Model string `json:"model"`
}

// readStateSelection returns the provider selection a legacy reason snapshot
// carries, or nil when there is none.
func readStateSelection(path string) (*stateSelection, error) {
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("migrate: read %s: %w", path, err)
	}
	var file struct {
		Snapshot map[string]any `json:"snapshot"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		return nil, fmt.Errorf("migrate: parse %s: %w", path, err)
	}
	entry, ok := file.Snapshot["provider"].(map[string]any)
	if !ok {
		return nil, nil
	}
	sel := stateSelection{}
	sel.Name, _ = entry["name"].(string)
	sel.Model, _ = entry["model"].(string)
	if sel.Name == "" {
		return nil, nil
	}
	return &sel, nil
}

// stripStateSelection removes the moved selection from a state file, preserving
// everything else (transcript, requests, ...).
func stripStateSelection(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("migrate: read %s: %w", path, err)
	}
	var file map[string]any
	if err := json.Unmarshal(raw, &file); err != nil {
		return fmt.Errorf("migrate: parse %s: %w", path, err)
	}
	snapshot, _ := file["snapshot"].(map[string]any)
	if snapshot == nil {
		return nil
	}
	delete(snapshot, "provider")
	file["snapshot"] = snapshot
	return writeJSON(path, file)
}

// migrateCodingWorkers retires the standalone coding worker type: every
// "coding" declaration becomes a "reason" worker. The workspace binding is
// normalized on the way (the retired single params.workspace folds into
// params.workspaces, and the retired cwd / workspace_cwds fields are removed —
// mounts and their working directories belong to the workspace workers
// themselves). The old coding worker always allowed label updates, so
// allow_label_update is written explicitly to keep that behavior. Idempotent.
func migrateCodingWorkers(dir string) error {
	changed := false
	for _, name := range []string{"workers.json", "workers.archived.json"} {
		path := filepath.Join(dir, name)
		set, err := readWorkerSet(path)
		if err != nil || set == nil {
			continue
		}
		if !migrateCodingWorkersSet(set) {
			continue
		}
		if err := writeJSON(path, set); err != nil {
			return err
		}
		changed = true
	}
	if changed {
		log.Printf("[migrate] %s: coding workers converted to reason workers", dir)
	}
	return nil
}

// migrateCodingWorkersSet rewrites every coding worker declaration in a
// worker set (workers.json, workers.archived.json or a template.json) and
// reports whether anything changed.
func migrateCodingWorkersSet(set map[string]any) bool {
	workers, _ := set["workers"].([]any)
	changed := false
	for _, raw := range workers {
		w, ok := raw.(map[string]any)
		if !ok || w["type"] != "coding" {
			continue
		}
		w["type"] = "reason"
		params, _ := w["params"].(map[string]any)
		if params == nil {
			params = map[string]any{}
		}
		legacy, _ := params["workspace"].(string)
		delete(params, "workspace")
		delete(params, "cwd")
		delete(params, "workspace_cwds")
		if existing := migrateStrings(params, "workspaces"); len(existing) == 0 && strings.TrimSpace(legacy) != "" {
			params["workspaces"] = []any{strings.TrimSpace(legacy)}
		}
		params["allow_label_update"] = true
		w["params"] = params
		changed = true
	}
	return changed
}

// migrateStrings reads an optional string list param from a worker
// declaration (JSON-decoded []any or an in-process []string).
func migrateStrings(params map[string]any, key string) []string {
	var out []string
	switch v := params[key].(type) {
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
	case []string:
		for _, s := range v {
			if strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
	}
	return out
}

// migratePrograms moves a reason-family worker's mounted programs from its
// state snapshot into the declaration (params.programs). The snapshot is the
// runtime authority: its effective set (applied + pending attach/detach ledger)
// replaces the config seed, and both program fields are removed from the
// snapshot afterwards. Idempotent: a migrated state file has nothing left to
// move.
func migratePrograms(dir string) (bool, error) {
	complete := true
	for _, name := range []string{"workers.json", "workers.archived.json"} {
		path := filepath.Join(dir, name)
		set, err := readWorkerSet(path)
		if err != nil || set == nil {
			continue
		}
		workers, _ := set["workers"].([]any)
		changed := false
		for _, raw := range workers {
			w, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			typ, _ := w["type"].(string)
			if typ != "reason" {
				continue
			}
			id, _ := w["id"].(string)
			if id == "" {
				continue
			}
			statePath := filepath.Join(dir, "workers", helper.DirName(id), "state.json")
			effective, ok, err := readStatePrograms(statePath)
			if err != nil {
				// Derivative state, possibly being written by the project right
				// now: skip it, do not fail startup.
				log.Printf("[migrate] %s: skip programs for %s: %v", dir, id, err)
				complete = false
				continue
			}
			if !ok {
				continue
			}
			params, _ := w["params"].(map[string]any)
			if params == nil {
				params = map[string]any{}
			}
			list := make([]any, 0, len(effective))
			for _, p := range effective {
				list = append(list, programParam(p))
			}
			if err := stripStatePrograms(statePath); err != nil {
				log.Printf("[migrate] %s: skip programs for %s: %v", dir, id, err)
				complete = false
				continue
			}
			params["programs"] = list
			w["params"] = params
			changed = true
		}
		if changed {
			if err := writeJSON(path, set); err != nil {
				return false, err
			}
			log.Printf("[migrate] %s: mounted programs moved into the declaration", dir)
		}
	}
	return complete, nil
}

// migrateApproverToParams moves a worker's approval role from its STATE
// snapshot into the declaration (params.approver). The role is configuration:
// it is what the declaration says the worker asks, so a second copy in the state
// only ever drifts — a stale id there outranks a params edit (Restore replays
// the snapshot over the config) and addresses a worker that may no longer
// exist, which makes every approval request undeliverable.
//
// The moved value is renamed through renamedWorkerIDs first: normalizeNames only
// rewrote the declaration, so a snapshot still naming `webui` would otherwise
// put the retired id straight back into params. The approver recorded on each
// parked request is renamed too, so a pending request stays decidable by the
// worker it now belongs to.
//
// Idempotent: a migrated state file has no approver left to move.
func migrateApproverToParams(dir string) (bool, error) {
	complete := true
	for _, name := range []string{"workers.json", "workers.archived.json"} {
		path := filepath.Join(dir, name)
		set, err := readWorkerSet(path)
		if err != nil || set == nil {
			continue
		}
		workers, _ := set["workers"].([]any)
		changed := false
		for _, raw := range workers {
			w, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			id, _ := w["id"].(string)
			if id == "" {
				continue
			}
			statePath := filepath.Join(dir, "workers", helper.DirName(id), "state.json")
			approver, found, err := takeStateApprover(statePath)
			if err != nil {
				// Derivative state, possibly being written by the project right
				// now: skip it, do not fail startup.
				log.Printf("[migrate] %s: skip approver for %s: %v", dir, id, err)
				complete = false
				continue
			}
			if !found {
				continue
			}
			params, _ := w["params"].(map[string]any)
			if params == nil {
				params = map[string]any{}
			}
			// An empty approver is a decision ("no approver"), so it is written
			// as an explicit empty value rather than dropping the key.
			params["approver"] = approver
			w["params"] = params
			changed = true
		}
		if changed {
			if err := writeJSON(path, set); err != nil {
				return false, err
			}
			log.Printf("[migrate] %s: approval roles moved into the declaration", dir)
		}
	}
	return complete, nil
}

// takeStateApprover removes a worker's approver from its state snapshot,
// returning it (already renamed) and whether the snapshot carried one. Pending
// requests keep their approver, renamed in place.
func takeStateApprover(path string) (string, bool, error) {
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("migrate: read %s: %w", path, err)
	}
	var file map[string]any
	if err := json.Unmarshal(raw, &file); err != nil {
		return "", false, fmt.Errorf("migrate: parse %s: %w", path, err)
	}
	snapshot, _ := file["snapshot"].(map[string]any)
	if snapshot == nil {
		return "", false, nil
	}
	changed := false
	value, found := snapshot["approver"].(string)
	if found {
		delete(snapshot, "approver")
		changed = true
		if next, renamed := renamedWorkerIDs[value]; renamed {
			value = next
		}
	}
	if pendings, ok := snapshot["pending_approvals"].([]any); ok {
		for _, raw := range pendings {
			pending, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			role, _ := pending["approver"].(string)
			if next, renamed := renamedWorkerIDs[role]; renamed {
				pending["approver"] = next
				changed = true
			}
		}
	}
	if changed {
		file["snapshot"] = snapshot
		if err := writeJSON(path, file); err != nil {
			return "", false, err
		}
	}
	return value, found, nil
}

// migrateWorkspaceMounts moves a workspace worker's runtime mount set from its
// state snapshot into the declaration (params.mounts). The snapshot was the
// runtime authority: its set replaces the config seed, and the field is removed
// from the snapshot afterwards. Idempotent: a migrated state file has nothing
// left to move.
func migrateWorkspaceMounts(dir string) (bool, error) {
	complete := true
	for _, name := range []string{"workers.json", "workers.archived.json"} {
		path := filepath.Join(dir, name)
		set, err := readWorkerSet(path)
		if err != nil || set == nil {
			continue
		}
		workers, _ := set["workers"].([]any)
		changed := false
		for _, raw := range workers {
			w, ok := raw.(map[string]any)
			if !ok || w["type"] != "workspace" {
				continue
			}
			id, _ := w["id"].(string)
			if id == "" {
				continue
			}
			statePath := filepath.Join(dir, "workers", helper.DirName(id), "state.json")
			mounts, ok, err := readStateMounts(statePath)
			if err != nil {
				// Derivative state, possibly being written by the project right
				// now: skip it, do not fail startup.
				log.Printf("[migrate] %s: skip mounts for %s: %v", dir, id, err)
				complete = false
				continue
			}
			if !ok {
				continue
			}
			if err := stripStateMounts(statePath); err != nil {
				log.Printf("[migrate] %s: skip mounts for %s: %v", dir, id, err)
				complete = false
				continue
			}
			params, _ := w["params"].(map[string]any)
			if params == nil {
				params = map[string]any{}
			}
			if len(mounts) > 0 {
				params["mounts"] = mounts
			}
			w["params"] = params
			changed = true
		}
		if changed {
			if err := writeJSON(path, set); err != nil {
				return false, err
			}
			log.Printf("[migrate] %s: workspace mounts moved into the declaration", dir)
		}
	}
	return complete, nil
}

// readStateMounts returns the mount list a legacy workspace snapshot carries.
// ok is false when the snapshot has no mounts field.
func readStateMounts(path string) ([]any, bool, error) {
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("migrate: read %s: %w", path, err)
	}
	var file struct {
		Snapshot map[string]any `json:"snapshot"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		return nil, false, fmt.Errorf("migrate: parse %s: %w", path, err)
	}
	list, ok := file.Snapshot["mounts"].([]any)
	if !ok {
		return nil, false, nil
	}
	out := make([]any, 0, len(list))
	for _, m := range list {
		if s, ok := m.(string); ok && s != "" {
			out = append(out, s)
		}
	}
	return out, true, nil
}

// stripStateMounts removes the moved mount set from a state file, preserving
// the rest of the snapshot.
func stripStateMounts(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("migrate: read %s: %w", path, err)
	}
	var file map[string]any
	if err := json.Unmarshal(raw, &file); err != nil {
		return fmt.Errorf("migrate: parse %s: %w", path, err)
	}
	snapshot, _ := file["snapshot"].(map[string]any)
	if snapshot == nil {
		return nil
	}
	delete(snapshot, "mounts")
	file["snapshot"] = snapshot
	return writeJSON(path, file)
}

// readStatePrograms returns the effective program set a legacy reason snapshot
// carries. ok is false when the snapshot has neither form.
func readStatePrograms(path string) ([]map[string]any, bool, error) {
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("migrate: read %s: %w", path, err)
	}
	var file struct {
		Snapshot map[string]any `json:"snapshot"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		return nil, false, fmt.Errorf("migrate: parse %s: %w", path, err)
	}
	snap := file.Snapshot
	if snap == nil {
		return nil, false, nil
	}
	if ps, ok := snap["program_state"].(map[string]any); ok {
		var list []map[string]any
		if applied, ok := ps["applied"].([]any); ok {
			for _, p := range applied {
				if m, ok := p.(map[string]any); ok {
					list = append(list, m)
				}
			}
		}
		if delta, ok := ps["delta"].([]any); ok {
			for _, d := range delta {
				op, _ := d.(map[string]any)
				kind, _ := op["op"].(string)
				switch kind {
				case "attach":
					pm, ok := op["program"].(map[string]any)
					if !ok {
						continue
					}
					name, _ := pm["name"].(string)
					replaced := false
					for i := range list {
						if n, _ := list[i]["name"].(string); n == name {
							list[i] = pm
							replaced = true
							break
						}
					}
					if !replaced && name != "" {
						list = append(list, pm)
					}
				case "detach":
					name, _ := op["name"].(string)
					for i := range list {
						if n, _ := list[i]["name"].(string); n == name {
							list = append(list[:i], list[i+1:]...)
							break
						}
					}
				}
			}
		}
		return list, true, nil
	}
	if progs, ok := snap["programs"].([]any); ok {
		var list []map[string]any
		for _, p := range progs {
			if m, ok := p.(map[string]any); ok {
				list = append(list, m)
			}
		}
		return list, true, nil
	}
	return nil, false, nil
}

// programParam lowers a program.Program JSON object into the params shape
// ParsePrograms reads, so the declaration carries one representation.
func programParam(m map[string]any) map[string]any {
	name, _ := m["name"].(string)
	out := map[string]any{"name": name}
	if ct, _ := m["content_type"].(string); ct != "" {
		out["content_type"] = ct
	}
	if d, _ := m["description"].(string); d != "" {
		out["description"] = d
	}
	if tags, ok := m["tags"].([]any); ok && len(tags) > 0 {
		out["tags"] = tags
	}
	if locked, ok := m["locked"].(bool); ok && locked {
		out["locked"] = true
	}
	path, _ := m["path"].(string)
	if path == "" {
		path = name
	}
	out["path"] = path
	if ec, ok := m["entry_content"].(map[string]any); ok {
		if c, _ := ec["content"].(string); c != "" {
			out["content"] = c
		}
		if ft, _ := ec["form_type"].(string); ft == "script" {
			out["form_type"] = "script"
		}
	}
	return out
}

// stripStatePrograms removes the moved program state from a state file,
// preserving the rest of the snapshot.
func stripStatePrograms(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("migrate: read %s: %w", path, err)
	}
	var file map[string]any
	if err := json.Unmarshal(raw, &file); err != nil {
		return fmt.Errorf("migrate: parse %s: %w", path, err)
	}
	snapshot, _ := file["snapshot"].(map[string]any)
	if snapshot == nil {
		return nil
	}
	delete(snapshot, "program_state")
	delete(snapshot, "programs")
	file["snapshot"] = snapshot
	return writeJSON(path, file)
}

// stripMCPModes removes the retired fixed/expose params from mcp workers in a
// project's declaration files.
func stripMCPModes(dir string) error {
	for _, name := range []string{"workers.json", "workers.archived.json"} {
		path := filepath.Join(dir, name)
		set, err := readWorkerSet(path)
		if err != nil || set == nil {
			continue
		}
		if stripMCPModesSet(set) {
			if err := writeJSON(path, set); err != nil {
				return err
			}
			log.Printf("[migrate] %s: removed mcp fixed/expose params", dir)
		}
	}
	return nil
}

// stripMCPModesSet drops the fixed/expose params of every mcp worker (including
// the legacy nested params.mcp form) and reports whether anything changed.
func stripMCPModesSet(set map[string]any) bool {
	workers, _ := set["workers"].([]any)
	changed := false
	for _, raw := range workers {
		w, ok := raw.(map[string]any)
		if !ok || w["type"] != "mcp" {
			continue
		}
		params, _ := w["params"].(map[string]any)
		if params == nil {
			continue
		}
		strip := func(m map[string]any) {
			for _, k := range []string{"expose", "fixed"} {
				if _, ok := m[k]; ok {
					delete(m, k)
					changed = true
				}
			}
		}
		strip(params)
		if nested, ok := params["mcp"].(map[string]any); ok {
			strip(nested)
		}
	}
	return changed
}
