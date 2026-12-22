package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/kit/baseworker"
)

// MCP Events worker surface. Every subscription belongs to one remote server
// and one subscriber worker; poll results are delivered DIRECTED to that
// subscriber as an `mcp.event` notification (never broadcast). Subscriptions
// are runtime state (cursor/dedupe in memory; worker restart starts over).
const (
	EvtEventList          event.EventType = "mcp.event.list"
	EvtEventSubscribe     event.EventType = "mcp.event.subscribe"
	EvtEventUnsubscribe   event.EventType = "mcp.event.unsubscribe"
	EvtEventSubscriptions event.EventType = "mcp.event.subscriptions"
	EvtMcpEvent           event.EventType = "mcp.event"
)

const (
	eventPollFloorMs   = 1000
	eventPollDefaultMs = 30000
	eventSeenLimit     = 1024
)

type eventSubscription struct {
	ID            string
	Server        string
	Event         string
	Arguments     map[string]any
	SubscriberID  string
	InputSchema   any
	PayloadSchema any
	Delivery      []string
	Cursor        *string
	MaxAgeMs      *int
	MaxEvents     *int

	state      string // polling | error
	truncated  bool
	lastError  string
	lastPollAt time.Time
	seen       map[string]struct{}
	seenOrder  []string

	cancel context.CancelFunc
}

func (w *Worker) registerEventExtensions() {
	obj := func(props map[string]any) map[string]any {
		return map[string]any{"type": "object", "properties": props}
	}
	statusSchema := baseworker.ObjectSchema(map[string]any{
		"subscription_id": map[string]any{"type": "string"},
		"server":          map[string]any{"type": "string"},
		"event":           map[string]any{"type": "string"},
		"subscriber":      map[string]any{"type": "string"},
		"arguments":       map[string]any{"type": "object"},
		"state":           map[string]any{"type": "string"},
		"cursor":          map[string]any{"type": []string{"string", "null"}},
		"truncated":       map[string]any{"type": "boolean"},
		"last_error":      map[string]any{"type": "string"},
		"last_poll_at":    map[string]any{"type": "string"},
	})
	w.serve(baseworker.Extension{
		Event:       EvtEventList,
		Response:    baseworker.ArraySchema(baseworker.ObjectSchema(map[string]any{"name": map[string]any{"type": "string"}, "title": map[string]any{"type": "string"}, "description": map[string]any{"type": "string"}, "delivery": map[string]any{"type": "array", "items": map[string]any{"type": "string"}}, "input_schema": map[string]any{"type": "object"}, "payload_schema": map[string]any{"type": "object"}})),
		Description: "List the event types one remote MCP server offers through the MCP Events extension (provide server). Requires the server to support 2026-07-28 + io.modelcontextprotocol/events.",
		Parameters:  obj(map[string]any{"server": map[string]any{"type": "string", "description": "server name from mcp.server.list"}}),
	}, w.handleEventList)
	w.serve(baseworker.Extension{
		Event:       EvtEventSubscribe,
		Response:    statusSchema,
		Description: "Subscribe to one remote MCP event type using poll delivery. Events are delivered to the CALLING worker as directed mcp.event notifications (not broadcast). Provide server, event, and optional arguments.",
		Parameters: obj(map[string]any{
			"server":     map[string]any{"type": "string"},
			"event":      map[string]any{"type": "string", "description": "event type name from mcp.event.list"},
			"arguments":  map[string]any{"type": "object", "description": "optional subscription arguments matching the event's input schema"},
			"cursor":     map[string]any{"type": "string", "description": "optional starting cursor; omit to start from now"},
			"max_age_ms": map[string]any{"type": "integer", "description": "optional maxAgeMs passed to events/poll"},
			"max_events": map[string]any{"type": "integer", "description": "optional maxEvents passed to events/poll"},
		}),
	}, w.handleEventSubscribe)
	w.serve(baseworker.Extension{
		Event:       EvtEventUnsubscribe,
		Response:    baseworker.ObjectSchema(map[string]any{"subscription_id": map[string]any{"type": "string"}, "cancelled": map[string]any{"type": "boolean"}}),
		Description: "Cancel one of your event subscriptions by subscription_id and stop its poll loop. Only the worker that created the subscription may cancel it.",
		Parameters:  obj(map[string]any{"subscription_id": map[string]any{"type": "string"}}),
	}, w.handleEventUnsubscribe)
	w.serve(baseworker.Extension{
		Event:       EvtEventSubscriptions,
		Response:    baseworker.ArraySchema(statusSchema),
		Description: "List active event subscriptions (subscription_id, server, event, subscriber, state, cursor, truncated, last_error). Optionally filter by server.",
		Parameters:  obj(map[string]any{"server": map[string]any{"type": "string"}}),
	}, w.handleEventSubscriptions)
}

func (w *Worker) handleEventList(ctx context.Context, evt event.Event) {
	tc := baseworker.ParseToolCall(evt)
	if tc.CallID == "" {
		return
	}
	server := argString(tc.Args, "server")
	if server == "" {
		w.reply(tc, "", "event.list requires server")
		return
	}
	cl, ok := w.clientNamed(server)
	if !ok {
		w.reply(tc, "", fmt.Sprintf("unknown server %q", server))
		return
	}
	events, err := cl.ListEvents(ctx)
	if err != nil {
		w.reply(tc, "", err.Error())
		return
	}
	out := make([]map[string]any, 0, len(events))
	for _, ev := range events {
		entry := map[string]any{
			"name":     ev.Name,
			"delivery": ev.Delivery,
		}
		if ev.Title != "" {
			entry["title"] = ev.Title
		}
		if ev.Description != "" {
			entry["description"] = ev.Description
		}
		if ev.InputSchema != nil {
			entry["input_schema"] = ev.InputSchema
		}
		if ev.PayloadSchema != nil {
			entry["payload_schema"] = ev.PayloadSchema
		}
		out = append(out, entry)
	}
	w.reply(tc, out, "")
}

func (w *Worker) handleEventSubscribe(ctx context.Context, evt event.Event) {
	tc := baseworker.ParseToolCall(evt)
	if tc.CallID == "" {
		return
	}
	server := argString(tc.Args, "server")
	eventName := argString(tc.Args, "event")
	if server == "" || eventName == "" {
		w.reply(tc, "", "event.subscribe requires server and event")
		return
	}
	subscriber := tc.CallerID
	if subscriber == "" {
		w.reply(tc, "", "event.subscribe requires a caller worker id")
		return
	}
	cl, ok := w.clientNamed(server)
	if !ok {
		w.reply(tc, "", fmt.Sprintf("unknown server %q", server))
		return
	}
	args, err := optionalObject(tc.Args, "arguments")
	if err != nil {
		w.reply(tc, "", err.Error())
		return
	}
	// events/list both validates server support and gives us the descriptor
	// used for polling (input schema for x-mcp-header extraction + delivery mode).
	types, err := cl.ListEvents(ctx)
	if err != nil {
		w.reply(tc, "", err.Error())
		return
	}
	var desc *EventTypeInfo
	for i := range types {
		if types[i].Name == eventName {
			desc = &types[i]
			break
		}
	}
	if desc == nil {
		w.reply(tc, "", fmt.Sprintf("unknown event %q on server %q", eventName, server))
		return
	}
	if !hasDelivery(desc.Delivery, "poll") {
		w.reply(tc, "", fmt.Sprintf("event %q on server %q does not support poll delivery (delivery: %s)", eventName, server, strings.Join(desc.Delivery, ", ")))
		return
	}

	var cursor *string
	if v := optionalString(tc.Args, "cursor"); v != "" {
		cursor = &v
	}
	var maxAgeMs, maxEvents *int
	if v := optionalInt(tc.Args, "max_age_ms"); v != nil {
		maxAgeMs = v
	}
	if v := optionalInt(tc.Args, "max_events"); v != nil {
		maxEvents = v
	}

	id := eventSubscriptionID(subscriber, server, eventName, args)
	runCtx := w.ctx()
	w.eventMu.Lock()
	if existing, ok := w.eventSub[id]; ok {
		if existing.state != "stopped" {
			status := w.eventSubStatusLocked(existing)
			w.eventMu.Unlock()
			status["already_subscribed"] = true
			w.reply(tc, status, "")
			return
		}
		delete(w.eventSub, id)
	}
	sub := &eventSubscription{
		ID:            id,
		Server:        server,
		Event:         eventName,
		Arguments:     argsOrEmpty(args),
		SubscriberID:  subscriber,
		InputSchema:   desc.InputSchema,
		PayloadSchema: desc.PayloadSchema,
		Delivery:      append([]string(nil), desc.Delivery...),
		Cursor:        cursor,
		MaxAgeMs:      maxAgeMs,
		MaxEvents:     maxEvents,
		state:         "polling",
		seen:          make(map[string]struct{}),
	}
	subCtx, cancel := context.WithCancel(runCtx)
	sub.cancel = cancel
	w.eventSub[id] = sub
	status := w.eventSubStatusLocked(sub)
	w.eventMu.Unlock()

	go w.runEventSubscription(subCtx, sub)
	w.reply(tc, status, "")
}

func (w *Worker) handleEventUnsubscribe(ctx context.Context, evt event.Event) {
	tc := baseworker.ParseToolCall(evt)
	if tc.CallID == "" {
		return
	}
	id := argString(tc.Args, "subscription_id")
	if id == "" {
		w.reply(tc, "", "event.unsubscribe requires subscription_id")
		return
	}
	w.eventMu.Lock()
	sub, ok := w.eventSub[id]
	if !ok {
		w.eventMu.Unlock()
		w.reply(tc, "", fmt.Sprintf("unknown subscription %q", id))
		return
	}
	if sub.SubscriberID != tc.CallerID {
		w.eventMu.Unlock()
		w.reply(tc, "", fmt.Sprintf("only the subscriber (%s) may cancel subscription %s", sub.SubscriberID, id))
		return
	}
	delete(w.eventSub, id)
	sub.state = "stopped"
	cancel := sub.cancel
	w.eventMu.Unlock()
	if cancel != nil {
		cancel()
	}
	w.reply(tc, map[string]any{"subscription_id": id, "cancelled": true}, "")
}

func (w *Worker) handleEventSubscriptions(ctx context.Context, evt event.Event) {
	tc := baseworker.ParseToolCall(evt)
	if tc.CallID == "" {
		return
	}
	server := argString(tc.Args, "server")
	w.eventMu.Lock()
	ids := make([]string, 0, len(w.eventSub))
	for id := range w.eventSub {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]map[string]any, 0, len(ids))
	for _, id := range ids {
		sub := w.eventSub[id]
		if server != "" && sub.Server != server {
			continue
		}
		out = append(out, w.eventSubStatusLocked(sub))
	}
	w.eventMu.Unlock()
	w.reply(tc, out, "")
}

func (w *Worker) eventSubStatusLocked(sub *eventSubscription) map[string]any {
	status := map[string]any{
		"subscription_id": sub.ID,
		"server":          sub.Server,
		"event":           sub.Event,
		"subscriber":      sub.SubscriberID,
		"arguments":       sub.Arguments,
		"state":           sub.state,
		"cursor":          nil,
		"truncated":       sub.truncated,
	}
	if sub.Cursor != nil {
		status["cursor"] = *sub.Cursor
	}
	if sub.lastError != "" {
		status["last_error"] = sub.lastError
	}
	if !sub.lastPollAt.IsZero() {
		status["last_poll_at"] = sub.lastPollAt.UTC().Format(time.RFC3339Nano)
	}
	if sub.MaxAgeMs != nil {
		status["max_age_ms"] = *sub.MaxAgeMs
	}
	if sub.MaxEvents != nil {
		status["max_events"] = *sub.MaxEvents
	}
	return status
}

// runEventSubscription is one poll loop per subscription. It uses the
// server's nextPollMs (clamped to the 1s client floor; default 30s) unless
// hasMore requests immediate draining, and backs off exponentially on errors.
func (w *Worker) runEventSubscription(ctx context.Context, sub *eventSubscription) {
	backoff := time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		cl, ok := w.clientNamed(sub.Server)
		if !ok {
			w.removeEventSub(sub.ID, sub, "server removed")
			return
		}
		w.eventMu.Lock()
		if w.eventSub[sub.ID] != sub {
			w.eventMu.Unlock()
			return
		}
		cursor := cloneStringPtr(sub.Cursor)
		args := cloneAnyMap(sub.Arguments)
		maxAgeMs := cloneIntPtr(sub.MaxAgeMs)
		maxEvents := cloneIntPtr(sub.MaxEvents)
		subscriber := sub.SubscriberID
		inputSchema := sub.InputSchema
		w.eventMu.Unlock()

		res, err := cl.PollEvents(ctx, sub.Event, args, inputSchema, cursor, maxAgeMs, maxEvents)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Printf("[mcp %s] events/poll %s %s: %v", w.ID(), sub.Server, sub.Event, err)
			w.eventMu.Lock()
			if w.eventSub[sub.ID] == sub {
				sub.state = "error"
				sub.lastError = err.Error()
			}
			w.eventMu.Unlock()
			delay := backoff + jitterFor(sub.ID)
			backoff *= 2
			if backoff > 30*time.Second {
				backoff = 30 * time.Second
			}
			if !sleepCtx(ctx, delay) {
				return
			}
			continue
		}
		backoff = time.Second

		var payloads []map[string]any
		w.eventMu.Lock()
		if w.eventSub[sub.ID] != sub {
			w.eventMu.Unlock()
			return
		}
		sub.state = "polling"
		sub.lastError = ""
		sub.lastPollAt = time.Now()
		sub.truncated = res.Truncated
		if res.Cursor != nil {
			c := *res.Cursor
			sub.Cursor = &c
		} else {
			sub.Cursor = nil
		}
		for _, occ := range res.Events {
			if occ.EventID != "" {
				if _, dup := sub.seen[occ.EventID]; dup {
					continue
				}
				sub.seen[occ.EventID] = struct{}{}
				sub.seenOrder = append(sub.seenOrder, occ.EventID)
				if len(sub.seenOrder) > eventSeenLimit {
					delete(sub.seen, sub.seenOrder[0])
					sub.seenOrder = sub.seenOrder[1:]
				}
			}
			name := occ.Name
			if name == "" {
				name = sub.Event
			}
			payload := map[string]any{
				"server":          sub.Server,
				"subscription_id": sub.ID,
				"event_id":        occ.EventID,
				"name":            name,
				"timestamp":       occ.Timestamp,
				"data":            occ.Data,
			}
			if occ.Cursor != nil {
				payload["cursor"] = *occ.Cursor
			} else if res.Cursor != nil {
				payload["cursor"] = *res.Cursor
			}
			if res.Truncated {
				payload["truncated"] = true
			}
			payloads = append(payloads, payload)
		}
		w.eventMu.Unlock()

		for _, payload := range payloads {
			evt := event.New(EvtMcpEvent, w.ID(), payload)
			if err := w.Channel.Send(ctx, evt, subscriber); err != nil {
				if ctx.Err() != nil {
					return
				}
				log.Printf("[mcp %s] deliver mcp.event to %s (subscription %s): %v", w.ID(), subscriber, sub.ID, err)
				w.removeEventSub(sub.ID, sub, "delivery to subscriber failed: "+err.Error())
				return
			}
		}

		if res.HasMore {
			continue
		}
		delayMs := res.NextPollMs
		if delayMs <= 0 {
			delayMs = eventPollDefaultMs
		}
		if delayMs < eventPollFloorMs {
			delayMs = eventPollFloorMs
		}
		if !sleepCtx(ctx, time.Duration(delayMs)*time.Millisecond) {
			return
		}
	}
}

// removeEventSub drops a subscription that can no longer run (subscriber gone,
// server removed/updated, delivery failure) and cancels its poll loop.
func (w *Worker) removeEventSub(id string, sub *eventSubscription, reason string) {
	w.eventMu.Lock()
	if w.eventSub[id] != sub {
		w.eventMu.Unlock()
		return
	}
	delete(w.eventSub, id)
	sub.state = "stopped"
	sub.lastError = reason
	cancel := sub.cancel
	w.eventMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (w *Worker) stopEventSubscriptionsForServer(server, reason string) {
	var cancels []context.CancelFunc
	w.eventMu.Lock()
	for id, sub := range w.eventSub {
		if sub.Server != server {
			continue
		}
		delete(w.eventSub, id)
		sub.state = "stopped"
		sub.lastError = reason
		if sub.cancel != nil {
			cancels = append(cancels, sub.cancel)
		}
	}
	w.eventMu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

func (w *Worker) stopAllEventSubscriptions(reason string) {
	var cancels []context.CancelFunc
	w.eventMu.Lock()
	for id, sub := range w.eventSub {
		delete(w.eventSub, id)
		sub.state = "stopped"
		sub.lastError = reason
		if sub.cancel != nil {
			cancels = append(cancels, sub.cancel)
		}
	}
	w.eventMu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

// onWorkerGone recycles subscriptions whose subscriber left the bus and
// declines pending elicitations whose approver disappeared (the remote call
// does not hang waiting for a verdict that can no longer arrive).
func (w *Worker) onWorkerGone(workerID string) {
	if workerID == "" {
		return
	}
	var cancels []context.CancelFunc
	w.eventMu.Lock()
	for id, sub := range w.eventSub {
		if sub.SubscriberID != workerID {
			continue
		}
		delete(w.eventSub, id)
		sub.state = "stopped"
		sub.lastError = "subscriber " + workerID + " is gone"
		if sub.cancel != nil {
			cancels = append(cancels, sub.cancel)
		}
	}
	w.eventMu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
	w.declinePendingForApprover(workerID)
}

// declinePendingForApprover immediately declines pending elicitations sent to
// an approver that left the bus.
func (w *Worker) declinePendingForApprover(workerID string) {
	w.pendingMu.Lock()
	defer w.pendingMu.Unlock()
	for id, pending := range w.pendingElicitation {
		if pending.Approver != workerID {
			continue
		}
		delete(w.pendingElicitation, id)
		select {
		case pending.decision <- elicitDecision{Approved: false, Action: "decline", Note: "approver gone"}:
		default:
		}
	}
}

func (w *Worker) clientNamed(server string) (*serverClient, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	cl, ok := w.clients[server]
	return cl, ok
}

func eventSubscriptionID(subscriber, server, eventName string, args map[string]any) string {
	payload := map[string]any{
		"subscriber": subscriber,
		"server":     server,
		"event":      eventName,
		"arguments":  argsOrEmpty(args),
	}
	raw, _ := json.Marshal(payload)
	sum := sha256.Sum256(raw)
	return "sub_" + hex.EncodeToString(sum[:8])
}

func hasDelivery(delivery []string, want string) bool {
	for _, d := range delivery {
		if d == want {
			return true
		}
	}
	return false
}

func argsOrEmpty(args map[string]any) map[string]any {
	if args == nil {
		return map[string]any{}
	}
	return args
}

func cloneAnyMap(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func optionalString(args map[string]any, key string) string {
	v, _ := args[key].(string)
	return strings.TrimSpace(v)
}

func optionalObject(args map[string]any, key string) (map[string]any, error) {
	v, ok := args[key]
	if !ok || v == nil {
		return nil, nil
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s must be a JSON object", key)
	}
	return m, nil
}

func optionalInt(args map[string]any, key string) *int {
	switch v := args[key].(type) {
	case float64:
		n := int(v)
		return &n
	case int:
		n := v
		return &n
	case int64:
		n := int(v)
		return &n
	}
	return nil
}

func cloneStringPtr(p *string) *string {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneIntPtr(p *int) *int {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func jitterFor(seed string) time.Duration {
	sum := sha256.Sum256([]byte(seed + time.Now().String()))
	// 0..250ms deterministic-enough jitter from hashed bytes.
	return time.Duration(sum[0]) * time.Millisecond
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
