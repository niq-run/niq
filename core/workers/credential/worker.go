// Package credential implements the built-in credential worker: an on-demand
// OAuth/credential acquisition broker on the bus.
//
// It owns no credential definitions of its own. The shared secret store is the
// source of truth and can be written manually (UI/API) or by this worker:
//
//   - kind=token: a fixed token prompt flow. The worker returns a pending flow;
//     the user submits the token through the WebUI secret-management modal,
//     which writes the secret directly (never through bus events). The worker
//     validates the resulting secret reference and returns it.
//   - kind=oauth: a generic OAuth flow without URL callbacks (RFC 8628 device
//     authorization grant, or client credentials). Completed tokens are written
//     to the secret store as a structured kind=oauth bundle and the worker
//     returns the secret reference (vault://NAME).
//
// Secret material never travels on the bus: requests carry references and
// metadata, responses carry status + secret_ref; the device_code and token
// contents remain inside this worker / the store.
package credential

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/kit/baseworker"
	"github.com/niq-run/niq/core/kit/secret"
)

// Event types served by the credential worker.
const (
	EvtEnsure         event.EventType = "credential.ensure"
	EvtStatus         event.EventType = "credential.status"
	EvtRefresh        event.EventType = "credential.refresh"
	EvtCancel         event.EventType = "credential.cancel"
	EvtPromptsList    event.EventType = "credential.prompts.list"
	EvtPromptComplete event.EventType = "credential.prompt.complete"
)

const (
	flowPending   = "pending"
	flowCompleted = "completed"
	flowFailed    = "failed"
	flowCancelled = "cancelled"
)

// Config describes the credential worker.
type Config struct {
	ID           string
	Bus          corebus.WorkerSideChannel
	Secrets      secret.Store
	Resolve      func(string) string
	UserWorkerID string
	HTTPClient   *http.Client
}

type oauthConfig struct {
	Name                        string
	Provider                    string
	Label                       string
	Resource                    string
	Issuer                      string
	DeviceAuthorizationEndpoint string
	TokenEndpoint               string
	ClientID                    string
	ClientSecret                string
	TokenEndpointAuthMethod     string
	Grant                       string
	Scope                       string
}

type flow struct {
	ID                      string
	Kind                    string // token | oauth
	Name                    string // target secret name
	Label                   string
	Provider                string
	Resource                string
	Issuer                  string
	Reason                  string
	Message                 string
	Status                  string
	SecretRef               string
	Error                   string
	CreatedAt               time.Time
	VerificationURI         string
	VerificationURIComplete string
	UserCode                string
	ExpiresAt               time.Time
	Interval                time.Duration
	DeviceCode              string // NEVER exposed / marshaled to the bus
	OAuth                   *oauthConfig
	cancel                  context.CancelFunc
}

// Worker is the credential broker.
type Worker struct {
	baseworker.BaseWorker
	cfg Config

	mu           sync.Mutex
	flows        map[string]*flow
	refreshLocks map[string]*sync.Mutex

	started bool
	runCtx  context.Context
	cancel  context.CancelFunc
}

// New creates the credential worker.
func New(cfg Config) *Worker {
	id := cfg.ID
	if id == "" {
		id = "credential"
	}
	if cfg.UserWorkerID == "" {
		cfg.UserWorkerID = "user"
	}
	if cfg.Resolve == nil {
		cfg.Resolve = func(v string) string { return v }
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: 30 * time.Second}
	}
	w := &Worker{
		BaseWorker:   baseworker.NewBaseWorker(id, cfg.Bus),
		cfg:          cfg,
		flows:        make(map[string]*flow),
		refreshLocks: make(map[string]*sync.Mutex),
	}
	w.SetPresence(baseworker.Presence{
		Type:        "credential",
		Description: "Credential broker: completes generic OAuth/token acquisition flows and stores structured secrets.",
	})
	w.registerExtensions()
	return w
}

func (w *Worker) registerExtensions() {
	obj := func(props map[string]any) map[string]any {
		return map[string]any{"type": "object", "properties": props}
	}
	w.serve(baseworker.Extension{
		Event: EvtEnsure,
		Response: baseworker.ObjectSchema(map[string]any{
			"status":                    map[string]any{"type": "string", "enum": []string{flowPending, "ready"}},
			"kind":                      map[string]any{"type": "string"},
			"secret_ref":                map[string]any{"type": "string"},
			"flow_id":                   map[string]any{"type": "string"},
			"name":                      map[string]any{"type": "string"},
			"verification_uri":          map[string]any{"type": "string"},
			"verification_uri_complete": map[string]any{"type": "string"},
			"user_code":                 map[string]any{"type": "string"},
		}),
		Description: "Ensure a credential exists: returns ready + secret_ref when a usable secret is in the store, or pending + flow info when a token prompt / OAuth device authorization is needed. Supports kind=token and kind=oauth. Never returns secret material.",
		Parameters: obj(map[string]any{
			"kind":                          map[string]any{"type": "string", "enum": []string{"token", "oauth"}},
			"name":                          map[string]any{"type": "string", "description": "secret name / index; defaults for oauth to oauth/<provider-or-host>"},
			"label":                         map[string]any{"type": "string"},
			"provider":                      map[string]any{"type": "string"},
			"resource":                      map[string]any{"type": "string"},
			"issuer":                        map[string]any{"type": "string"},
			"reason":                        map[string]any{"type": "string"},
			"message":                       map[string]any{"type": "string"},
			"scopes":                        map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"scope":                         map[string]any{"type": "string"},
			"grant":                         map[string]any{"type": "string", "enum": []string{"device", "client_credentials"}},
			"device_authorization_endpoint": map[string]any{"type": "string"},
			"token_endpoint":                map[string]any{"type": "string"},
			"client_id":                     map[string]any{"type": "string"},
			"client_secret_ref":             map[string]any{"type": "string", "description": "credential reference resolved locally (never the literal secret)"},
			"token_endpoint_auth_method":    map[string]any{"type": "string"},
			"force_refresh":                 map[string]any{"type": "boolean"},
		}),
	}, w.handleEnsure)
	w.serve(baseworker.Extension{
		Event:       EvtStatus,
		Response:    baseworker.ObjectSchema(map[string]any{"flow_id": map[string]any{"type": "string"}, "status": map[string]any{"type": "string"}, "secret_ref": map[string]any{"type": "string"}, "error": map[string]any{"type": "string"}}),
		Description: "Query one credential flow by flow_id (status, secret_ref when ready, error when failed).",
		Parameters:  obj(map[string]any{"flow_id": map[string]any{"type": "string"}}),
	}, w.handleStatus)
	w.serve(baseworker.Extension{
		Event:       EvtRefresh,
		Response:    baseworker.ObjectSchema(map[string]any{"status": map[string]any{"type": "string"}, "secret_ref": map[string]any{"type": "string"}}),
		Description: "Refresh a kind=oauth secret using its stored refresh_token and update the secret in place. Returns ready + secret_ref.",
		Parameters:  obj(map[string]any{"secret_ref": map[string]any{"type": "string"}}),
	}, w.handleRefresh)
	w.serve(baseworker.Extension{
		Event:       EvtCancel,
		Response:    baseworker.ObjectSchema(map[string]any{"flow_id": map[string]any{"type": "string"}, "status": map[string]any{"type": "string"}}),
		Description: "Cancel a pending credential flow.",
		Parameters:  obj(map[string]any{"flow_id": map[string]any{"type": "string"}}),
	}, w.handleCancel)
	w.serve(baseworker.Extension{
		Event:       EvtPromptsList,
		Response:    baseworker.ObjectSchema(map[string]any{"prompts": map[string]any{"type": "array", "items": map[string]any{"type": "object"}}}),
		Description: "List pending user-facing credential prompts (token entry prompts and OAuth device authorization prompts). Contains only safe display metadata, never secrets.",
		Parameters:  obj(map[string]any{}),
	}, w.handlePromptsList)
	w.serve(baseworker.Extension{
		Event:       EvtPromptComplete,
		Response:    baseworker.ObjectSchema(map[string]any{"flow_id": map[string]any{"type": "string"}, "status": map[string]any{"type": "string"}, "secret_ref": map[string]any{"type": "string"}}),
		Description: "Complete a token prompt after the WebUI/API wrote the secret directly into the secret store. Payload carries flow_id, status=saved|cancelled and secret_ref — never the secret value.",
		Parameters: obj(map[string]any{
			"flow_id":    map[string]any{"type": "string"},
			"status":     map[string]any{"type": "string", "enum": []string{"saved", "cancelled"}},
			"secret_ref": map[string]any{"type": "string"},
		}),
	}, w.handlePromptComplete)
}

func (w *Worker) serve(ext baseworker.Extension, h func(context.Context, event.Event)) {
	w.Register(ext, func(evt event.Event) {
		ctx := w.ctx()
		go h(ctx, evt)
	})
}

func (w *Worker) ctx() context.Context {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.runCtx != nil {
		return w.runCtx
	}
	return context.Background()
}

// Start begins serving on the bus.
func (w *Worker) Start(ctx context.Context) error {
	w.mu.Lock()
	if w.started {
		w.mu.Unlock()
		return fmt.Errorf("credential: already started")
	}
	runCtx, cancel := context.WithCancel(ctx)
	w.runCtx = runCtx
	w.cancel = cancel
	w.started = true
	w.mu.Unlock()
	busCh, _ := w.Channel.Receive(runCtx)
	go w.watch(runCtx, busCh)
	w.AnnounceReady()
	return nil
}

// Stop stops serving and cancels every pending flow.
func (w *Worker) Stop() error {
	w.mu.Lock()
	if !w.started {
		w.mu.Unlock()
		return nil
	}
	cancel := w.cancel
	var flowCancels []context.CancelFunc
	for _, f := range w.flows {
		if f.statusPending() && f.cancel != nil {
			flowCancels = append(flowCancels, f.cancel)
		}
	}
	w.runCtx = nil
	w.cancel = nil
	w.started = false
	w.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	for _, c := range flowCancels {
		c()
	}
	return nil
}

// Snapshot/Restore: pending flows are ephemeral (a restart loses them and the
// user retries); no secret material is ever persisted here.
func (w *Worker) Snapshot() ([]byte, error) { return nil, nil }
func (w *Worker) Restore([]byte) error      { return nil }

func (f *flow) statusPending() bool { return f != nil && f.Status == flowPending }

func (w *Worker) watch(ctx context.Context, busCh <-chan event.Event) {
	w.ServeEvents(ctx, busCh, func(_ context.Context, evt event.Event) {
		if !w.DispatchExtension(evt) {
			log.Printf("[credential %s] no extension for event %s", w.ID(), evt.Type)
		}
	})
}

func (w *Worker) replyError(evt event.Event, err error) {
	w.ReplyFailed(evt.WorkerId, evt.RequestId, err.Error(), evt.TraceID)
}

func (w *Worker) replyOK(evt event.Event, result map[string]any) {
	w.ReplyCompleted(evt.WorkerId, evt.RequestId, result, evt.TraceID)
}

// ── handlers ──

func (w *Worker) handleEnsure(ctx context.Context, evt event.Event) {
	args := evt.Payload
	if args == nil {
		args = map[string]any{}
	}
	kind, _ := args["kind"].(string)
	kind = strings.TrimSpace(kind)
	if kind != string(secret.KindToken) && kind != string(secret.KindOAuth) {
		w.replyError(evt, fmt.Errorf("credential.ensure: kind must be token or oauth"))
		return
	}
	name, _ := args["name"].(string)
	name = strings.TrimSpace(name)
	if name == "" {
		if kind == string(secret.KindToken) {
			w.replyError(evt, fmt.Errorf("credential.ensure: name is required for kind=token"))
			return
		}
		name = deriveOAuthName(args)
	}
	force, _ := args["force_refresh"].(bool)

	switch kind {
	case string(secret.KindToken):
		result, err := w.ensureToken(ctx, name, args, force)
		if err != nil {
			w.replyError(evt, err)
			return
		}
		w.replyOK(evt, result)
	case string(secret.KindOAuth):
		result, err := w.ensureOAuth(ctx, name, args, force)
		if err != nil {
			w.replyError(evt, err)
			return
		}
		w.replyOK(evt, result)
	}
}

func (w *Worker) ensureToken(_ context.Context, name string, args map[string]any, force bool) (map[string]any, error) {
	if w.cfg.Secrets == nil {
		return nil, fmt.Errorf("credential.ensure: no secret store configured")
	}
	entry, err := w.cfg.Secrets.GetEntry(name)
	if err == nil && entry != nil {
		if entry.Kind != secret.KindToken {
			return nil, fmt.Errorf("credential.ensure: secret %q already exists with kind=%s", name, entry.Kind)
		}
		if !force {
			if _, ok := secret.TokenValue(entry); ok {
				return readyResult(string(secret.KindToken), name), nil
			}
		}
	} else if err != nil && !isNotFound(err) {
		return nil, err
	}

	if f := w.pendingFlow(string(secret.KindToken), name); f != nil {
		return pendingFlowResult(f), nil
	}
	// A completed prompt may have resolved to an existing token secret under a
	// different name (user picked an existing credential); reuse that reference
	// for this target name without duplicating the secret. A forced prompt skips
	// this fallback and asks for a fresh value.
	if !force {
		if ref := w.completedTokenFlowRef(name); ref != "" {
			if entry, err := w.cfg.Secrets.GetEntry(secret.NameFromRef(ref)); err == nil {
				if _, ok := secret.TokenValue(entry); ok {
					return map[string]any{
						"status": "ready", "kind": string(secret.KindToken),
						"name": name, "secret_ref": ref,
					}, nil
				}
			}
		}
	}
	f := &flow{
		ID:        newFlowID(),
		Kind:      string(secret.KindToken),
		Name:      name,
		Label:     str(args["label"]),
		Provider:  str(args["provider"]),
		Resource:  str(args["resource"]),
		Reason:    firstNonEmpty(str(args["reason"]), str(args["message"])),
		Status:    flowPending,
		CreatedAt: time.Now(),
	}
	if f.Label == "" {
		f.Label = firstNonEmpty(f.Provider, name)
	}
	w.addFlow(f)
	return pendingFlowResult(f), nil
}

func (w *Worker) handleStatus(_ context.Context, evt event.Event) {
	id := str(evt.Payload["flow_id"])
	if id == "" {
		w.replyError(evt, fmt.Errorf("credential.status: flow_id is required"))
		return
	}
	f := w.getFlow(id)
	if f == nil {
		w.replyError(evt, fmt.Errorf("credential.status: unknown flow %q", id))
		return
	}
	w.replyOK(evt, w.flowResult(f))
}

func (w *Worker) handleRefresh(ctx context.Context, evt event.Event) {
	name := secret.NameFromRef(str(evt.Payload["secret_ref"]))
	if name == "" {
		name = str(evt.Payload["name"])
	}
	if name == "" {
		w.replyError(evt, fmt.Errorf("credential.refresh: secret_ref is required"))
		return
	}
	if _, err := w.refreshOAuth(ctx, name, true); err != nil {
		w.replyError(evt, err)
		return
	}
	w.replyOK(evt, readyResult(string(secret.KindOAuth), name))
}

func (w *Worker) handleCancel(_ context.Context, evt event.Event) {
	id := str(evt.Payload["flow_id"])
	if id == "" {
		w.replyError(evt, fmt.Errorf("credential.cancel: flow_id is required"))
		return
	}
	f := w.cancelFlow(id)
	if f == nil {
		w.replyError(evt, fmt.Errorf("credential.cancel: unknown flow %q", id))
		return
	}
	w.replyOK(evt, map[string]any{"flow_id": id, "status": f.Status})
}

func (w *Worker) handlePromptsList(_ context.Context, evt event.Event) {
	w.mu.Lock()
	flows := make([]*flow, 0, len(w.flows))
	for _, f := range w.flows {
		if f.Status == flowPending {
			flows = append(flows, f)
		}
	}
	sort.Slice(flows, func(i, j int) bool { return flows[i].CreatedAt.Before(flows[j].CreatedAt) })
	prompts := make([]any, 0, len(flows))
	for _, f := range flows {
		prompts = append(prompts, promptView(f))
	}
	w.mu.Unlock()
	w.replyOK(evt, map[string]any{"prompts": prompts})
}

func (w *Worker) handlePromptComplete(_ context.Context, evt event.Event) {
	id := str(evt.Payload["flow_id"])
	status := str(evt.Payload["status"])
	if id == "" {
		w.replyError(evt, fmt.Errorf("credential.prompt.complete: flow_id is required"))
		return
	}
	f := w.getFlow(id)
	if f == nil {
		w.replyError(evt, fmt.Errorf("credential.prompt.complete: unknown flow %q", id))
		return
	}
	if f.Status != flowPending {
		w.replyError(evt, fmt.Errorf("credential.prompt.complete: flow %s is %s", id, f.Status))
		return
	}
	switch status {
	case "cancelled":
		if done := w.cancelFlow(id); done == nil {
			w.replyError(evt, fmt.Errorf("credential.prompt.complete: unknown flow %q", id))
			return
		}
		w.replyOK(evt, map[string]any{"flow_id": id, "status": flowCancelled})
		return
	case "saved":
		if f.Kind != string(secret.KindToken) {
			w.replyError(evt, fmt.Errorf("credential.prompt.complete: flow %s does not take a pasted secret", id))
			return
		}
		ref := str(evt.Payload["secret_ref"])
		name := secret.NameFromRef(ref)
		if name == "" {
			w.replyError(evt, fmt.Errorf("credential.prompt.complete: secret_ref is required"))
			return
		}
		if w.cfg.Secrets == nil {
			w.replyError(evt, fmt.Errorf("credential.prompt.complete: no secret store configured"))
			return
		}
		entry, err := w.cfg.Secrets.GetEntry(name)
		if err != nil {
			w.replyError(evt, fmt.Errorf("credential.prompt.complete: secret %q not readable: %w", name, err))
			return
		}
		if _, ok := secret.TokenValue(entry); !ok {
			w.replyError(evt, fmt.Errorf("credential.prompt.complete: secret %q is not a non-empty token", name))
			return
		}
		w.mu.Lock()
		if cur := w.flows[id]; cur == f && f.Status == flowPending {
			f.SecretRef = secret.Ref(name)
			f.Status = flowCompleted
			f.Error = ""
		} else {
			f = nil
		}
		w.mu.Unlock()
		if f == nil {
			w.replyError(evt, fmt.Errorf("credential.prompt.complete: flow %s changed concurrently", id))
			return
		}
		w.replyOK(evt, map[string]any{"flow_id": id, "status": flowCompleted, "secret_ref": f.SecretRef})
		return
	default:
		w.replyError(evt, fmt.Errorf("credential.prompt.complete: status must be saved or cancelled"))
	}
}

// ── flow helpers ──

func newFlowID() string { return "flow_" + uuid.NewString() }

func (w *Worker) addFlow(f *flow) *flow {
	w.mu.Lock()
	w.flows[f.ID] = f
	// Keep the in-memory flow table bounded: drop the oldest non-pending flow.
	if len(w.flows) > 256 {
		var oldest *flow
		for _, x := range w.flows {
			if x.Status == flowPending {
				continue
			}
			if oldest == nil || x.CreatedAt.Before(oldest.CreatedAt) {
				oldest = x
			}
		}
		if oldest != nil {
			delete(w.flows, oldest.ID)
		}
	}
	w.mu.Unlock()
	return f
}

func (w *Worker) getFlow(id string) *flow {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.flows[id]
}

func (w *Worker) pendingFlow(kind, name string) *flow {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, f := range w.flows {
		if f.Status == flowPending && f.Kind == kind && f.Name == name {
			return f
		}
	}
	return nil
}

func (w *Worker) completedTokenFlowRef(name string) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var best *flow
	for _, f := range w.flows {
		if f.Kind != string(secret.KindToken) || f.Name != name || f.Status != flowCompleted || f.SecretRef == "" {
			continue
		}
		if best == nil || f.CreatedAt.After(best.CreatedAt) {
			best = f
		}
	}
	if best == nil {
		return ""
	}
	return best.SecretRef
}

func (w *Worker) cancelFlow(id string) *flow {
	w.mu.Lock()
	f := w.flows[id]
	if f == nil {
		w.mu.Unlock()
		return nil
	}
	changed := f.Status == flowPending
	if changed {
		f.Status = flowCancelled
	}
	cancel := f.cancel
	w.mu.Unlock()
	if changed && cancel != nil {
		cancel()
	}
	return f
}

func (w *Worker) markFlowDone(id string, status, secretRef, errMsg string) {
	w.mu.Lock()
	f := w.flows[id]
	if f != nil && f.Status == flowPending {
		f.Status = status
		f.SecretRef = secretRef
		f.Error = errMsg
		f.cancel = nil
	}
	w.mu.Unlock()
}

func readyResult(kind, name string) map[string]any {
	return map[string]any{
		"status":     "ready",
		"kind":       kind,
		"name":       name,
		"secret_ref": secret.Ref(name),
	}
}

func pendingFlowResult(f *flow) map[string]any {
	w := map[string]any{
		"status":   flowPending,
		"kind":     f.Kind,
		"flow_id":  f.ID,
		"name":     f.Name,
		"label":    f.Label,
		"provider": f.Provider,
	}
	if f.Resource != "" {
		w["resource"] = f.Resource
	}
	if f.Issuer != "" {
		w["issuer"] = f.Issuer
	}
	if f.Reason != "" {
		w["reason"] = f.Reason
	}
	if f.Message != "" {
		w["message"] = f.Message
	}
	if f.Kind == string(secret.KindOAuth) {
		w["verification_uri"] = f.VerificationURI
		if f.VerificationURIComplete != "" {
			w["verification_uri_complete"] = f.VerificationURIComplete
		}
		w["user_code"] = f.UserCode
		if !f.ExpiresAt.IsZero() {
			w["expires_at"] = f.ExpiresAt.UTC().Format(time.RFC3339)
			w["expires_in"] = int(time.Until(f.ExpiresAt).Seconds())
		}
	}
	return w
}

func (w *Worker) flowResult(f *flow) map[string]any {
	res := pendingFlowResult(f)
	res["status"] = f.Status
	if f.SecretRef != "" {
		res["secret_ref"] = f.SecretRef
	}
	if f.Error != "" {
		res["error"] = f.Error
	}
	return res
}

// promptView is the safe UI projection: no device_code, tokens, or secrets.
func promptView(f *flow) map[string]any {
	v := map[string]any{
		"kind":     f.Kind,
		"flow_id":  f.ID,
		"name":     f.Name,
		"label":    f.Label,
		"provider": f.Provider,
		"status":   f.Status,
	}
	for k, val := range map[string]string{
		"resource": f.Resource, "issuer": f.Issuer, "reason": f.Reason, "message": f.Message,
		"verification_uri": f.VerificationURI, "verification_uri_complete": f.VerificationURIComplete,
		"user_code": f.UserCode,
	} {
		if val != "" {
			v[k] = val
		}
	}
	if !f.ExpiresAt.IsZero() {
		v["expires_at"] = f.ExpiresAt.UTC().Format(time.RFC3339)
	}
	return v
}

var nameSlugRE = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func deriveOAuthName(args map[string]any) string {
	provider := str(args["provider"])
	if provider == "" {
		if resource := str(args["resource"]); resource != "" {
			if u, err := url.Parse(resource); err == nil && u.Hostname() != "" {
				provider = u.Hostname()
			}
		}
	}
	if provider == "" {
		provider = "default"
	}
	slug := strings.Trim(nameSlugRE.ReplaceAllString(provider, "_"), "_")
	if slug == "" {
		slug = "default"
	}
	return "oauth/" + slug
}

func str(v any) string {
	s, _ := v.(string)
	return strings.TrimSpace(s)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
