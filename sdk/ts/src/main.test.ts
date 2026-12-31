import { describe, expect, it } from "vitest";
import { runWorkerMain } from "./main.js";
import { EventType, type Event, type WorkerSideChannel } from "./types/index.js";

class TestChannel implements WorkerSideChannel {
  readonly id = "test";
  readonly sent: Array<{ evt: Event; targets: string[] }> = [];
  readonly broadcasts: Event[] = [];
  closeCount = 0;
  private readonly incoming: Event[] = [];
  private waiter?: () => void;
  private closed = false;

  async connect(): Promise<void> {}
  async send(evt: Event, ...targets: string[]): Promise<void> {
    this.sent.push({ evt, targets });
  }
  async broadcast(evt: Event): Promise<void> {
    this.broadcasts.push(evt);
  }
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
    type: "tool.invoke",
    status: "created",
    payload: {},
    worker_id: "caller.0",
    timestamp: 1_700_000_000,
    ...overrides,
  };
}

async function waitFor<T>(what: string, probe: () => T | undefined): Promise<T> {
  const deadline = Date.now() + 2000;
  while (Date.now() < deadline) {
    const value = probe();
    if (value !== undefined) return value;
    await new Promise((resolve) => setTimeout(resolve, 5));
  }
  throw new Error(`timed out waiting for ${what}`);
}

const env = {
  NIQ_BUS_URL: "http://localhost:8080/",
  NIQ_WORKER_ID: "echo@me",
  NIQ_WORKER_CREDENTIAL: "secret",
};

function sseStream(payloads: string[] = []): ReadableStream<Uint8Array> {
  const body = payloads.map((p) => `data: ${p}\n\n`).join("");
  return new ReadableStream({
    start(controller) {
      if (body) controller.enqueue(new TextEncoder().encode(body));
      controller.close();
    },
  });
}

describe("runWorkerMain", () => {
  it("runs setup, serves through the mailbox, and stops via AbortSignal", async () => {
    const ch = new TestChannel();
    let setupCalled = false;
    const controller = new AbortController();
    const run = runWorkerMain(
      {
        workerID: "echo.0",
        channel: ch,
        type: "echo",
        signal: controller.signal,
      },
      (worker) => {
        setupCalled = true;
        worker.register({ event: "tool.invoke" }, (evt) => {
          void worker.replyCompleted(
            evt.worker_id,
            evt.request_id ?? "",
            "ok",
            evt.trace_id,
          );
        });
      },
    );

    const ready = await waitFor("worker.ready", () =>
      ch.broadcasts.find((evt) => evt.type === EventType.WorkerReady),
    );
    expect(ready.payload["type"]).toBe("echo");
    expect(setupCalled).toBe(true);

    ch.push(makeEvent({ request_id: "req-1" }));
    const reply = await waitFor("the tool reply", () =>
      ch.sent.find((entry) => entry.evt.request_id === "req-1"),
    );
    expect(reply.evt.type).toBe(EventType.RequestCompleted);
    expect(reply.evt.payload).toEqual({ result: "ok" });
    expect(reply.targets).toEqual(["caller.0"]);

    controller.abort();
    await run;
    expect(ch.closeCount).toBe(1);
  });

  it("reads the connection from env and drives HTTPWorkerClient", async () => {
    const urls: string[] = [];
    let publish: Record<string, unknown> | undefined;
    const fetchImpl = (async (url: string, init?: RequestInit) => {
      urls.push(url);
      if (url.includes("/events")) {
        return new Response(sseStream(), { status: 200 });
      }
      publish = JSON.parse(String(init?.body)) as Record<string, unknown>;
      return new Response(JSON.stringify({ status: "ok" }), { status: 200 });
    }) as typeof fetch;

    await runWorkerMain({
      env,
      fetchImpl,
      type: "echo",
      description: "Echoes messages",
    });

    expect(urls[0]).toBe(
      "http://localhost:8080/events?worker_id=echo%40me&credential=secret",
    );
    expect(publish?.worker_id).toBe("echo@me");
    expect(publish?.credential).toBe("secret");
  });

  it("names missing connection variables", async () => {
    await expect(runWorkerMain({ env: {} })).rejects.toThrow(
      /NIQ_BUS_URL, NIQ_WORKER_ID, NIQ_WORKER_CREDENTIAL/,
    );
  });

  it("closes the channel and rejects when setup throws", async () => {
    const ch = new TestChannel();
    const boom = new Error("boom");
    await expect(
      runWorkerMain({ workerID: "w", channel: ch }, () => {
        throw boom;
      }),
    ).rejects.toBe(boom);
    expect(ch.closeCount).toBe(1);
  });
});
