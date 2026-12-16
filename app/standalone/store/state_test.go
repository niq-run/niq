package store

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	coreworker "github.com/niq-run/niq/core/itfs/worker"
)

// TestSaveStateLeavesActivityAlone pins the separation: a state write is not an
// activity write. The snapshot does not carry last_active_at, and the index is
// the only place a stamp lives.
func TestSaveStateLeavesActivityAlone(t *testing.T) {
	root := t.TempDir()
	st, err := NewState(root)
	if err != nil {
		t.Fatalf("NewState: %v", err)
	}
	snap := []byte(`{"transcript":null}`)
	if err := st.SaveState("w1", coreworker.StateRunning, snap); err != nil {
		t.Fatalf("SaveState: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "w1", activityFileName)); !os.IsNotExist(err) {
		t.Fatalf("SaveState created an activity stamp: %v", err)
	}
	if _, ok, err := st.Activity().LastActive("w1"); err != nil || ok {
		t.Fatalf("LastActive = ok %v, err %v; want false, nil", ok, err)
	}
}

// TestLoadStateStatusReadsOnlyHeader verifies the lightweight lifecycle read:
// it answers from the leading state field even when the snapshot tail is broken,
// and reports missing workers as absent.
func TestLoadStateStatusReadsOnlyHeader(t *testing.T) {
	root := t.TempDir()
	st, err := NewState(root)
	if err != nil {
		t.Fatalf("NewState: %v", err)
	}
	if err := st.SaveState("w1", coreworker.StateSuspended, []byte(`{"k":"v"}`)); err != nil {
		t.Fatalf("SaveState: %v", err)
	}
	if got, ok, err := st.LoadStateStatus("w1"); err != nil || !ok || got != coreworker.StateSuspended {
		t.Fatalf("LoadStateStatus(w1) = %q, %v, %v; want suspended, true, nil", got, ok, err)
	}
	if _, ok, err := st.LoadStateStatus("missing"); err != nil || ok {
		t.Fatalf("LoadStateStatus(missing) = ok %v, err %v; want false, nil", ok, err)
	}
	// Corrupt the snapshot tail: status must still read from the header.
	path := filepath.Join(root, "w1", "state.json")
	if err := os.WriteFile(path, []byte(`{"state":"suspended","snapshot":{broken`), 0644); err != nil {
		t.Fatal(err)
	}
	if got, ok, err := st.LoadStateStatus("w1"); err != nil || !ok || got != coreworker.StateSuspended {
		t.Fatalf("LoadStateStatus(corrupt tail) = %q, %v, %v; want suspended, true, nil", got, ok, err)
	}
}

// TestLoadStateReadsOnlyTheTarget pins the point-read extension: it returns
// one worker's record, treats a missing or corrupt target as no state like
// LoadAll does, and is not disturbed by another worker's unreadable file.
func TestLoadStateReadsOnlyTheTarget(t *testing.T) {
	root := t.TempDir()
	st, err := NewState(root)
	if err != nil {
		t.Fatalf("NewState: %v", err)
	}
	if err := st.SaveState("w1", coreworker.StateSuspended, []byte(`{"k":"v"}`)); err != nil {
		t.Fatalf("SaveState: %v", err)
	}
	const encoded = "泥鳅"
	if err := st.SaveState(encoded, coreworker.StateRunning, []byte(`{}`)); err != nil {
		t.Fatalf("SaveState encoded: %v", err)
	}
	badDir := filepath.Join(root, "bad")
	if err := os.MkdirAll(badDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(badDir, "state.json"), []byte("{truncated"), 0644); err != nil {
		t.Fatal(err)
	}

	rec, ok, err := st.LoadState("w1")
	if err != nil || !ok {
		t.Fatalf("LoadState(w1) = ok %v, err %v", ok, err)
	}
	if rec.ID != "w1" || rec.State != coreworker.StateSuspended || !strings.Contains(string(rec.Snapshot), `"k"`) {
		t.Fatalf("LoadState(w1) = %+v", rec)
	}
	rec, ok, err = st.LoadState(encoded)
	if err != nil || !ok || rec.ID != encoded {
		t.Fatalf("LoadState(encoded) = %+v, ok %v, err %v", rec, ok, err)
	}
	if _, ok, err := st.LoadState("missing"); err != nil || ok {
		t.Fatalf("LoadState(missing) = ok %v, err %v; want false, nil", ok, err)
	}
	if _, ok, err := st.LoadState("bad"); err != nil || ok {
		t.Fatalf("LoadState(bad) = ok %v, err %v; want false, nil", ok, err)
	}
}

// TestLoadAllRecoversEncodedID pins the directory round-trip for an id that is
// not path-safe: DirName encodes it, and LoadAll must report the original id,
// not the encoded directory name.
func TestLoadAllRecoversEncodedID(t *testing.T) {
	root := t.TempDir()
	st, err := NewState(root)
	if err != nil {
		t.Fatalf("NewState: %v", err)
	}
	const id = "泥鳅"
	if err := st.SaveState(id, coreworker.StateRunning, []byte(`{}`)); err != nil {
		t.Fatalf("SaveState: %v", err)
	}
	recs, err := st.LoadAll()
	if err != nil {
		t.Fatalf("LoadAll: %v", err)
	}
	if len(recs) != 1 || recs[0].ID != id {
		t.Fatalf("LoadAll ids = %+v, want [%q]", recs, id)
	}
}

// TestDeleteDropsActivity verifies a destroyed worker leaves no stamp behind, in
// memory or on disk: re-creating the id must start without a position.
func TestDeleteDropsActivity(t *testing.T) {
	root := t.TempDir()
	st, err := NewState(root)
	if err != nil {
		t.Fatalf("NewState: %v", err)
	}
	at := time.Date(2026, 12, 3, 3, 0, 0, 0, time.UTC)
	if err := st.Activity().Save("w1", at); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if err := st.SaveState("w1", coreworker.StateRunning, []byte(`{}`)); err != nil {
		t.Fatalf("SaveState: %v", err)
	}

	if err := st.Delete("w1"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "w1")); !os.IsNotExist(err) {
		t.Fatalf("worker dir still present: %v", err)
	}
	if _, ok, err := st.Activity().LastActive("w1"); err != nil || ok {
		t.Fatalf("LastActive after Delete = ok %v, err %v; want false, nil", ok, err)
	}
}

// ── activity index ──

// TestActivityStampRoundTrip verifies the stamp a worker writes on every event:
// it persists, reads back, and never moves backwards.
func TestActivityStampRoundTrip(t *testing.T) {
	root := t.TempDir()
	a, err := NewActivity(root)
	if err != nil {
		t.Fatalf("NewActivity: %v", err)
	}
	at := time.Date(2026, 12, 3, 1, 2, 3, 0, time.UTC)

	if err := a.Save("w1", at); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "w1", activityFileName)); err != nil {
		t.Fatalf("stamp file missing: %v", err)
	}
	got, ok, err := a.LastActive("w1")
	if err != nil {
		t.Fatalf("LastActive: %v", err)
	}
	if !ok || !got.Equal(at) {
		t.Fatalf("LastActive = %v, %v; want %v, true", got, ok, at)
	}

	// A checkpoint racing with a newer event must not rewind the visible order.
	if err := a.Save("w1", at.Add(-time.Hour)); err != nil {
		t.Fatalf("Save older: %v", err)
	}
	if got, _, _ := a.LastActive("w1"); !got.Equal(at) {
		t.Fatalf("stamp moved backwards to %v", got)
	}

	// A worker that never recorded activity has no stamp.
	if _, ok, err := a.LastActive("never"); err != nil || ok {
		t.Fatalf("LastActive(never) = ok %v, err %v; want false, nil", ok, err)
	}
}

// TestActivityIsPersistedForANewStore verifies the file, not the cache, carries
// the stamp: a fresh store over the same root (the restart case) reads it back.
func TestActivityIsPersistedForANewStore(t *testing.T) {
	root := t.TempDir()
	at := time.Date(2026, 12, 3, 5, 6, 7, 0, time.UTC)
	first, err := NewActivity(root)
	if err != nil {
		t.Fatalf("NewActivity: %v", err)
	}
	if err := first.Save("w1", at); err != nil {
		t.Fatalf("Save: %v", err)
	}

	restarted, err := NewActivity(root)
	if err != nil {
		t.Fatalf("NewActivity (restart): %v", err)
	}
	got, ok, err := restarted.LastActive("w1")
	if err != nil || !ok || !got.Equal(at) {
		t.Fatalf("after restart: %v, %v, %v; want %v, true, nil", got, ok, err, at)
	}
}

// TestActivityReadsTheFileEveryTime pins that there is no cache: the file is
// the only copy, so removing it makes the stamp disappear, and a stamp written
// by any other index over the same root is visible on the next read.
func TestActivityReadsTheFileEveryTime(t *testing.T) {
	root := t.TempDir()
	a, err := NewActivity(root)
	if err != nil {
		t.Fatalf("NewActivity: %v", err)
	}
	if _, ok, err := a.LastActive("w1"); err != nil || ok {
		t.Fatalf("LastActive before any stamp = ok %v, err %v; want false, nil", ok, err)
	}

	at := time.Date(2026, 12, 3, 8, 0, 0, 0, time.UTC)
	if err := a.Save("w1", at); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if got, ok, err := a.LastActive("w1"); err != nil || !ok || !got.Equal(at) {
		t.Fatalf("LastActive = %v, %v, %v; want %v, true, nil", got, ok, err, at)
	}

	// Another index over the same root (a worker created after the roster was
	// read) is seen immediately — nothing to invalidate.
	later := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	other, err := NewActivity(root)
	if err != nil {
		t.Fatalf("NewActivity (other): %v", err)
	}
	if err := other.Save("late", later); err != nil {
		t.Fatalf("Save (other): %v", err)
	}
	if got, ok, err := a.LastActive("late"); err != nil || !ok || !got.Equal(later) {
		t.Fatalf("LastActive(late) = %v, %v, %v; want %v, true, nil", got, ok, err, later)
	}

	// With the file gone there is no stamp: a read must not answer from memory.
	if err := os.Remove(filepath.Join(root, "w1", activityFileName)); err != nil {
		t.Fatalf("remove stamp: %v", err)
	}
	if _, ok, err := a.LastActive("w1"); err != nil || ok {
		t.Fatalf("LastActive after removing the file = ok %v, err %v; want false, nil", ok, err)
	}
}

// TestActivityConcurrentSavesStayMonotonic exercises the per-worker lock: many
// writers, out of order, must still leave the newest stamp visible.
func TestActivityConcurrentSavesStayMonotonic(t *testing.T) {
	a, err := NewActivity(t.TempDir())
	if err != nil {
		t.Fatalf("NewActivity: %v", err)
	}
	base := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			// Half the writers send an older stamp (the checkpoint path).
			offset := time.Duration(i) * time.Second
			if i%2 == 0 {
				offset = -offset
			}
			if err := a.Save("w1", base.Add(offset)); err != nil {
				t.Errorf("Save: %v", err)
			}
			_, _, _ = a.LastActive("w1")
		}(i)
	}
	wg.Wait()

	want := base.Add(49 * time.Second)
	got, ok, err := a.LastActive("w1")
	if err != nil || !ok {
		t.Fatalf("LastActive = ok %v, err %v; want true, nil", ok, err)
	}
	if !got.Equal(want) {
		t.Fatalf("LastActive = %v, want %v", got, want)
	}
}
