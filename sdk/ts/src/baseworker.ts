import type {
  Event,
  EventPattern,
  Extension,
  ExtensionHandler,
  ToolCall,
  WorkerSideChannel,
} from "./types/index.js";
import { EventType } from "./types/index.js";
import { createEvent } from "./createEvent.js";
import { FileDurableStore, type DurableStore } from "./durable.js";
import { readStateDir } from "./env.js";
import { readmeText } from "./readme.js";
import { s, toJsonSchema } from "./schema.js";

/**
 * A partial edit to a worker's own declaration (its construction params).
 *
 * MERGE semantics, mirroring the host's `update` tool: only the given keys
 * change, and a `null` value removes that key. A worker repointing one field
 * therefore never has to restate — and risk clobbering — the rest.
 */
export type ConfigPatch = Record<string, unknown>;

/**
 * Thrown by {@link BaseWorker.patchConfig} when the composing layer injected no
 * declaration writer. Callers that can degrade (keep the change in memory for
 * this process) test for it with `instanceof`.
 */
export class ConfigUnavailableError extends Error {
  constructor(id: string) {
    super(`config updates are not available for this worker: ${id}`);
    this.name = "ConfigUnavailableError";
  }
}

/**
 * Thrown by {@link BaseWorker.saveState} when no durable store was configured.
 * A worker that wants persistence to be optional checks
 * {@link BaseWorker.hasDurableStore} first.
 */
export class StateUnavailableError extends Error {
  constructor(id: string) {
    super(`no durable store is configured for this worker: ${id}`);
    this.name = "StateUnavailableError";
  }
}

/**
 * Optional prose for one capability: examples, caveats, a longer explanation
 * than the one-line description. It is rendered as `notes` only when a caller
 * asks for that capability, so the default index stays small. `params` is the
 * request's selector, mirroring Go's CapabilityNoteFunc.
 */
export type CapabilityNoteFunc = (
  params: Record<string, unknown>,
) => string;

/**
 * BaseWorker — the shared base implementation every worker builds on,
 * mirroring Go `pkg/baseworker.BaseWorker`. It holds identity, subscription
 * declarations and the worker-side bus channel; the extension registry (the
 * uniform way to declare what the worker responds to and how); tool-request
 * reply plumbing; the `worker.ready` presence announcement; and the two
 * optional capabilities below — self-config updates and durable state.
 *
 * Registering an extension is safe at any time — before connecting or at
 * runtime from within a handler. Registering the same (event, keyField, key)
 * replaces the previous registration.
 */
export class BaseWorker {
  readonly id: string;
  readonly subscriptions: EventPattern[];
  readonly channel: WorkerSideChannel;

  private readonly regs = new Map<
    string,
    { ext: Extension; handler: ExtensionHandler }
  >();

  /** Optional per-capability prose, rendered by discover's cap mode. */
  private readonly notes = new Map<string, CapabilityNoteFunc>();

  /** Presence: type + description + declared publishes (presence only). */
  private presence: {
    type: string;
    description: string;
    publishes?: Record<string, unknown>[];
  } = { type: "", description: "" };

  /** Writes this worker's declaration. Injected by the composing layer. */
  private configPatcher: ((patch: ConfigPatch) => Promise<void>) | null = null;

  /** Where this worker's own state lives. `null` means "not persisted". */
  private durableStore: DurableStore | null = null;

  constructor(opts: {
    id: string;
    subscriptions?: EventPattern[];
    channel: WorkerSideChannel;
    /**
     * An explicit durable store. Wins over `durableDir` when both are given.
     */
    durable?: DurableStore;
    /**
     * Directory for the DEFAULT durable store (one `state.json` inside it).
     * Wins over the injected `NIQ_STATE_DIR` directory. Omitting both means the
     * worker persists nothing: the SDK does not invent a location on disk.
     */
    durableDir?: string;
  }) {
    this.id = opts.id;
    this.subscriptions = opts.subscriptions ?? [];
    this.channel = opts.channel;
    const dir = opts.durableDir?.trim() || readStateDir();
    this.durableStore =
      opts.durable ?? (dir ? new FileDurableStore(dir) : null);
  }

  // ── Config: the worker asks, the owner writes ──
  //
  // A worker never writes its own declaration. PatchConfig only forwards to a
  // provider installed by whoever COMPOSES the worker, which owns validation,
  // locking, persistence and the "applies on the next start" contract.
  //
  // There is deliberately no default provider. This SDK does not talk to the
  // host worker (or any other worker) on a worker's behalf: a host worker is an
  // ordinary worker that may be absent, and its tool surface is not a stable
  // contract. A worker that needs to change its config reaches whatever owns
  // the declaration itself — and a remote worker's provider is supplied by
  // whoever embeds it, or not at all.

  /**
   * Install the operation that writes this worker's declaration. Called by the
   * composing layer; a worker never invents its own.
   */
  setConfigPatcher(fn: (patch: ConfigPatch) => Promise<void> | void): void {
    this.configPatcher = async (patch) => {
      await fn(patch);
    };
  }

  /**
   * Apply a partial edit to this worker's own declaration.
   *
   * This is an internal capability, not a tool on the bus: a worker that needs
   * to change its own construction params (say, repointing a link) calls it
   * directly. The patch MERGES — only the given keys change, a `null` value
   * clears a key — and it takes effect on the worker's NEXT start, because
   * construction params are build input. Nothing live is touched.
   *
   * Throws {@link ConfigUnavailableError} when no provider was installed; any
   * other error is the provider's.
   */
  async patchConfig(patch: ConfigPatch): Promise<void> {
    if (!this.configPatcher) throw new ConfigUnavailableError(this.id);
    await this.configPatcher(patch);
  }

  // ── State: the worker owns the bytes, the caller owns the location ──
  //
  // The location comes from outside — a `durableDir` option, or the
  // `NIQ_STATE_DIR` directory a host injects. With neither, nothing is
  // persisted: memory-only is the default, not a file under some guessed path.

  /**
   * Replace the durable store (or clear it with `null`). Lets a worker swap the
   * default file store for its own backend — a database row, a remote KV, an
   * in-memory store in tests.
   */
  setDurableStore(store: DurableStore | null): void {
    this.durableStore = store;
  }

  /** Whether state can be persisted at all (a store is configured). */
  hasDurableStore(): boolean {
    return this.durableStore !== null;
  }

  /**
   * Read the last state saved for this worker, parsed as JSON. Returns
   * `undefined` when nothing was ever saved.
   *
   * Throws when a saved value exists but does not parse: a corrupt state file is
   * reported, not silently treated as "no state" — the caller decides whether to
   * reset it.
   */
  async loadState<T = unknown>(): Promise<T | undefined> {
    const raw = await this.durableStore?.load();
    if (raw === undefined || raw === "") return undefined;
    try {
      return JSON.parse(raw) as T;
    } catch (err) {
      throw new Error(`worker ${this.id}: saved state is not valid JSON: ${(err as Error).message}`);
    }
  }

  /**
   * Persist this worker's state. A full replace, not a merge: callers pass the
   * whole snapshot, so a removed field disappears instead of lingering.
   *
   * Throws {@link StateUnavailableError} when no store is configured, so a worker
   * cannot believe it persisted something it did not.
   */
  async saveState(value: unknown): Promise<void> {
    if (!this.durableStore) throw new StateUnavailableError(this.id);
    const serialized = JSON.stringify(value);
    if (serialized === undefined) {
      // undefined / a function / a symbol: nothing to persist, and writing the
      // literal "undefined" would produce a file loadState cannot parse.
      throw new Error(`worker ${this.id}: state must be JSON-serializable`);
    }
    await this.durableStore.save(serialized);
  }

  /**
   * Bind an extension to a handler. Safe at any time, including at runtime.
   *
   * Declared schemas are normalized here: `parameters` / `response` may be plain
   * JSON Schema, or anything that converts to one (zod 4, arktype, …), so the
   * announced contract — and therefore every peer's tool list — is always plain
   * JSON Schema.
   */
  register(ext: Extension, handler: ExtensionHandler): void {
    const normalized: Extension = { ...ext };
    if (ext.parameters !== undefined) {
      normalized.parameters = toJsonSchema(ext.parameters, `parameters of ${ext.event}`);
    }
    if (ext.response !== undefined) {
      normalized.response = toJsonSchema(ext.response, `response of ${ext.event}`);
    }
    this.regs.set(extensionKey(ext), { ext: normalized, handler });
  }

  /**
   * Register the generic `worker.readme` capability: a directed worker.readme
   * call is answered with this worker's own guide.
   *
   * `text` runs per request so the guide can include live state. `params` is the
   * declaration's construction params, read for two optional keys that let a
   * declaration customize the guide without touching the worker's code:
   *
   *   readme         replaces the built-in guide
   *   readme_append  is appended after it
   *
   * Both render `{{key}}` placeholders from params (see readme.ts). Mirrors Go's
   * `BaseWorker.RegisterReadme`.
   */
  registerReadme(
    description: string,
    text: () => string,
    params?: Record<string, unknown>,
  ): void {
    this.register(
      {
        event: EventType.WorkerReadme,
        response: s.string("the worker's self-description (its readme text)"),
        description,
        parameters: s.object({}),
      },
      (evt) => {
        const tc = parseToolCall(evt);
        if (!tc.callID) return;
        void this.replyCompleted(
          tc.callerID,
          tc.callID,
          readmeText(text, params),
          tc.traceID,
        );
      },
    );
  }

  /**
   * Attach optional prose to capabilities. It appears as `notes` in discover's
   * cap mode — a second level of detail (examples, caveats, a longer
   * explanation) without putting it in the default index. `params` is the
   * request's selector, so a worker can return a more specific note.
   *
   * Notes do not register an event: they attach to capabilities the worker
   * already serves. A later call merges its entries; a nil function removes
   * that event's note.
   */
  registerCapabilityNotes(
    notes: Record<string, CapabilityNoteFunc | null>,
  ): void {
    for (const [evt, fn] of Object.entries(notes)) {
      if (typeof fn === "function") this.notes.set(evt, fn);
      else this.notes.delete(evt);
    }
  }

  private noteFor(evt: string, params: Record<string, unknown>): string {
    const fn = this.notes.get(evt);
    return fn ? fn(params).trim() : "";
  }

  /** Thin capability index: event + description, no schemas. */
  capabilityIndex(): Record<string, unknown>[] {
    return this.visibleExtensions(false).map((ext) => ({
      event: ext.event,
      desc: ext.description ?? "",
    }));
  }

  /** Full capability list: index plus declared parameters/response. */
  private capabilityEntries(): Record<string, unknown>[] {
    return this.visibleExtensions(false).map((ext) => this.capabilityEntry(ext));
  }

  /** One capability with its note, when a note is registered. */
  capabilityDetail(
    name: string,
    params: Record<string, unknown> = {},
  ): Record<string, unknown> | null {
    const target = name.trim();
    for (const ext of this.visibleExtensions(false)) {
      if (ext.event !== target) continue;
      const entry = this.capabilityEntry(ext);
      const note = this.noteFor(ext.event, params);
      if (note !== "") entry["notes"] = note;
      return entry;
    }
    return null;
  }

  private capabilityEntry(ext: Extension): Record<string, unknown> {
    const entry: Record<string, unknown> = {
      event: ext.event,
      desc: ext.description ?? "",
    };
    if (ext.parameters) entry["parameters"] = ext.parameters;
    if (ext.response) entry["response"] = ext.response;
    return entry;
  }

  /**
   * Build the answer for a directed worker.discover. No arguments → index;
   * `{cap: ["<event>", …]}` → the schemas and notes of one or more named
   * capabilities (a single string cap is also accepted). Throws for an unknown
   * capability (answered as request.failed).
   */
  renderDiscover(args: Record<string, unknown>): Record<string, unknown> {
    const caps = argStrings(args, "cap");
    const entries: Record<string, unknown>[] = [];
    const names: string[] = [];
    if (caps.length > 0) {
      const rawParams = args["params"];
      const params = isRecord(rawParams) ? rawParams : {};
      for (const name of caps) {
        const entry = this.capabilityDetail(name, params);
        if (!entry) {
          const served =
            this.visibleExtensions(false).map((ext) => ext.event).join(", ") ||
            "(none)";
          throw new Error(
            `${this.id} does not serve capability ${JSON.stringify(name)}; it serves: ${served}`,
          );
        }
        entries.push(entry);
        names.push(name);
      }
    }
    if (names.length > 0) {
      return this.discoverPayload(true, names, entries);
    }
    return this.discoverPayload(false, [], this.capabilityIndex());
  }

  private discoverPayload(
    detail: boolean,
    caps: string[],
    entries: Record<string, unknown>[],
  ): Record<string, unknown> {
    const out: Record<string, unknown> = {
      worker_id: this.id,
      type: this.presence.type,
      responds_to: entries,
      publishes: this.presence.publishes ?? [],
      detail,
    };
    if (caps.length > 0) out["cap"] = caps;
    return out;
  }

  /** Peer-visible extensions, sorted by event for a stable reply. */
  private visibleExtensions(includeInternal: boolean): Extension[] {
    return this.extensions()
      .filter((ext) => includeInternal || !ext.internal)
      .sort((a, b) => (a.event < b.event ? -1 : a.event > b.event ? 1 : 0));
  }

  /**
   * Route an event to the registered extension matching its event type.
   * Returns whether a handler ran; the first matching registration wins. Async
   * handlers are not awaited.
   *
   * An `internal` extension is self-scoped: a request from any other worker is
   * refused before the handler runs (a `request.rejected` when the event carries
   * a request id). The bus stamps the sender's worker id, so a peer cannot pose
   * as the owner.
   *
   * A request that matches no extension is answered with `request.failed` rather
   * than dropped, so the caller's pending call cannot wait forever on a worker
   * that does not serve that event.
   *
   * `worker.discover` and `worker.health` are protocol traffic rather than
   * extensions. Discover is a request answered with request.completed + the
   * contract rendered from the registry; health is a request answered with
   * request.completed + presence ({type, description}). `worker.ready` and
   * `worker.gone` stay unsolicited announcements.
   */
  dispatchExtension(evt: Event): boolean {
    if (evt.type === EventType.WorkerDiscover) {
      if (!evt.request_id) return true; // presence uses worker.health
      try {
        const payload = this.renderDiscover(evt.payload ?? {});
        void this.replyCompleted(
          evt.worker_id,
          evt.request_id,
          payload,
          evt.trace_id,
        );
      } catch (err) {
        void this.replyFailed(
          evt.worker_id,
          evt.request_id,
          errorMessage(err),
          evt.trace_id,
        );
      }
      return true;
    }
    if (evt.type === EventType.WorkerHealth) {
      if (!evt.worker_id) return true;
      // A broadcast health is answered once per responder; only the broadcast
      // self-echo is ignored (a directed self-probe still answers).
      if (evt.worker_id === this.id && !evt.target_worker_id) return true;
      if (!evt.request_id) return true; // health is a request; id required
      void this.replyObjectTransient(
        evt.worker_id,
        evt.request_id,
        { type: this.presence.type, description: this.presence.description },
        evt.trace_id,
      );
      return true;
    }
    for (const { ext, handler } of this.regs.values()) {
      if (ext.event !== evt.type) continue;
      if (ext.internal && evt.worker_id !== this.id) {
        if (evt.request_id) {
          void this.replyRejected(
            evt.worker_id,
            evt.request_id,
            `internal capability: only ${this.id} may invoke it`,
            evt.trace_id,
          );
        }
        return true;
      }
      void handler(evt);
      return true;
    }
    // No registration matched: answer a request so the caller cannot hang on a
    // silent drop. Notifications have nothing waiting.
    if (evt.request_id) {
      void this.replyFailed(
        evt.worker_id,
        evt.request_id,
        `no handler for event ${evt.type}`,
        evt.trace_id,
      );
    }
    return false;
  }

  /** Snapshot of the registered extensions (insertion order). */
  extensions(): Extension[] {
    return [...this.regs.values()].map((r) => r.ext);
  }

  /**
   * Render the registry into the capability-contract wire format (`responds_to`).
   * `includeInternal` controls whether Internal extensions are rendered: the
   * peer-facing contract leaves them out; a worker's own view includes them.
   */
  watchEntries(includeInternal: boolean): Record<string, unknown>[] {
    const out: Record<string, unknown>[] = [];
    for (const ext of this.extensions()) {
      if (ext.internal && !includeInternal) continue;
      const entry: Record<string, unknown> = {
        event: ext.event,
        desc: ext.description,
      };
      if (ext.parameters) {
        entry["parameters"] = ext.parameters;
      }
      if (ext.response) {
        entry["response"] = ext.response;
      }
      out.push(entry);
    }
    return out;
  }

  /**
   * Install this worker's presence config. Called once at construction, and
   * again only when the type or publishes actually change.
   */
  setPresence(p: {
    type: string;
    description?: string;
    publishes?: Record<string, unknown>[];
  }): void {
    this.presence = {
      type: p.type,
      description: p.description ?? this.presence.description,
      publishes: p.publishes ?? this.presence.publishes,
    };
  }

  /** Update the presence description without touching type/publishes. */
  setDescription(text: string): void {
    this.presence.description = text;
  }

  /**
   * Broadcast this worker's presence: type + description only, self excluded.
   * Capabilities are not part of ready — ask with worker.discover.
   */
  async announceReady(): Promise<void> {
    const presence = createEvent(EventType.WorkerReady, {
      type: this.presence.type,
      description: this.presence.description,
    });
    presence.exclude_worker_id = this.id;
    presence.transient = true; // presence: live-only, not durable history
    try {
      await this.channel.broadcast(presence);
    } catch {
      // Presence announcements are best-effort, mirroring Go.
    }
  }



  /**
   * Render the peer-facing capability contract, the payload of a
   * request.completed answering a directed worker.discover. It is live (read
   * from the registry on each call) and excludes Internal extensions.
   */
  contract(): Record<string, unknown> {
    return this.discoverPayload(true, [], this.capabilityEntries());
  }

  // ── Tool-serving helpers ──
  //
  // The repetitive parts every tool-serving worker repeats: replying to a
  // tool-invocation with a request.completed / request.failed /
  // request.rejected result, echoing the request's id and propagating the
  // trace ID. Reply errors are ignored, mirroring Go.

  /**
   * Answer a request caller with a request.completed result.
   *
   * A convenience, not the protocol: the bus only requires the payload to be a
   * JSON object, and a worker may build one by hand. What this does:
   *
   *  - an OBJECT reply is the payload — no wrapper, so the event log shows the
   *    reply itself;
   *  - anything else (a string, a number, an array) cannot be a payload on its
   *    own, so it is wrapped as `{ result: value }`.
   *
   * `result` and `content` are therefore reserved top-level keys of a reply
   * payload (the latter for multi-modal blocks). replyObject / replyString say
   * which shape you mean.
   */
  async replyCompleted(
    callerID: string,
    callID: string,
    result: unknown,
    traceID?: string,
  ): Promise<void> {
    const payload = isRecord(result) ? result : { result };
    await this.reply(EventType.RequestCompleted, callerID, callID, payload, traceID);
  }

  /** Answer with a structured payload: the object IS the payload. */
  async replyObject(
    callerID: string,
    callID: string,
    payload: Record<string, unknown>,
    traceID?: string,
  ): Promise<void> {
    await this.replyCompleted(callerID, callID, payload, traceID);
  }

  /**
   * Answer with a structured payload that must stay out of durable history.
   * Presence probes (worker.health) use it, mirroring Go's
   * ReplyObjectTransient.
   */
  async replyObjectTransient(
    callerID: string,
    callID: string,
    payload: Record<string, unknown>,
    traceID?: string,
  ): Promise<void> {
    await this.reply(EventType.RequestCompleted, callerID, callID, payload, traceID, true);
  }

  /** Answer with text: the payload is `{ result: text }`. */
  async replyString(
    callerID: string,
    callID: string,
    text: string,
    traceID?: string,
  ): Promise<void> {
    await this.replyCompleted(callerID, callID, text, traceID);
  }

  /** Answer a request caller with a request.failed error message. */
  async replyFailed(
    callerID: string,
    callID: string,
    error: string,
    traceID?: string,
  ): Promise<void> {
    await this.reply(
      EventType.RequestFailed,
      callerID,
      callID,
      { error },
      traceID,
    );
  }

  /**
   * Answer a request caller with a request.rejected, carrying the reason.
   * Used when the worker declines a call based on its own rules (e.g. a
   * safety guard) or after a human-in-the-loop approval is denied.
   */
  async replyRejected(
    callerID: string,
    callID: string,
    reason: string,
    traceID?: string,
  ): Promise<void> {
    await this.reply(
      EventType.RequestRejected,
      callerID,
      callID,
      { reason },
      traceID,
    );
  }

  /** Reply to a tool-invocation whose name no handler matched. */
  async replyUnknownTool(tc: ToolCall): Promise<void> {
    await this.replyFailed(
      tc.callerID,
      tc.callID,
      "unknown tool: " + tc.name,
      tc.traceID,
    );
  }

  private async reply(
    type: string,
    callerID: string,
    callID: string,
    payload: Record<string, unknown>,
    traceID?: string,
    transient = false,
  ): Promise<void> {
    const evt = createEvent(type, payload);
    evt.request_id = callID;
    evt.trace_id = traceID;
    evt.transient = transient;
    try {
      await this.channel.send(evt, callerID);
    } catch {
      // Reply failures are ignored, mirroring Go `_ = w.Channel.Send(...)`.
    }
  }
}

/** Extract the common fields from a tool-invocation event. Mirrors `baseworker.ParseToolCall`. */
export function parseToolCall(evt: Event): ToolCall {
  return {
    callID: evt.request_id ?? "",
    name: evt.type,
    callerID: evt.worker_id,
    args: isRecord(evt.payload) ? evt.payload : {},
    traceID: evt.trace_id ?? "",
  };
}

/** Return the string value of a tool argument, or "" if absent. */
export function argString(args: Record<string, unknown>, key: string): string {
  const v = args[key];
  return typeof v === "string" ? v : "";
}

/**
 * Return the string values of a tool argument as an array, accepting either a
 * single string or an array of strings (e.g. discover's `cap`). Mirrors
 * `baseworker.ArgStrings`.
 */
export function argStrings(
  args: Record<string, unknown>,
  key: string,
): string[] {
  const v = args[key];
  if (typeof v === "string") {
    const t = v.trim();
    return t === "" ? [] : [t];
  }
  if (Array.isArray(v)) {
    const out: string[] = [];
    for (const it of v) {
      if (typeof it === "string") {
        const t = it.trim();
        if (t !== "") out.push(t);
      }
    }
    return out;
  }
  return [];
}

/**
 * Return the numeric value of a tool argument truncated to an integer, or
 * `def` if absent. JSON numbers decode as float64, so all numeric forms are
 * accepted. Mirrors `baseworker.ArgInt`.
 */
export function argInt(
  args: Record<string, unknown>,
  key: string,
  def: number,
): number {
  const v = args[key];
  if (typeof v === "number" && Number.isFinite(v)) return Math.trunc(v);
  return def;
}

// The registry key is the event type with a NUL (\x00) suffix, which never
// occurs in an event-type identifier, so distinct extensions can never
// collide. Internal-only; never surfaced on the wire.
function extensionKey(ext: Extension): string {
  return `${ext.event}\x00`;
}

function errorMessage(err: unknown): string {
  return err instanceof Error ? err.message : String(err);
}

function isRecord(v: unknown): v is Record<string, unknown> {
  return typeof v === "object" && v !== null && !Array.isArray(v);
}  /**
   * `worker.discover` and `worker.health` are protocol traffic rather than
   * extensions. Discover is a directed capability REQUEST: it must carry a
   * request_id and is answered with request.completed + contract. Health is a
   * presence probe: it is answered with a directed worker.ready. Both run
   * before the registry, so an extension cannot shadow them.
   */
