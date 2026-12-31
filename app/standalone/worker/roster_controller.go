package worker

import (
	"context"
	"encoding/json"
	"log"
	"sort"
	"sync"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
	"github.com/niq-run/niq/core/runtime/eventbus"
	"github.com/niq-run/niq/core/workers/reason"
)

// RosterManifestReader is the declaration/runtime slice the roster merges.
type RosterManifestReader interface {
	List(archived bool) []coreworker.WorkerInfo
}

// RosterActivityReader reads the persisted last-active stamp for ordering.
type RosterActivityReader interface {
	LastActive(id string) (time.Time, bool, error)
}

// RosterRequester is the bus request surface used to lazily ask a worker for
// its activity facts when the transient cache has no entry yet.
type RosterRequester interface {
	ID() string
	Request(ctx context.Context, target string, evt event.Event) (event.Event, error)
}

// RosterEngine is the runtime presence + event-hook surface the roster needs.
type RosterEngine interface {
	OnlineWorkers() []string
	OnEvent(func(event.Event))
}

// RosterConfig wires the standalone worker roster controller.
type RosterConfig struct {
	Engine    RosterEngine
	Registry  eventbus.IdentityTable
	Manifests RosterManifestReader
	Logf      func(string, ...any)
}

// WorkerRosterController is the standalone management-plane worker list read
// model. It merges identity, declaration, live presence, last-active stamps,
// and generic activity JSON maintained from transient worker events.
type WorkerRosterController struct {
	engine    RosterEngine
	registry  eventbus.IdentityTable
	manifests RosterManifestReader
	logf      func(string, ...any)

	mu            sync.RWMutex
	activity      RosterActivityReader
	requester     RosterRequester
	activityCache map[string]json.RawMessage
}

var _ coreworker.WorkerRosterController = (*WorkerRosterController)(nil)

// NewWorkerRosterController creates the shared roster read model and subscribes
// it to the engine's routed-event stream (activity broadcasts / worker.gone).
func NewWorkerRosterController(cfg RosterConfig) *WorkerRosterController {
	logf := cfg.Logf
	if logf == nil {
		logf = log.Printf
	}
	c := &WorkerRosterController{
		engine:        cfg.Engine,
		registry:      cfg.Registry,
		manifests:     cfg.Manifests,
		logf:          logf,
		activityCache: make(map[string]json.RawMessage),
	}
	if cfg.Engine != nil {
		cfg.Engine.OnEvent(c.observeEvent)
	}
	return c
}

// SetActivity installs the last-active reader used for ordering. Safe to call
// after construction; the assembly wires the state store there.
func (c *WorkerRosterController) SetActivity(a RosterActivityReader) {
	c.mu.Lock()
	c.activity = a
	c.mu.Unlock()
}

// SetRequester installs the bus handle used for lazy activity queries.
func (c *WorkerRosterController) SetRequester(r RosterRequester) {
	c.mu.Lock()
	c.requester = r
	c.mu.Unlock()
}

// observeEvent feeds the transient activity cache from the engine's routed
// event stream. It only updates in-memory facts and never blocks the bus.
func (c *WorkerRosterController) observeEvent(evt event.Event) {
	switch evt.Type {
	case reason.TypeWorkerActivityChanged:
		if evt.WorkerId == "" {
			return
		}
		raw, err := json.Marshal(evt.Payload)
		if err != nil {
			return
		}
		c.storeActivity(evt.WorkerId, raw)
	case event.TypeWorkerGone:
		if evt.WorkerId != "" {
			c.dropActivity(evt.WorkerId)
		}
	}
}

func (c *WorkerRosterController) storeActivity(id string, raw json.RawMessage) {
	copyRaw := append(json.RawMessage(nil), raw...)
	c.mu.Lock()
	c.activityCache[id] = copyRaw
	c.mu.Unlock()
}

func (c *WorkerRosterController) dropActivity(id string) {
	c.mu.Lock()
	delete(c.activityCache, id)
	c.mu.Unlock()
}

func (c *WorkerRosterController) cachedActivity(id string) (json.RawMessage, bool) {
	c.mu.RLock()
	raw, ok := c.activityCache[id]
	c.mu.RUnlock()
	if !ok {
		return nil, false
	}
	return append(json.RawMessage(nil), raw...), true
}

func (c *WorkerRosterController) currentActivityReader() RosterActivityReader {
	c.mu.RLock()
	a := c.activity
	c.mu.RUnlock()
	return a
}

func (c *WorkerRosterController) currentRequester() RosterRequester {
	c.mu.RLock()
	r := c.requester
	c.mu.RUnlock()
	return r
}

// List composes the management-plane roster for one query. Facts are read from
// their owning authorities on each call; only transient activity facts are
// cached, with lazy worker.activity.status reconciliation for online reason
// workers missing from the cache.
func (c *WorkerRosterController) List(ctx context.Context, query coreworker.WorkerRosterQuery) ([]coreworker.WorkerRosterEntry, error) {
	online := map[string]bool{}
	if c.engine != nil {
		for _, id := range c.engine.OnlineWorkers() {
			online[id] = true
		}
	}

	catalog := map[string]coreworker.WorkerInfo{}
	var infos []coreworker.WorkerInfo
	if c.manifests != nil {
		infos = c.manifests.List(query.Archived)
		for _, info := range infos {
			catalog[info.ID] = info
		}
	}

	applyCatalog := func(e *coreworker.WorkerRosterEntry) {
		info, ok := catalog[e.ID]
		if !ok {
			return
		}
		e.Label, e.Tags, e.Description = info.Label, info.Tags, info.Description
		e.Builtin, e.Protected = info.Builtin, info.Protected
		if e.Params == nil {
			e.Params = info.Params
		}
		e.Placement = info.Placement
		e.State = info.State
		e.Archived = info.Archived
		if e.Type == "" {
			e.Type = info.Type
		}
	}

	var entries []coreworker.WorkerRosterEntry
	seen := map[string]bool{}
	if c.registry != nil {
		for _, idt := range c.registry.List() {
			e := coreworker.WorkerRosterEntry{
				ID:             idt.WorkerID,
				Type:           idt.Type,
				PublishAllow:   idt.PublishAllow,
				SubscribeAllow: idt.SubscribeAllow,
				Online:         online[idt.WorkerID],
			}
			applyCatalog(&e)
			seen[idt.WorkerID] = true
			entries = append(entries, e)
		}
	}
	for _, info := range infos {
		if seen[info.ID] {
			continue
		}
		e := coreworker.WorkerRosterEntry{ID: info.ID, Type: info.Type, Online: online[info.ID]}
		applyCatalog(&e)
		entries = append(entries, e)
	}

	active := make(map[string]time.Time, len(entries))
	if reader := c.currentActivityReader(); reader != nil {
		for i := range entries {
			at, ok, err := reader.LastActive(entries[i].ID)
			if err != nil {
				c.logf("[worker roster] %s: read activity: %v", entries[i].ID, err)
				continue
			}
			if !ok {
				continue
			}
			at = at.UTC()
			entries[i].LastActiveAt = &at
			active[entries[i].ID] = at
		}
	}

	c.fillActivity(ctx, entries, online)

	sort.Slice(entries, func(i, j int) bool {
		a, aOK := active[entries[i].ID]
		b, bOK := active[entries[j].ID]
		switch {
		case aOK != bOK:
			return aOK
		case aOK && !a.Equal(b):
			return a.After(b)
		}
		return entries[i].ID < entries[j].ID
	})
	return entries, nil
}

// fillActivity attaches cached activity JSON to online workers and lazily asks
// online reason workers that have no cached facts yet. The query is bounded and
// best-effort: a failure leaves the entry without activity for this listing.
func (c *WorkerRosterController) fillActivity(ctx context.Context, entries []coreworker.WorkerRosterEntry, online map[string]bool) {
	var missing []string
	for i := range entries {
		e := &entries[i]
		if !online[e.ID] || e.Type != "reason" {
			continue
		}
		if _, ok := c.cachedActivity(e.ID); !ok {
			missing = append(missing, e.ID)
		}
	}
	if len(missing) > 0 {
		if req := c.currentRequester(); req != nil {
			qctx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
			defer cancel()
			var wg sync.WaitGroup
			for _, id := range missing {
				wg.Add(1)
				go func(id string) {
					defer wg.Done()
					evt := event.New(reason.TypeWorkerActivityStatus, req.ID(), nil)
					evt.Transient = true
					reply, err := req.Request(qctx, id, evt)
					if err != nil || reply.Type != event.TypeRequestCompleted {
						return
					}
					raw := []byte(event.ReplyText(reply.Payload))
					if !json.Valid(raw) {
						return
					}
					c.storeActivity(id, raw)
				}(id)
			}
			wg.Wait()
		}
	}
	for i := range entries {
		e := &entries[i]
		if !online[e.ID] {
			continue
		}
		if raw, ok := c.cachedActivity(e.ID); ok {
			e.Activity = raw
		}
	}
}
