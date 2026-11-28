/**
 * Universal bus protocol event types.
 *
 * Every worker must use these exact names to interoperate — a worker
 * implementing a capability must publish/subscribe with the matching event
 * type. Worker-specific domain events (e.g. `reason.*`, `timer.*`) are not
 * listed here; they are defined by their owning worker.
 *
 * Mirrors `core/event` constants.
 */
export const EventType = {
  // Worker presence and lifecycle.
  WorkerReady: "worker.ready",
  WorkerGone: "worker.gone",
  /**
   * Presence probe: "are you there?". Broadcast (or directed) as a
   * notification; each worker answers with a directed worker.ready carrying
   * type + description. There is no separate unhealthy reply: a worker that
   * is not ready does not answer, and worker.gone covers departure.
   */
  WorkerHealth: "worker.health",
  /**
   * Capability discovery, answered with request.completed + contract
   * ({worker_id, type, responds_to, publishes}). This is a directed REQUEST:
   * it must carry a request_id; a discover without one is ignored. Presence
   * is queried with worker.health, not worker.discover.
   */
  WorkerDiscover: "worker.discover",
  WorkerInput: "worker.input",
  WorkerAbort: "worker.abort",
  /** Ask a worker to describe itself: its own usage guide (mirrors worker.readme). */
  WorkerReadme: "worker.readme",
  /**
   * Ask a worker for help on ONE of the events it serves, like a CLI's `-h`.
   * `event_name` selects the event; `params` may select a more specific guide.
   */
  WorkerHelp: "worker.help",

  // Worker meta invocation channels. Some extensions still register these
  // (their op/subject payloads discriminate); reason's own meta capabilities
  // use dedicated event types (see pkg/reason in the main repo).
  WorkerUpdate: "worker.update",
  WorkerQuery: "worker.query",

  // Request-response pairing convention: any invocation of a capability is
  // answered with one of these, echoing the request's `request_id`.
  // request.completed carries the result; request.failed / request.rejected
  // carry the error; request.progressed streams partial results;
  // request.cancel is sent by the caller to cancel a pending one.
  RequestCompleted: "request.completed",
  RequestFailed: "request.failed",
  RequestRejected: "request.rejected",
  RequestProgressed: "request.progressed",
  RequestCancel: "request.cancel",
} as const;

export type EventTypeName = (typeof EventType)[keyof typeof EventType];