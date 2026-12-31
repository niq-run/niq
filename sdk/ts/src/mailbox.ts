import { createEvent } from "./createEvent.js";
import {
  EventType,
  type Event,
  type EventPattern,
  type WorkerSideChannel,
} from "./types/index.js";

/** Default bounded mailbox capacity, including the in-flight delivery. */
export const DEFAULT_MAILBOX_CAPACITY = 64;

/** Default timeout for a best-effort request.rejected reply when the mailbox is full. */
export const DEFAULT_REJECT_TIMEOUT_MS = 2_000;

/** One routed event handed to a worker through its mailbox. */
export interface Delivery {
  event: Event;
  /** Per-mailbox monotonically increasing sequence number used by Ack. */
  seq: number;
  /** Unix milliseconds when the mailbox accepted the event. */
  receivedAt: number;
}

export interface MailboxOptions {
  workerID: string;
  channel: WorkerSideChannel;
  /** Maximum events held, including the in-flight delivery. Default 64. */
  capacity?: number;
  /** Clock used for expiry filtering (Unix milliseconds). Default Date.now. */
  now?: () => number;
  /** Persists runtime subscription changes. Without one, subscribe throws. */
  patcher?: (patch: Record<string, unknown>) => void | Promise<void>;
  /** Bound on the rejection reply send. Default 2000ms. */
  rejectTimeoutMs?: number;
  /** Logger for best-effort rejection failures. Default console.warn. */
  logf?: (message: string, ...args: unknown[]) => void;
}

/** Thrown when a worker asks to change config without a composition patcher. */
export class ConfigUnavailableError extends Error {
  constructor(id: string) {
    super(`config updates are not available for this worker: ${id}`);
    this.name = "ConfigUnavailableError";
  }
}

interface QueuedEvent {
  event: Event;
  receivedAt: number;
}

type DeliveryWaiter = (result: IteratorResult<Delivery>) => void;

/**
 * Worker-side mailbox for one activation. It owns the bounded FIFO, expiry
 * filtering, the single in-flight delivery window and the best-effort
 * request.rejected answer when the buffer is full. It does no routing, ACL or
 * subscription filtering: those happen before events reach the channel.
 *
 * The mailbox lives in the worker process, wrapping a WorkerSideChannel; the
 * bus only transports events and never manages it.
 */
export class Mailbox {
  private readonly workerID: string;
  private readonly channel: WorkerSideChannel;
  private readonly capacity: number;
  private readonly now: () => number;
  private readonly patcher?: (patch: Record<string, unknown>) => void | Promise<void>;
  private readonly rejectTimeoutMs: number;
  private readonly logf: (message: string, ...args: unknown[]) => void;

  private readonly queue: QueuedEvent[] = [];
  private readonly waiters: DeliveryWaiter[] = [];
  private inFlightSeq: number | null = null;
  private nextSeq = 0;
  private consumed = false;
  private closed = false;
  private pumpFinished = false;
  private droppedExpired = 0;
  private droppedFull = 0;
  private subscribeList: EventPattern[] = [];
  private pumpError: unknown = undefined;
  private closePromise?: Promise<void>;

  constructor(opts: MailboxOptions) {
    this.workerID = opts.workerID;
    this.channel = opts.channel;
    this.capacity =
      opts.capacity && opts.capacity > 0
        ? opts.capacity
        : DEFAULT_MAILBOX_CAPACITY;
    this.now = opts.now ?? Date.now;
    this.patcher = opts.patcher;
    this.rejectTimeoutMs =
      opts.rejectTimeoutMs && opts.rejectTimeoutMs > 0
        ? opts.rejectTimeoutMs
        : DEFAULT_REJECT_TIMEOUT_MS;
    this.logf =
      opts.logf ?? ((message, ...args) => console.warn(message, ...args));
    // Calling events() here surfaces a not-connected channel synchronously,
    // matching mailbox.New returning a Receive error on the Go side.
    const iterable = this.channel.events();
    void this.pump(iterable);
  }

  /** The error that ended the channel pump, when it was not a clean close. */
  get error(): unknown {
    return this.pumpError;
  }

  /**
   * Return the single delivery stream for this activation. A later call fails.
   * Delivery is one at a time (window 1): the next event is released only after
   * Ack(seq) for the current one.
   */
  receive(): AsyncIterable<Delivery> {
    if (this.consumed) {
      throw new Error(`mailbox: ${this.workerID} already has a consumer`);
    }
    this.consumed = true;
    return {
      [Symbol.asyncIterator]: (): AsyncIterator<Delivery> => ({
        next: () => this.nextDelivery(),
        return: async (): Promise<IteratorResult<Delivery>> => ({
          value: undefined,
          done: true,
        }),
      }),
    };
  }

  /** Mark the in-flight delivery as processed and release the next one. */
  ack(seq: number): void {
    if (this.inFlightSeq !== seq) return;
    this.inFlightSeq = null;
    this.flushWaiters();
  }

  /**
   * Persist runtime subscriptions through the injected patcher and only then
   * update the local snapshot. Without a patcher this throws
   * ConfigUnavailableError.
   */
  async subscribe(patterns: EventPattern[]): Promise<void> {
    if (!this.patcher) throw new ConfigUnavailableError(this.workerID);
    const next = patterns.map((pattern) => ({ ...pattern }));
    await this.patcher({ subscribe: next });
    this.subscribeList = next;
  }

  /** Copy of the last successfully persisted runtime subscription list. */
  subscribePatterns(): EventPattern[] {
    return this.subscribeList.map((pattern) => ({ ...pattern }));
  }

  /** Counts of events dropped by expiration and by full capacity. */
  dropped(): { expired: number; full: number } {
    return { expired: this.droppedExpired, full: this.droppedFull };
  }

  /** Stop accepting deliveries, close the channel and end the delivery stream. */
  close(): Promise<void> {
    if (this.closePromise) return this.closePromise;
    this.closePromise = (async () => {
      this.closed = true;
      this.queue.length = 0;
      this.flushWaiters();
      await this.channel.close();
    })();
    return this.closePromise;
  }

  private async pump(iterable: AsyncIterable<Event>): Promise<void> {
    try {
      for await (const evt of iterable) {
        if (this.closed) break;
        this.accept(evt);
      }
    } catch (err) {
      if (!this.closed) this.pumpError = err;
    } finally {
      this.finishPump();
    }
  }

  private finishPump(): void {
    if (this.pumpFinished) return;
    this.pumpFinished = true;
    this.closed = true;
    this.queue.length = 0;
    this.flushWaiters();
  }

  private accept(evt: Event): void {
    const now = this.now();
    if (evt.expires_at !== undefined && evt.expires_at > 0 && now > evt.expires_at) {
      this.droppedExpired += 1;
      return;
    }
    if (this.closed) return;
    const inFlight = this.inFlightSeq !== null ? 1 : 0;
    if (this.queue.length + inFlight >= this.capacity) {
      this.droppedFull += 1;
      this.reject(evt);
      return;
    }
    this.queue.push({ event: evt, receivedAt: now });
    this.flushWaiters();
  }

  private takeNext(): Delivery | undefined {
    if (this.closed || this.inFlightSeq !== null || this.queue.length === 0) {
      return undefined;
    }
    const item = this.queue.shift()!;
    this.nextSeq += 1;
    const seq = this.nextSeq;
    this.inFlightSeq = seq;
    return { event: item.event, seq, receivedAt: item.receivedAt };
  }

  private nextDelivery(): Promise<IteratorResult<Delivery>> {
    const delivery = this.takeNext();
    if (delivery) return Promise.resolve({ value: delivery, done: false });
    if (this.closed) return Promise.resolve({ value: undefined, done: true });
    return new Promise((resolve) => {
      this.waiters.push(resolve);
    });
  }

  private flushWaiters(): void {
    while (this.waiters.length > 0) {
      const delivery = this.takeNext();
      if (!delivery) break;
      const resolve = this.waiters.shift()!;
      resolve({ value: delivery, done: false });
    }
    if (this.closed) {
      const waiters = this.waiters.splice(0);
      for (const resolve of waiters) {
        resolve({ value: undefined, done: true });
      }
    }
  }

  private reject(evt: Event): void {
    if (!evt.request_id || !evt.worker_id) return;
    const target = evt.worker_id;
    const requestID = evt.request_id;
    const reply = createEvent(EventType.RequestRejected, {
      reason: "worker mailbox is full",
    });
    reply.worker_id = this.workerID;
    reply.request_id = requestID;
    reply.trace_id = evt.trace_id;
    void this.sendRejection(reply, target, requestID);
  }

  private async sendRejection(
    reply: Event,
    target: string,
    requestID: string,
  ): Promise<void> {
    let timer: ReturnType<typeof setTimeout> | undefined;
    try {
      await Promise.race([
        Promise.resolve(this.channel.send(reply, target)),
        new Promise<never>((_, reject) => {
          timer = setTimeout(
            () => reject(new Error("reject timed out")),
            this.rejectTimeoutMs,
          );
        }),
      ]);
    } catch (err) {
      const detail = err instanceof Error ? err.message : String(err);
      this.logf(
        `[mailbox] ${this.workerID}: reject request ${requestID} to ${target}: ${detail}`,
      );
    } finally {
      if (timer !== undefined) clearTimeout(timer);
    }
  }
}
