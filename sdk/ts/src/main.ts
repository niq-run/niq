import { BaseWorker, type BaseWorkerOptions } from "./baseworker.js";
import { HTTPWorkerClient } from "./client.js";
import { BUS_ENV_VARS } from "./env.js";
import type { WorkerSideChannel } from "./types/index.js";

/**
 * Options for {@link runWorkerMain}. Connection fields are optional: omitted
 * values are read from the supervisor-injected `NIQ_BUS_URL` /
 * `NIQ_WORKER_ID` / `NIQ_WORKER_CREDENTIAL` environment; explicit fields win.
 * Passing a custom `channel` skips creating the HTTP client (only `workerID`
 * is still required).
 */
export interface WorkerMainOptions
  extends Omit<BaseWorkerOptions, "id" | "channel"> {
  /** Explicit bus base URL; overrides `NIQ_BUS_URL`. */
  baseURL?: string;
  /** Explicit worker id; overrides `NIQ_WORKER_ID`. */
  workerID?: string;
  /** Explicit credential; overrides `NIQ_WORKER_CREDENTIAL`. */
  credential?: string;
  /** Custom transport; skips HTTP client creation. */
  channel?: WorkerSideChannel;
  /** Fetch implementation for the HTTP client (tests / proxies). */
  fetchImpl?: typeof fetch;
  /** Optional logger for the HTTP client. */
  logger?: Pick<Console, "debug" | "warn">;
  /** Presence type (same as `BaseWorker.setPresence`). */
  type?: string;
  /** Presence description. */
  description?: string;
  /** Presence publishes list. */
  publishes?: Record<string, unknown>[];
  /** Environment override for tests; defaults to `process.env`. */
  env?: Record<string, string | undefined>;
  /** Abort signal that stops the worker (tests / custom shutdown). */
  signal?: AbortSignal;
}

interface ResolvedConnection {
  baseURL: string;
  workerID: string;
  credential: string;
}

function resolveConnection(opts: WorkerMainOptions): ResolvedConnection {
  const env = opts.env ?? process.env;
  const baseURL = (opts.baseURL?.trim() || env[BUS_ENV_VARS.busURL]?.trim() || "").replace(
    /\/+$/,
    "",
  );
  const workerID =
    opts.workerID?.trim() || env[BUS_ENV_VARS.workerID]?.trim() || "";
  const credential =
    opts.credential?.trim() || env[BUS_ENV_VARS.credential]?.trim() || "";

  const missing: string[] = [];
  if (!opts.channel && !baseURL) missing.push(BUS_ENV_VARS.busURL);
  if (!workerID) missing.push(BUS_ENV_VARS.workerID);
  if (!opts.channel && !credential) missing.push(BUS_ENV_VARS.credential);
  if (missing.length > 0) {
    throw new Error(
      `niq: missing environment variable(s): ${missing.join(", ")}. ` +
        `These are injected automatically when the worker is launched by the ` +
        `niq project supervisor, or set them explicitly in WorkerMainOptions.`,
    );
  }
  return { baseURL, workerID, credential };
}

/**
 * One-call entrypoint for a worker's main function: resolves the bus
 * connection from options/env, constructs the HTTP client and BaseWorker,
 * installs presence, runs setup to register capabilities, starts serving,
 * and stops cleanly on SIGINT/SIGTERM (or `opts.signal`). Rejects on failure.
 * A caller that wants console logging + `process.exitCode = 1` wraps it in
 * {@link runWorkerApp}.
 */
export async function runWorkerMain(
  opts: WorkerMainOptions,
  setup?: (worker: BaseWorker) => void | Promise<void>,
): Promise<void> {
  const conn = resolveConnection(opts);
  const channel: WorkerSideChannel =
    opts.channel ??
    new HTTPWorkerClient({
      baseURL: conn.baseURL,
      workerID: conn.workerID,
      credential: conn.credential,
      fetchImpl: opts.fetchImpl,
      logger: opts.logger,
    });

  const worker = new BaseWorker({
    id: conn.workerID,
    channel,
    subscriptions: opts.subscriptions,
    durable: opts.durable,
    durableDir: opts.durableDir,
    mailboxCapacity: opts.mailboxCapacity,
    mailboxRejectTimeoutMs: opts.mailboxRejectTimeoutMs,
  });
  if (
    opts.type !== undefined ||
    opts.description !== undefined ||
    opts.publishes !== undefined
  ) {
    worker.setPresence({
      type: opts.type ?? "",
      description: opts.description,
      publishes: opts.publishes,
    });
  }

  if (setup) {
    try {
      await setup(worker);
    } catch (err) {
      await worker.stop().catch(() => {});
      throw err;
    }
  }

  let stopping: Promise<void> | undefined;
  const requestStop = (): Promise<void> => {
    if (!stopping) stopping = worker.stop();
    return stopping;
  };
  const onSignal = (): void => {
    void requestStop().catch(() => {});
  };

  let listening = false;
  try {
    await worker.start();
    process.once("SIGINT", onSignal);
    process.once("SIGTERM", onSignal);
    listening = true;
    if (opts.signal) {
      if (opts.signal.aborted) void requestStop().catch(() => {});
      else opts.signal.addEventListener("abort", onSignal, { once: true });
    }
    await worker.done();
  } finally {
    if (listening) {
      process.off("SIGINT", onSignal);
      process.off("SIGTERM", onSignal);
    }
    opts.signal?.removeEventListener("abort", onSignal);
    await requestStop().catch(() => {});
  }
}
