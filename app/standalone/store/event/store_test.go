package eventstore

import (
	"context"
	"database/sql"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/niq-run/niq/core/itfs/event"
	_ "modernc.org/sqlite"
)

// TestListTypeBlacklist verifies the exact + prefix type blacklist with a keep
// override — the talk view's "invisible event" filter moved server-side so
// history pages count real conversation rows instead of worker.* lifecycle
// noise and delta partials.
func TestListTypeBlacklist(t *testing.T) {
	s, err := New(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer s.Close()

	ctx := context.Background()
	events := []event.Event{
		event.New("worker.input", "hiw", map[string]any{"text": "hi"}),
		event.New("worker.abort", "hiw", map[string]any{}),
		event.New("worker.updated", "niq", map[string]any{}),
		event.New("reason.thinking_delta", "niq", map[string]any{}),
		event.New("reason.response", "niq", map[string]any{}),
	}
	if err := s.Append(ctx, events...); err != nil {
		t.Fatalf("Append: %v", err)
	}

	// worker.* is hidden except input/abort; the delta partial is hidden for
	// good measure.
	got, err := s.List(ctx, "*", event.QueryOpts{
		ExcludeTypes:        []string{"reason.thinking_delta"},
		ExcludeTypePrefixes: []string{"worker."},
		KeepTypes:           []string{"worker.input", "worker.abort"},
	})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	var types []string
	for _, e := range got {
		types = append(types, string(e.Type))
	}
	slices.Sort(types)
	want := []string{"reason.response", "worker.abort", "worker.input"}
	if !slices.Equal(types, want) {
		t.Fatalf("blacklist retained %v, want %v", types, want)
	}
}

// TestRequestIDRoundtrip verifies the request_id pairing field survives a
// write + read cycle. The webui correlates a tool invocation with its
// request.* result by request_id, so losing it on persistence would hide
// results after a restart.
func TestRequestIDRoundtrip(t *testing.T) {
	s, err := New(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer s.Close()

	evt := event.New("hello.greet", "niq", map[string]any{"arguments": map[string]any{}})
	evt.RequestId = "call-123"
	evt.Async = true
	evt.TraceID = "trace-1"
	evt.TargetWorkerID = "hello"

	if err := s.Append(context.Background(), evt); err != nil {
		t.Fatalf("Append: %v", err)
	}

	list, err := s.List(context.Background(), "*", event.QueryOpts{Limit: 10})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("List returned %d events, want 1", len(list))
	}
	if got := list[0].RequestId; got != "call-123" {
		t.Fatalf("request_id = %q, want call-123", got)
	}
	if !list[0].Async {
		t.Fatalf("async = false, want true")
	}

	// Get: point lookup by id returns the full stored event.
	got, found, err := s.Get(context.Background(), evt.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if !found || got.RequestId != "call-123" || got.TargetWorkerID != "hello" || !got.Async {
		t.Fatalf("Get = %+v, found=%v", got, found)
	}
	if _, found, _ := s.Get(context.Background(), "unknown-id"); found {
		t.Fatalf("Get of unknown id must report found=false")
	}
}

// TestListRequestIDFilter verifies the request_id query option pairs an
// invocation event with its request.* reply under SQL, mirroring the webui's
// "find the response for this request" flow.
func TestListRequestIDFilter(t *testing.T) {
	s, err := New(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer s.Close()

	inv := event.New("bash", "niq", map[string]any{"cmd": "ls"})
	inv.RequestId = "req-1"
	reply := event.New(event.TypeRequestCompleted, "ws", map[string]any{"result": "ok"})
	reply.RequestId = "req-1"
	other := event.New("bash", "niq", map[string]any{"cmd": "pwd"})
	other.RequestId = "req-2"

	if err := s.Append(context.Background(), inv, reply, other); err != nil {
		t.Fatalf("Append: %v", err)
	}

	got, err := s.List(context.Background(), "*", event.QueryOpts{RequestID: "req-1"})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("request filter = %d events, want 2 (invocation + reply)", len(got))
	}
	for _, e := range got {
		if e.RequestId != "req-1" {
			t.Fatalf("event %s has request_id %q, want req-1", e.ID, e.RequestId)
		}
	}
}

// TestDelegatorIDRoundtripAndFilter verifies the delegation fields survive a
// write/read cycle and that a worker-scoped query (the WebUI's talk/history
// filter) reaches a delegated event through delegator_id — the link the program
// worker sets to the reason worker it relays for.
func TestDelegatorIDRoundtripAndFilter(t *testing.T) {
	s, err := New(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer s.Close()

	// A script sub-call: sent by the program worker, delegated by the reason
	// worker, parented to the program.run request c1.
	child := event.New("bash", "program", map[string]any{"cmd": "ls"})
	child.RequestId = "sub-1"
	child.DelegatorID = "reason"
	child.ParentRequestID = "c1"
	child.TargetWorkerID = "workspace"
	// A top-level event by a different worker, to prove the filter excludes it.
	other := event.New("bash", "niq", map[string]any{})
	if err := s.Append(context.Background(), child, other); err != nil {
		t.Fatalf("Append: %v", err)
	}

	// Field roundtrip via Get.
	got, found, err := s.Get(context.Background(), child.ID)
	if err != nil || !found {
		t.Fatalf("Get: %v found=%v", err, found)
	}
	if got.DelegatorID != "reason" || got.ParentRequestID != "c1" {
		t.Fatalf("delegation fields = %q/%q, want reason/c1", got.DelegatorID, got.ParentRequestID)
	}

	// The reason worker's talk query (sent + received by default) must reach it
	// through delegator_id even though worker_id is program.
	byReason, err := s.List(context.Background(), "*", event.QueryOpts{WorkerIDs: []string{"reason"}})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(byReason) != 1 || byReason[0].ID != child.ID {
		t.Fatalf("reason-scoped query = %v, want only the delegated child", byReason)
	}

	// A received-only filter must NOT match delegator_id (the reason worker is
	// the delegator/source, not the recipient).
	received, err := s.List(context.Background(), "*", event.QueryOpts{
		WorkerIDs:   []string{"reason"},
		WorkerRoles: []string{event.RoleReceived},
	})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(received) != 0 {
		t.Fatalf("received-only query = %v, want none", received)
	}
}

// TestOriginWorkerIDRoundtripAndFilter verifies the flat indirect attribution
// survives persistence and that the default worker scope includes it while
// explicit sent/received roles do not.
func TestOriginWorkerIDRoundtripAndFilter(t *testing.T) {
	s, err := New(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer s.Close()
	ctx := context.Background()

	approval := event.New(event.TypeElicitationRequest, "ws", map[string]any{"mode": "decision"})
	approval.RequestId = approval.ID
	approval.OriginWorkerID = "reason"
	approval.ParentRequestID = "call-ls"
	other := event.New("bash", "other", map[string]any{})
	if err := s.Append(ctx, approval, other); err != nil {
		t.Fatalf("Append: %v", err)
	}

	got, found, err := s.Get(ctx, approval.ID)
	if err != nil || !found {
		t.Fatalf("Get: %v found=%v", err, found)
	}
	if got.OriginWorkerID != "reason" || got.ParentRequestID != "call-ls" {
		t.Fatalf("origin/parent = %q/%q, want reason/call-ls", got.OriginWorkerID, got.ParentRequestID)
	}

	byReason, err := s.List(ctx, "*", event.QueryOpts{WorkerIDs: []string{"reason"}})
	if err != nil || len(byReason) != 1 || byReason[0].ID != approval.ID {
		t.Fatalf("default reason scope = %v, err=%v; want only approval", byReason, err)
	}
	sent, err := s.List(ctx, "*", event.QueryOpts{WorkerIDs: []string{"reason"}, WorkerRoles: []string{event.RoleSent}})
	if err != nil || len(sent) != 0 {
		t.Fatalf("sent-only reason scope = %v, err=%v; want none", sent, err)
	}
	received, err := s.List(ctx, "*", event.QueryOpts{WorkerIDs: []string{"reason"}, WorkerRoles: []string{event.RoleReceived}})
	if err != nil || len(received) != 0 {
		t.Fatalf("received-only reason scope = %v, err=%v; want none", received, err)
	}
	origin, err := s.List(ctx, "*", event.QueryOpts{WorkerIDs: []string{"reason"}, WorkerRoles: []string{event.RoleOrigin}})
	if err != nil || len(origin) != 1 || origin[0].ID != approval.ID {
		t.Fatalf("origin-only reason scope = %v, err=%v; want only approval", origin, err)
	}

	var detail string
	if err := s.db.QueryRow(`EXPLAIN QUERY PLAN
		SELECT id FROM events e
		WHERE e.origin_worker_id = ? AND e.origin_worker_id != ''
		ORDER BY e.timestamp DESC, e.id DESC LIMIT ?`, "reason", 2).Scan(new(int), new(int), new(int), &detail); err != nil {
		t.Fatalf("explain: %v", err)
	}
	if !strings.Contains(detail, "idx_events_origin_nonempty_time_id") {
		t.Fatalf("origin query did not use partial index: %s", detail)
	}
}

// TestListLiftsLegacySecondTimestamps pins the one-way bridge over the unit
// change: rows written while the bus stamped whole seconds come back as
// milliseconds, so a caller measuring a span (a tool call's duration) never has
// to ask which era a row is from. Ordering is pinned too — old rows are the
// older ones, and a seconds value is always below a millisecond one, so the
// mixed column still sorts chronologically.
func TestListLiftsLegacySecondTimestamps(t *testing.T) {
	s, err := New(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer s.Close()

	// 1764600000s ≈ 2025-12-01T18:40Z: a row as the old bus persisted it.
	const legacySeconds = int64(1764600000)
	const legacyMillis = legacySeconds * 1000
	if _, err := s.db.Exec(`INSERT INTO events (id, type, worker_id, payload, timestamp)
		VALUES (?, ?, ?, ?, ?)`, "legacy", "bash", "niq", "{}", legacySeconds); err != nil {
		t.Fatalf("insert legacy row: %v", err)
	}
	fresh := event.New("bash", "niq", map[string]any{"cmd": "ls"})
	if err := s.Append(context.Background(), fresh); err != nil {
		t.Fatalf("Append: %v", err)
	}

	got, err := s.List(context.Background(), "*", event.QueryOpts{})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("List returned %d events, want 2", len(got))
	}
	if got[0].ID != "legacy" {
		t.Fatalf("ascending order put %q first, want the older legacy row", got[0].ID)
	}
	if got[0].Timestamp != legacyMillis {
		t.Fatalf("legacy ts = %d, want %d (seconds lifted to milliseconds)", got[0].Timestamp, legacyMillis)
	}
	if got[1].Timestamp != fresh.Timestamp {
		t.Fatalf("fresh ts = %d, want %d unchanged", got[1].Timestamp, fresh.Timestamp)
	}

	one, ok, err := s.Get(context.Background(), "legacy")
	if err != nil || !ok {
		t.Fatalf("Get: %v ok=%v", err, ok)
	}
	if one.Timestamp != legacyMillis {
		t.Fatalf("Get ts = %d, want %d", one.Timestamp, legacyMillis)
	}
}

// TestMigrateAddsRequestIDColumn verifies a database created with the old
// schema (no request_id) is upgraded in place by New's migrate step, and that
// newly appended events persist request_id.
func TestMigrateAddsRequestIDColumn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.db")

	// Create a db with the pre-request_id schema.
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(`
		CREATE TABLE events (
			id              TEXT PRIMARY KEY,
			type            TEXT NOT NULL,
			worker_id       TEXT NOT NULL,
			payload         TEXT NOT NULL DEFAULT '{}',
			timestamp       INTEGER NOT NULL,
			target_worker_id TEXT DEFAULT '',
			recipients      TEXT DEFAULT '',
			trace_id        TEXT,
			specversion     TEXT,
			dataschema      TEXT
		)`); err != nil {
		t.Fatal(err)
	}
	old.Close()

	s, err := New(path)
	if err != nil {
		t.Fatalf("New (migrate): %v", err)
	}
	defer s.Close()

	evt := event.New("hello.greet", "hello", nil)
	evt.RequestId = "call-456"
	if err := s.Append(context.Background(), evt); err != nil {
		t.Fatalf("Append after migrate: %v", err)
	}
	list, err := s.List(context.Background(), "*", event.QueryOpts{Limit: 10})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(list) != 1 || list[0].RequestId != "call-456" {
		t.Fatalf("after migrate got %+v, want 1 event with request_id call-456", list)
	}
}

// TestListRecipientHistoryBranch verifies the indexed recipient branch: new
// broadcast recipients are queried in time order (respecting roles, limit and
// direction), while pre-migration recipient rows without the denormalized
// timestamp/event_id are intentionally left out.
func TestListRecipientHistoryBranch(t *testing.T) {
	s, err := New(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer s.Close()
	ctx := context.Background()

	mkBroadcast := func(id string, ts int64, recipients ...string) event.Event {
		e := event.New("worker.input", "sender", map[string]any{"id": id})
		e.ID = id
		e.Timestamp = ts
		e.Recipients = recipients
		return e
	}
	ev1 := mkBroadcast("b1", 1000, "a", "b")
	ev2 := mkBroadcast("b2", 2000, "b")
	if err := s.Append(ctx, ev1, ev2); err != nil {
		t.Fatalf("Append: %v", err)
	}

	got, err := s.List(ctx, "*", event.QueryOpts{WorkerIDs: []string{"a"}, WorkerRoles: []string{event.RoleReceived}, Desc: true, Limit: 10})
	if err != nil || len(got) != 1 || got[0].ID != "b1" {
		t.Fatalf("received a = %+v, err=%v; want [b1]", got, err)
	}
	if got, err = s.List(ctx, "*", event.QueryOpts{WorkerIDs: []string{"a"}, WorkerRoles: []string{event.RoleSent}}); err != nil || len(got) != 0 {
		t.Fatalf("sent a = %+v, err=%v; want none", got, err)
	}
	got, err = s.List(ctx, "*", event.QueryOpts{WorkerIDs: []string{"b"}, Desc: true, Limit: 1})
	if err != nil || len(got) != 1 || got[0].ID != "b2" {
		t.Fatalf("latest b = %+v, err=%v; want [b2]", got, err)
	}
	got, err = s.List(ctx, "*", event.QueryOpts{WorkerIDs: []string{"b"}, Limit: 1})
	if err != nil || len(got) != 1 || got[0].ID != "b1" {
		t.Fatalf("oldest b = %+v, err=%v; want [b1]", got, err)
	}

	// A historical recipient row without timestamp/event_id stays unqueryable
	// through the recipient branch, while the event itself stays global history.
	legacy := event.New("worker.input", "sender", map[string]any{"legacy": true})
	legacy.ID = "legacy-broadcast"
	legacy.Timestamp = 1500
	if _, err := s.db.Exec(`INSERT INTO events (id, type, worker_id, payload, timestamp, recipients) VALUES (?, ?, ?, ?, ?, ?)`,
		legacy.ID, string(legacy.Type), legacy.WorkerId, `{}`, legacy.Timestamp, `["a"]`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO event_recipients (event_rowid, worker_id) SELECT rowid, 'a' FROM events WHERE id = ?`, legacy.ID); err != nil {
		t.Fatal(err)
	}
	got, err = s.List(ctx, "*", event.QueryOpts{WorkerIDs: []string{"a"}, Limit: 10})
	if err != nil {
		t.Fatalf("List after legacy row: %v", err)
	}
	for _, e := range got {
		if e.ID == legacy.ID {
			t.Fatal("legacy recipient row without ordering columns must not match the recipient branch")
		}
	}
	all, err := s.List(ctx, "*", event.QueryOpts{Limit: 10})
	if err != nil || len(all) != 3 {
		t.Fatalf("global history = %d, err=%v; want 3 (legacy event still present)", len(all), err)
	}
}

// TestListWorkerBranchesApplyFiltersBeforeLimit verifies filters are evaluated
// inside each branch before LIMIT, so newer filtered-out rows cannot make a
// page come back short, and anchor/limit semantics survive the branch merge.
func TestListWorkerBranchesApplyFiltersBeforeLimit(t *testing.T) {
	s, err := New(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer s.Close()
	ctx := context.Background()

	var batch []event.Event
	for i := 0; i < 10; i++ {
		noise := event.New("noise", "w", map[string]any{})
		noise.Timestamp = int64(1000 + i*10)
		batch = append(batch, noise)
		wanted := event.New("wanted", "w", map[string]any{})
		wanted.Timestamp = int64(1001 + i*10)
		batch = append(batch, wanted)
	}
	if err := s.Append(ctx, batch...); err != nil {
		t.Fatalf("Append: %v", err)
	}

	got, err := s.List(ctx, "*", event.QueryOpts{
		WorkerIDs: []string{"w"}, Types: []string{"wanted"}, Desc: true, Limit: 3,
	})
	if err != nil || len(got) != 3 {
		t.Fatalf("filtered worker page = %d events, err=%v; want 3", len(got), err)
	}
	for i := 1; i < len(got); i++ {
		if got[i].Timestamp > got[i-1].Timestamp {
			t.Fatalf("filtered page not descending: %+v", got)
		}
	}
	if got[0].Type != "wanted" || got[1].Type != "wanted" || got[2].Type != "wanted" {
		t.Fatalf("filtered page has wrong types: %+v", got)
	}
	next, err := s.List(ctx, "*", event.QueryOpts{
		WorkerIDs: []string{"w"}, Types: []string{"wanted"}, Desc: true, Limit: 3,
		BeforeID: got[len(got)-1].ID,
	})
	if err != nil || len(next) != 3 {
		t.Fatalf("next page = %d events, err=%v; want 3", len(next), err)
	}
	if next[0].ID == got[0].ID {
		t.Fatalf("next page did not advance: %+v", next)
	}
}

// TestListDelegatorBranchUsesPartialIndex verifies the delegated-sent branch:
// events whose worker_id is program but whose delegator_id is the caller are
// returned under the caller in time order with LIMIT, and the partial index is
// chosen.
func TestListDelegatorBranchUsesPartialIndex(t *testing.T) {
	s, err := New(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer s.Close()
	ctx := context.Background()

	baseTS := int64(1_700_000_000_000)
	for i, ts := range []int64{baseTS + 1000, baseTS + 3000, baseTS + 2000} {
		e := event.New("bash", "program", map[string]any{"i": i})
		e.Timestamp = ts
		e.DelegatorID = "niq"
		if err := s.Append(ctx, e); err != nil {
			t.Fatalf("Append delegated: %v", err)
		}
	}
	plain := event.New("bash", "program", map[string]any{})
	plain.Timestamp = baseTS + 9000
	if err := s.Append(ctx, plain); err != nil {
		t.Fatalf("Append plain: %v", err)
	}

	got, err := s.List(ctx, "*", event.QueryOpts{
		WorkerIDs: []string{"niq"}, WorkerRoles: []string{event.RoleSent}, Desc: true, Limit: 2,
	})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(got) != 2 || got[0].Timestamp != baseTS+3000 || got[1].Timestamp != baseTS+2000 {
		t.Fatalf("latest delegated = %+v, want timestamps [3000 2000] relative to base", got)
	}

	rows, err := s.db.Query(`EXPLAIN QUERY PLAN
		SELECT id FROM events e
		WHERE e.delegator_id = ? AND e.delegator_id != ''
		ORDER BY e.timestamp DESC, e.id DESC LIMIT ?`, "niq", 2)
	if err != nil {
		t.Fatalf("explain: %v", err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var a, b, c int
		var detail string
		if err := rows.Scan(&a, &b, &c, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	if joined := strings.Join(plan, "\n"); !strings.Contains(joined, "idx_events_delegator_nonempty_time_id") {
		t.Fatalf("delegator query did not use partial index:\n%s", joined)
	}
}

// TestMigrateAddsRecipientOrderingColumns verifies an old event_recipients
// table is upgraded in place with the denormalized columns and that new
// broadcasts are queryable through the recipient branch.
func TestMigrateAddsRecipientOrderingColumns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.db")
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(`
		CREATE TABLE events (
			id TEXT PRIMARY KEY, type TEXT NOT NULL, worker_id TEXT NOT NULL,
			payload TEXT NOT NULL DEFAULT '{}', timestamp INTEGER NOT NULL,
			target_worker_id TEXT DEFAULT '', recipients TEXT DEFAULT '',
			trace_id TEXT, specversion TEXT, dataschema TEXT
		);
		CREATE TABLE event_recipients (
			event_rowid INTEGER NOT NULL, worker_id TEXT NOT NULL,
			PRIMARY KEY (event_rowid, worker_id)
		);
		INSERT INTO events (id, type, worker_id, payload, timestamp, recipients)
			VALUES ('old', 'worker.input', 'sender', '{}', 100, '["r"]');
		INSERT INTO event_recipients (event_rowid, worker_id)
			SELECT rowid, 'r' FROM events WHERE id = 'old';
	`); err != nil {
		t.Fatal(err)
	}
	old.Close()

	s, err := New(path)
	if err != nil {
		t.Fatalf("New migrate: %v", err)
	}
	defer s.Close()
	newEvt := event.New("worker.input", "sender", map[string]any{})
	newEvt.Timestamp = 1000
	newEvt.Recipients = []string{"r"}
	if err := s.Append(context.Background(), newEvt); err != nil {
		t.Fatalf("Append: %v", err)
	}
	got, err := s.List(context.Background(), "*", event.QueryOpts{WorkerIDs: []string{"r"}})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(got) != 2 || got[0].ID != "old" || got[1].ID != newEvt.ID {
		t.Fatalf("recipient history after migration = %+v, want old and new broadcasts", got)
	}
	var ts int64
	var eid string
	if err := s.db.QueryRow(`SELECT timestamp, event_id FROM event_recipients WHERE worker_id = 'r' ORDER BY event_rowid LIMIT 1`).Scan(&ts, &eid); err != nil {
		t.Fatalf("read backfilled recipient: %v", err)
	}
	if ts != 100 || eid != "old" {
		t.Fatalf("backfilled recipient = (%d, %q), want (100, old)", ts, eid)
	}
}

// TestRequestIDLookupUsesIndex guards the by-request poll the WebUI runs after
// every manually sent event: it must seek on request_id, not scan. Without the
// index a 1.2M-row store answered each poll in ~2s, so a reply that had already
// been persisted looked seconds late.
func TestRequestIDLookupUsesIndex(t *testing.T) {
	s, err := New(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer s.Close()

	rows, err := s.db.Query(`EXPLAIN QUERY PLAN
		SELECT id, type FROM events WHERE 1=1 AND request_id = ?
		ORDER BY timestamp DESC, id DESC`, "req-1")
	if err != nil {
		t.Fatalf("explain: %v", err)
	}
	defer rows.Close()

	var plan []string
	for rows.Next() {
		var id, parent, notUsed int
		var detail string
		if err := rows.Scan(&id, &parent, &notUsed, &detail); err != nil {
			t.Fatalf("scan plan: %v", err)
		}
		plan = append(plan, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("plan rows: %v", err)
	}
	joined := strings.Join(plan, "\n")
	if !strings.Contains(joined, "idx_events_request_id") {
		t.Fatalf("request_id lookup does not use its index:\n%s", joined)
	}
}
