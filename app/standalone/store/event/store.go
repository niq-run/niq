// Package eventstore implements [event.AppendStore] backed by a local SQLite
// database. The directory says what it stores (events); SQLite is the backend.
package eventstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/niq-run/niq/core/itfs/event"

	_ "modernc.org/sqlite"
)

// Store is a persistent event store backed by SQLite.
type Store struct {
	db *sql.DB
}

// New opens (or creates) a SQLite-backed event store at the given path.
func New(path string) (*Store, error) {
	// Pragmas ride the DSN so EVERY pooled connection gets them. busy_timeout
	// and synchronous are per-connection settings — a one-off db.Exec only
	// reaches whichever pooled connection happens to serve it, leaving the
	// rest at busy_timeout=0, which fails instantly with SQLITE_BUSY on lock
	// contention. 5000 ms makes contended writers wait instead of erroring
	// (without it events were dropped: delivered to SSE but never persisted,
	// so the event query silently missed tool replies).
	dsn := "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("sqlite: open: %w", err)
	}
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// Close releases the database connection.
func (s *Store) Close() error {
	return s.db.Close()
}

func (s *Store) migrate() error {
	query := `
	CREATE TABLE IF NOT EXISTS events (
		id              TEXT PRIMARY KEY,
		type            TEXT NOT NULL,
		worker_id       TEXT NOT NULL,
		payload         TEXT NOT NULL DEFAULT '{}',
		timestamp       INTEGER NOT NULL,
		target_worker_id TEXT DEFAULT '',
		recipients      TEXT DEFAULT '',
		trace_id        TEXT,
		request_id      TEXT,
		specversion     TEXT,
		dataschema      TEXT,
		delegator_id    TEXT DEFAULT '',
		parent_request_id TEXT DEFAULT '',
		origin_worker_id TEXT DEFAULT '',
		async           INTEGER NOT NULL DEFAULT 0
	);
	-- Chronological pagination of "all history" (no worker filter). The ORDER BY
	-- is (timestamp, id) — id is the tiebreak that makes same-second events page
	-- without skips — so the index carries id too: without it every page needed
	-- a temp b-tree over the whole range instead of a seek.
	CREATE INDEX IF NOT EXISTS idx_events_time_id ON events(timestamp DESC, id DESC);
	-- The older timestamp-only index is a prefix of the one above: keep it and
	-- every insert pays for two overlapping entries. Dropping an index is cheap
	-- (no table rewrite), so old stores are cleaned on the next open.
	DROP INDEX IF EXISTS idx_events_time;

	-- Recipients, normalized: one row per (event, delivered-to worker). The
	-- recipients JSON column stays as the display source of truth, but queries
	-- match through this table — exact equality on an indexed column, where
	-- LIKE on the JSON string both full-scanned AND false-matched substring
	-- ids (niq matching niq-workspace). timestamp/event_id are denormalized from
	-- the event so the recipient branch can seek in time order like the other
	-- worker-history branches; rows written before those columns existed are
	-- backfilled from their event on open.
	CREATE TABLE IF NOT EXISTS event_recipients (
		event_rowid INTEGER NOT NULL,
		worker_id   TEXT NOT NULL,
		timestamp   INTEGER,
		event_id    TEXT,
		PRIMARY KEY (event_rowid, worker_id)
	);
	`
	if _, err := s.db.Exec(query); err != nil {
		return err
	}
	// Older databases predate later columns: add them so request → response
	// pairing (request_id), delegation attribution (delegator_id) and the
	// invocation parent edge (parent_request_id) survive restart. The webui relies
	// on the first for tool-call pairing and on the last two to nest a run's
	// delegated sub-calls and keep its balance/ACL attribution.
	rows, err := s.db.Query(`PRAGMA table_info(events)`)
	if err != nil {
		return err
	}
	defer rows.Close()
	have := map[string]bool{}
	for rows.Next() {
		var cid, notnull, pk int
		var name, ctype string
		var dflt any
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return err
		}
		have[name] = true
	}
	if err := rows.Err(); err != nil {
		return err
	}
	// Close the cursor before the ALTERs: writing schema while a PRAGMA read is
	// still open on the same connection can trip "table is locked".
	if err := rows.Close(); err != nil {
		return err
	}
	for _, col := range []struct{ name, ddl string }{
		{"request_id", "request_id TEXT"},
		{"delegator_id", "delegator_id TEXT DEFAULT ''"},
		{"parent_request_id", "parent_request_id TEXT DEFAULT ''"},
		{"origin_worker_id", "origin_worker_id TEXT DEFAULT ''"},
		{"async", "async INTEGER NOT NULL DEFAULT 0"},
	} {
		if have[col.name] {
			continue
		}
		if _, err := s.db.Exec(`ALTER TABLE events ADD COLUMN ` + col.ddl); err != nil {
			return err
		}
	}

	// Request → reply pairing: the WebUI asks a worker a question and polls
	// "all events carrying this request_id" until request.completed lands.
	// Without this index that query has no equality column to seek on, so it
	// walks every row — and cannot stop early, since a LIMIT counts matches and
	// there are only one or two. On a 1.2M-row store every poll took ~2s, which
	// the UI showed as a reply that "arrived late" long after the worker had
	// already answered. Created after the column exists: an old store gains it
	// by the ALTER above, and indexing it before that fails.
	if _, err := s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_events_request_id ON events(request_id)`); err != nil {
		return err
	}

	// event_recipients later gained the denormalized event ordering keys. Add
	// them without backfilling: old rows stay NULL and are intentionally left
	// out of the recipient-history branch.
	rrows, err := s.db.Query(`PRAGMA table_info(event_recipients)`)
	if err != nil {
		return err
	}
	rhave := map[string]bool{}
	for rrows.Next() {
		var cid, notnull, pk int
		var name, ctype string
		var dflt any
		if err := rrows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			_ = rrows.Close()
			return err
		}
		rhave[name] = true
	}
	if err := rrows.Err(); err != nil {
		_ = rrows.Close()
		return err
	}
	if err := rrows.Close(); err != nil {
		return err
	}
	for _, col := range []struct{ name, ddl string }{
		{"timestamp", "timestamp INTEGER"},
		{"event_id", "event_id TEXT"},
	} {
		if rhave[col.name] {
			continue
		}
		if _, err := s.db.Exec(`ALTER TABLE event_recipients ADD COLUMN ` + col.ddl); err != nil {
			return err
		}
	}
	// Older rows were written before the ordering keys existed. Backfill them
	// from their event: without this, a human worker.input delivered to a
	// worker only through Recipients falls out of that worker's scoped history
	// (the talk view then cannot find the input that triggered each reply).
	// Existing rows are updated once; later opens find no NULL rows to touch.
	if _, err := s.db.Exec(`
		UPDATE event_recipients
		SET timestamp = (SELECT e.timestamp FROM events e WHERE e.rowid = event_recipients.event_rowid),
		    event_id  = (SELECT e.id        FROM events e WHERE e.rowid = event_recipients.event_rowid)
		WHERE timestamp IS NULL OR event_id IS NULL
	`); err != nil {
		return fmt.Errorf("backfill event_recipients: %w", err)
	}

	// Worker-scoped history now resolves each branch through an index ordered
	// by (timestamp DESC, id DESC) and merges only the per-branch limit; these
	// composite indexes replace the older timestamp-only ones.
	if _, err := s.db.Exec(`
		CREATE INDEX IF NOT EXISTS idx_events_worker_time_id ON events(worker_id, timestamp DESC, id DESC);
		CREATE INDEX IF NOT EXISTS idx_events_target_time_id ON events(target_worker_id, timestamp DESC, id DESC);
		-- Trace lookups (a reply's missing trigger, filtered by trace + type)
		-- seek straight to the trace's events in time order instead of scanning
		-- the whole timeline backwards when the trace has no matching event.
		CREATE INDEX IF NOT EXISTS idx_events_trace_time_id ON events(trace_id, timestamp DESC, id DESC);
		-- Delegation is rare (most events have no delegator): keep this index
		-- partial so it only stores delegated rows and stays cheap to write.
		CREATE INDEX IF NOT EXISTS idx_events_delegator_nonempty_time_id
			ON events(delegator_id, timestamp DESC, id DESC)
			WHERE delegator_id != '';
		-- Origin attribution is rare (only indirect productions set it): keep
		-- this index partial so it stores only those rows and stays cheap.
		CREATE INDEX IF NOT EXISTS idx_events_origin_nonempty_time_id
			ON events(origin_worker_id, timestamp DESC, id DESC)
			WHERE origin_worker_id != '';
		CREATE INDEX IF NOT EXISTS idx_event_recipients_worker_time
			ON event_recipients(worker_id, timestamp DESC, event_id DESC, event_rowid)
			WHERE timestamp IS NOT NULL;
		DROP INDEX IF EXISTS idx_events_worker_time;
		DROP INDEX IF EXISTS idx_events_target_time;
		DROP INDEX IF EXISTS idx_events_delegator;
		DROP INDEX IF EXISTS idx_events_delegator_time_id;
		DROP INDEX IF EXISTS idx_event_recipients_worker;
	`); err != nil {
		return err
	}
	return nil
}

// Append implements [event.AppendStore].
func (s *Store) Append(ctx context.Context, events ...event.Event) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("sqlite: append: %w", err)
	}
	defer tx.Rollback()

	for _, evt := range events {
		payload, _ := json.Marshal(evt.Payload)
		recipients, _ := json.Marshal(evt.Recipients)
		async := 0
		if evt.Async {
			async = 1
		}
		_, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO events
			(id, type, worker_id, payload, timestamp, target_worker_id, recipients, trace_id, request_id, specversion, dataschema, delegator_id, parent_request_id, origin_worker_id, async)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			evt.ID, evt.Type, evt.WorkerId, string(payload),
			evt.Timestamp, evt.TargetWorkerID, string(recipients), evt.TraceID, evt.RequestId, evt.SpecVersion, evt.DataSchema, evt.DelegatorID, evt.ParentRequestID, evt.OriginWorkerID, async,
		)
		if err != nil {
			return fmt.Errorf("sqlite: append event %s: %w", evt.ID, err)
		}
		if err := insertRecipients(ctx, tx, evt); err != nil {
			return fmt.Errorf("sqlite: append recipients %s: %w", evt.ID, err)
		}
	}
	return tx.Commit()
}

// insertRecipients records the event's recipient workers in the normalized
// table (exact-match query side). The event row may already exist (INSERT OR
// IGNORE above), so the rowid is looked up by the event's id.
func insertRecipients(ctx context.Context, tx *sql.Tx, evt event.Event) error {
	if len(evt.Recipients) == 0 {
		return nil
	}
	var rowid int64
	if err := tx.QueryRowContext(ctx, `SELECT rowid FROM events WHERE id = ?`, evt.ID).Scan(&rowid); err != nil {
		return err
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT OR IGNORE INTO event_recipients (event_rowid, worker_id, timestamp, event_id) VALUES (?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, id := range evt.Recipients {
		if id == "" {
			continue
		}
		if _, err := stmt.ExecContext(ctx, rowid, id, evt.Timestamp, evt.ID); err != nil {
			return err
		}
	}
	return nil
}

const (
	eventSelectColumns = `e.id, e.type, e.worker_id, e.payload, e.timestamp,
		e.target_worker_id, e.recipients, e.trace_id, e.request_id,
		e.specversion, e.dataschema, e.delegator_id, e.parent_request_id, e.origin_worker_id, e.async`
	eventOutputColumns = `id, type, worker_id, payload, timestamp,
		target_worker_id, recipients, trace_id, request_id,
		specversion, dataschema, delegator_id, parent_request_id, origin_worker_id, async`
)

// List implements [event.EventStore]: the events matching the query, ordered by
// (timestamp, id) — ascending by default, descending when opts.Desc is set —
// with AfterID/BeforeID paging on that same pair.
//
// Worker-scoped queries are evaluated per branch (sender, delegator, target,
// recipient, origin) with each branch ordered and limited through its own
// index, then merged. This avoids collecting and sorting every event involving
// a busy worker: the old rowid-IN shape was O(worker's whole history), while
// each branch now stops after Limit rows.
func (s *Store) List(ctx context.Context, workerID string, opts event.QueryOpts) ([]event.Event, error) {
	workerIDs := opts.WorkerIDs
	if len(workerIDs) == 0 && workerID != "*" && workerID != "" {
		workerIDs = []string{workerID}
	}
	order := "ASC"
	if opts.Desc {
		order = "DESC"
	}
	if len(workerIDs) == 0 {
		var args []any
		filter := listFilterSQL(&args, opts)
		query := "SELECT " + eventSelectColumns + " FROM events e WHERE 1=1" + filter +
			" ORDER BY e.timestamp " + order + ", e.id " + order
		if opts.Limit > 0 {
			query += " LIMIT ?"
			args = append(args, opts.Limit)
		}
		return s.query(ctx, query, args...)
	}

	// Which side of the worker's traffic the filter matches. Empty means all.
	sent := len(opts.WorkerRoles) == 0 || slices.Contains(opts.WorkerRoles, event.RoleSent)
	received := len(opts.WorkerRoles) == 0 || slices.Contains(opts.WorkerRoles, event.RoleReceived)
	origin := len(opts.WorkerRoles) == 0 || slices.Contains(opts.WorkerRoles, event.RoleOrigin)

	// SQLite treats LIMIT -1 as unlimited, matching the old no-limit call.
	limit := opts.Limit
	if limit <= 0 {
		limit = -1
	}
	type branch struct {
		query string
		args  []any
	}
	var branches []branch
	addEvents := func(condition string, condArgs ...any) {
		var args []any
		args = append(args, condArgs...)
		filter := listFilterSQL(&args, opts)
		q := "SELECT * FROM (SELECT " + eventSelectColumns + " FROM events e WHERE " +
			condition + " AND 1=1" + filter +
			" ORDER BY e.timestamp " + order + ", e.id " + order + " LIMIT ?)"
		args = append(args, limit)
		branches = append(branches, branch{query: q, args: args})
	}
	addRecipients := func(wid string) {
		args := []any{wid}
		filter := listFilterSQL(&args, opts)
		q := "SELECT * FROM (SELECT " + eventSelectColumns +
			" FROM event_recipients er JOIN events e ON e.rowid = er.event_rowid" +
			" WHERE er.worker_id = ? AND er.timestamp IS NOT NULL AND 1=1" + filter +
			" ORDER BY er.timestamp " + order + ", er.event_id " + order + " LIMIT ?)"
		args = append(args, limit)
		branches = append(branches, branch{query: q, args: args})
	}
	for _, wid := range workerIDs {
		if sent {
			addEvents("e.worker_id = ?", wid)
			addEvents("e.delegator_id = ? AND e.delegator_id != ''", wid)
		}
		if received {
			addEvents("e.target_worker_id = ?", wid)
			addRecipients(wid)
		}
		if origin {
			addEvents("e.origin_worker_id = ? AND e.origin_worker_id != ''", wid)
		}
	}

	var b strings.Builder
	b.WriteString("SELECT " + eventOutputColumns + " FROM (")
	var args []any
	for i, br := range branches {
		if i > 0 {
			b.WriteString(" UNION ")
		}
		b.WriteString(br.query)
		args = append(args, br.args...)
	}
	b.WriteString(") ORDER BY timestamp " + order + ", id " + order)
	if limit > 0 {
		b.WriteString(" LIMIT ?")
		args = append(args, limit)
	}
	return s.query(ctx, b.String(), args...)
}

// listFilterSQL renders the non-worker filters (trace/request/time/type/anchor)
// against events aliased as e, appending their bind args in placeholder order.
// Every worker branch applies the same filters inside its indexed LIMIT query,
// so a later page never comes up short because the newest rows were filtered
// out after limiting.
func listFilterSQL(args *[]any, opts event.QueryOpts) string {
	var b strings.Builder
	if opts.TraceID != "" {
		b.WriteString(" AND e.trace_id = ?")
		*args = append(*args, opts.TraceID)
	}
	if opts.RequestID != "" {
		b.WriteString(" AND e.request_id = ?")
		*args = append(*args, opts.RequestID)
	}
	if opts.Since > 0 {
		b.WriteString(" AND e.timestamp >= ?")
		*args = append(*args, opts.Since)
	}
	if len(opts.Types) > 0 {
		b.WriteString(" AND e.type IN (" + strings.TrimRight(strings.Repeat("?,", len(opts.Types)), ",") + ")")
		for _, t := range opts.Types {
			*args = append(*args, t)
		}
	}
	// Blacklist: exclude exact and prefixed types, unless kept. Rendered as
	// `type IN keep OR NOT (excluded OR preface-matched)` so an explicitly kept
	// exact type (worker.input / worker.abort) survives a covering prefix.
	// The keep placeholders precede the hide ones in the SQL, so their args are
	// appended in that same order.
	if len(opts.ExcludeTypes) > 0 || len(opts.ExcludeTypePrefixes) > 0 {
		expr := ""
		if len(opts.KeepTypes) > 0 {
			expr += "e.type IN (" + strings.TrimRight(strings.Repeat("?,", len(opts.KeepTypes)), ",") + ")"
			for _, t := range opts.KeepTypes {
				*args = append(*args, t)
			}
		}
		var hide []string
		if len(opts.ExcludeTypes) > 0 {
			hide = append(hide, "e.type IN ("+strings.TrimRight(strings.Repeat("?,", len(opts.ExcludeTypes)), ",")+")")
			for _, t := range opts.ExcludeTypes {
				*args = append(*args, t)
			}
		}
		for _, p := range opts.ExcludeTypePrefixes {
			if p == "" {
				continue
			}
			hide = append(hide, "e.type LIKE ?")
			*args = append(*args, p+"%")
		}
		hideExpr := "(" + strings.Join(hide, " OR ") + ")"
		if expr != "" {
			expr += " OR NOT " + hideExpr
		} else {
			expr = "NOT " + hideExpr
		}
		b.WriteString(" AND (" + expr + ")")
	}
	// Order and paginate by (timestamp, id) — a total order on the event id,
	// matching the client's sort. Do NOT page by rowid: events are persisted
	// asynchronously, so rowid (insertion order) does not reliably match
	// creation time, and pages began overlapping (duplicating rows and making
	// the "before" cursor never advance). The row-value comparison lets SQLite
	// turn the anchor into an index range bound instead of sorting the index.
	if opts.AfterID != "" {
		b.WriteString(" AND (e.timestamp, e.id) > (SELECT timestamp, id FROM events WHERE id = ?)")
		*args = append(*args, opts.AfterID)
	}
	if opts.BeforeID != "" {
		b.WriteString(" AND (e.timestamp, e.id) < (SELECT timestamp, id FROM events WHERE id = ?)")
		*args = append(*args, opts.BeforeID)
	}
	return b.String()
}

// Get implements [event.EventStore]: a point lookup by event ID, returning the
// full event (undisturbed by the worker-scoped filtering or pagination of
// List). Returns (event, false) when the id is unknown.
func (s *Store) Get(ctx context.Context, id string) (event.Event, bool, error) {
	rows, err := s.query(ctx, `SELECT id, type, worker_id, payload, timestamp, target_worker_id,
			recipients, trace_id, request_id, specversion, dataschema,
			delegator_id, parent_request_id, origin_worker_id, async
			FROM events WHERE id = ?`, id)
	if err != nil {
		return event.Event{}, false, err
	}
	if len(rows) == 0 {
		return event.Event{}, false, nil
	}
	return rows[0], true, nil
}

func (s *Store) query(ctx context.Context, query string, args ...any) ([]event.Event, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("sqlite: query: %w", err)
	}
	defer rows.Close()

	var result []event.Event
	for rows.Next() {
		var (
			evt                  event.Event
			payloadRaw           string
			recipientsRaw        string
			delRaw               string
			prRaw                string
			originRaw            string
			asyncRaw             int
			traceID, rid, sv, ds sql.NullString
		)
		if err := rows.Scan(&evt.ID, &evt.Type, &evt.WorkerId, &payloadRaw,
			&evt.Timestamp, &evt.TargetWorkerID, &recipientsRaw, &traceID, &rid, &sv, &ds,
			&delRaw, &prRaw, &originRaw, &asyncRaw); err != nil {
			return nil, fmt.Errorf("sqlite: scan: %w", err)
		}
		if payloadRaw != "" {
			json.Unmarshal([]byte(payloadRaw), &evt.Payload)
		}
		if recipientsRaw != "" {
			json.Unmarshal([]byte(recipientsRaw), &evt.Recipients)
		}
		evt.TraceID = traceID.String
		evt.RequestId = rid.String
		evt.SpecVersion = sv.String
		evt.DataSchema = ds.String
		evt.DelegatorID = delRaw
		evt.ParentRequestID = prRaw
		evt.OriginWorkerID = originRaw
		evt.Async = asyncRaw != 0
		// Rows written before the bus moved to milliseconds still hold seconds.
		// Lifting them here — the one place rows come back off disk — keeps the
		// mixing inside the store: everything above this line, and every caller,
		// deals in milliseconds. Filtering and ordering stay on the raw column,
		// which is still chronologically correct across the boundary (a second
		// value is always smaller than a millisecond one, and the old rows are
		// the older ones).
		evt.Timestamp = event.NormalizeTimestamp(evt.Timestamp)
		result = append(result, evt)
	}
	return result, rows.Err()
}
