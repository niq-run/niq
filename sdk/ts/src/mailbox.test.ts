import { describe, expect, it } from "vitest";
import {
  ConfigUnavailableError,
  Mailbox,
} from "./mailbox.js";
import {
  type Event,
  type EventPattern,
  type WorkerSideChannel,
} from "./types/index.js";

class FakeChannel implements WorkerSideChannel {
  readonly id = "fake";
  readonly sent: Array<{ evt: Event; targets: string[] }> = [];
  closeCount = 0;
  private readonly incoming: Event[] = [];
  private waiter?: () => void;
  private closed = false;

  async connect(): Promise<void> {}
  async send(evt: Event, ...targets: string[]): Promise<void> {
    this.sent.push({ evt, targets });
  }
  async broadcast(): Promise<void> {}
  async *events(): AsyncIterable<Event> {
    while (!this.closed) {
      while (this.incoming.length > 0) {
        yield this.incoming.shift()!;
      }
      if (this.closed) return;
      await new Promise<void>((resolve) => {
        this.waiter = resolve;
      });
    }
  }
  async close(): Promise<void> {
    this.closeCount += 1;
    this.closed = true;
    this.waiter?.();
    this.waiter = undefined;
  }
  push(evt: Event): void {
    this.incoming.push(evt);
    this.waiter?.();
    this.waiter = undefined;
  }
}

function makeEvent(overrides: Partial<Event> = {}): Event {
  return {
    id: "evt-1",
    type: "demo",
    status: "created",
    payload: {},
    worker_id: "caller.0",
    timestamp: 1_700_000_000,
    ...overrides,
  };
}

const wait = (ms = 20) => new Promise((resolve) => setTimeout(resolve, ms));

async function waitFor<T>(what: string, probe: () => T | undefined): Promise<T> {
  const deadline = Date.now() + 1000;
  while (Date.now() < deadline) {
    const value = probe();
    if (value !== undefined) return value;
    await wait(5);
  }
  throw new Error(`timed out waiting for ${what}`);
}

describe("Mailbox", () => {
  it("delivers one event at a time and releases the next only after Ack", async () => {
    const ch = new FakeChannel();
    const mailbox = new Mailbox({ workerID: "w", channel: ch, capacity: 8 });
    const deliveries = mailbox.receive()[Symbol.asyncIterator]();

    ch.push(makeEvent({ id: "e1", type: "one" }));
    ch.push(makeEvent({ id: "e2", type: "two" }));

    const first = await deliveries.next();
    expect(first.done).toBe(false);
    expect(first.value?.event.type).toBe("one");
    expect(first.value?.seq).toBe(1);

    let secondResolved = false;
    const secondPromise = deliveries.next().then((result) => {
      secondResolved = true;
      return result;
    });
    await wait();
    expect(secondResolved).toBe(false);

    mailbox.ack(first.value!.seq);
    const second = await secondPromise;
    expect(second.value?.event.type).toBe("two");
    expect(second.value?.seq).toBe(2);

    mailbox.ack(999); // unknown seq is ignored
    mailbox.ack(second.value!.seq);
    await mailbox.close();
  });

  it("counts the in-flight delivery against capacity and rejects dropped requests", async () => {
    const ch = new FakeChannel();
    const mailbox = new Mailbox({ workerID: "w", channel: ch, capacity: 2 });
    const deliveries = mailbox.receive()[Symbol.asyncIterator]();

    ch.push(makeEvent({ id: "e1", type: "one" }));
    const first = await deliveries.next();
    expect(first.value?.seq).toBe(1); // in flight

    ch.push(makeEvent({ id: "e2", type: "two" })); // queued, total 2
    const req = makeEvent({
      id: "e3",
      type: "call",
      worker_id: "caller.0",
      request_id: "req-1",
      trace_id: "trace-1",
    });
    ch.push(req); // dropped, full

    const rejected = await waitFor("the rejection reply", () => ch.sent[0]);
    expect(rejected.evt.type).toBe("request.rejected");
    expect(rejected.evt.request_id).toBe("req-1");
    expect(rejected.evt.trace_id).toBe("trace-1");
    expect(rejected.evt.worker_id).toBe("w");
    expect(rejected.evt.payload).toEqual({ reason: "worker mailbox is full" });
    expect(rejected.targets).toEqual(["caller.0"]);
    expect(mailbox.dropped()).toEqual({ expired: 0, full: 1 });

    mailbox.ack(first.value!.seq);
    const second = await deliveries.next();
    expect(second.value?.event.type).toBe("two");
    mailbox.ack(second.value!.seq);
    await mailbox.close();
  });

  it("filters expired events and drops notifications silently when full", async () => {
    const ch = new FakeChannel();
    let now = 1000;
    const mailbox = new Mailbox({
      workerID: "w",
      channel: ch,
      capacity: 1,
      now: () => now,
    });
    const deliveries = mailbox.receive()[Symbol.asyncIterator]();

    const expired = makeEvent({ id: "old", type: "old", expires_at: 999 });
    const fresh = makeEvent({ id: "new", type: "new", expires_at: 1000 });
    ch.push(expired);
    ch.push(fresh);

    const got = await deliveries.next();
    expect(got.value?.event.type).toBe("new");
    expect(mailbox.dropped().expired).toBe(1);

    // A notification is dropped silently when the mailbox is full.
    ch.push(makeEvent({ id: "drop", type: "drop" }));
    await wait();
    expect(ch.sent).toHaveLength(0);
    expect(mailbox.dropped().full).toBe(1);

    now = 2000;
    mailbox.ack(got.value!.seq);
    await mailbox.close();
  });

  it("persists subscribe only after the patcher succeeds", async () => {
    const ch = new FakeChannel();
    let patch: Record<string, unknown> | undefined;
    const mailbox = new Mailbox({
      workerID: "w",
      channel: ch,
      patcher: async (next) => {
        patch = next;
      },
    });
    const patterns: EventPattern[] = [{ type: "worker.health" }];
    await mailbox.subscribe(patterns);
    expect(patch).toEqual({ subscribe: [{ type: "worker.health" }] });
    expect(mailbox.subscribePatterns()).toEqual(patterns);

    const boom = new Mailbox({ workerID: "w", channel: ch });
    await expect(boom.subscribe(patterns)).rejects.toBeInstanceOf(
      ConfigUnavailableError,
    );
    await mailbox.close();
    await boom.close();
  });

  it("closes the channel once and ends pending deliveries", async () => {
    const ch = new FakeChannel();
    const mailbox = new Mailbox({ workerID: "w", channel: ch });
    const deliveries = mailbox.receive()[Symbol.asyncIterator]();
    const pending = deliveries.next();

    await mailbox.close();
    await expect(pending).resolves.toEqual({ value: undefined, done: true });
    await mailbox.close();
    expect(ch.closeCount).toBe(1);
    expect(() => mailbox.receive()).toThrow(/already has a consumer/);
  });
});
