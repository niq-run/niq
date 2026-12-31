import { describe, expect, it } from "vitest";
import { BaseWorker, argInt, argString, parseToolCall } from "./baseworker.js";
import type { Event, WorkerSideChannel } from "./types/index.js";
import { EventType } from "./types/index.js";

class FakeChannel implements WorkerSideChannel {
  readonly id = "fake";
  sent: Array<{ evt: Event; targets: string[] }> = [];
  broadcasts: Event[] = [];

  async connect(): Promise<void> {}
  async send(evt: Event, ...targets: string[]): Promise<void> {
    this.sent.push({ evt, targets });
  }
  async broadcast(evt: Event): Promise<void> {
    this.broadcasts.push(evt);
  }
  // eslint-disable-next-line require-yield
  async *events(): AsyncIterable<Event> {}
  async close(): Promise<void> {}
}

function makeEvent(overrides: Partial<Event>): Event {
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

function makeWorker(channel: FakeChannel): BaseWorker {
  return new BaseWorker({
    id: "echo.0",
    subscriptions: [{ type: "tool.invoke" }],
    channel,
  });
}

describe("extension registry", () => {
  it("dispatches by event type", async () => {
    const w = makeWorker(new FakeChannel());
    const seen: Event[] = [];
    w.register({ event: "tool.invoke" }, (evt) => {
      seen.push(evt);
    });

    const evt = makeEvent({});
    expect(w.dispatchExtension(evt)).toBe(true);
    expect(seen).toEqual([evt]);
  });

  it("replaces same-event registrations", () => {
    const w = makeWorker(new FakeChannel());
    const hits: string[] = [];
    w.register({ event: "tool.upper" }, () => {
      hits.push("upper");
    });
    w.register({ event: "tool.lower" }, () => {
      hits.push("lower");
    });
    // Re-registering the same event replaces it.
    w.register({ event: "tool.upper" }, () => {
      hits.push("upper-2");
    });

    expect(w.dispatchExtension(makeEvent({ type: "tool.lower" }))).toBe(true);
    expect(w.dispatchExtension(makeEvent({ type: "tool.upper" }))).toBe(true);
    // An event no worker handles does not match.
    expect(w.dispatchExtension(makeEvent({ type: "tool.other" }))).toBe(false);
    expect(hits).toEqual(["lower", "upper-2"]);
  });

  it("returns false when nothing matches", () => {
    const w = makeWorker(new FakeChannel());
    expect(w.dispatchExtension(makeEvent({ type: "other.event" }))).toBe(false);
  });

  it("refuses an internal extension from a foreign sender", async () => {
    const ch = new FakeChannel();
    const w = makeWorker(ch);
    const seen: Event[] = [];
    w.register({ event: "internal.op", internal: true }, (evt) => {
      seen.push(evt);
    });

    const peer = makeEvent({ type: "internal.op", worker_id: "peer.0", request_id: "r1" });
    expect(w.dispatchExtension(peer)).toBe(true);
    await new Promise((r) => setImmediate(r));
    expect(seen).toEqual([]);
    expect(ch.sent.map((s) => s.evt.type)).toEqual([EventType.RequestRejected]);

    // The owner invokes it normally.
    const mine = makeEvent({ type: "internal.op", worker_id: "echo.0", request_id: "r2" });
    expect(w.dispatchExtension(mine)).toBe(true);
    expect(seen).toEqual([mine]);
  });

  it("answers an unhandled request with request.failed", async () => {
    const ch = new FakeChannel();
    const w = makeWorker(ch);

    const evt = makeEvent({ type: "nope", worker_id: "caller.0", request_id: "r1" });
    expect(w.dispatchExtension(evt)).toBe(false);
    await new Promise((r) => setImmediate(r));
    expect(ch.sent.map((s) => s.evt.type)).toEqual([EventType.RequestFailed]);
    expect(ch.sent[0].evt.request_id).toBe("r1");
    expect(ch.sent[0].evt.payload["error"]).toBe("no handler for event nope");

    // A notification is dropped silently: nothing is waiting on it.
    w.dispatchExtension(makeEvent({ type: "nope", worker_id: "caller.0" }));
    await new Promise((r) => setImmediate(r));
    expect(ch.sent).toHaveLength(1);
  });

  it("renders watch entries, omitting internal for peers", () => {
    const w = makeWorker(new FakeChannel());
    w.register(
      {
        event: "tool.invoke",
        description: "Echo a message",
        parameters: {
          type: "object",
          properties: { prefix: { type: "string" } },
        },
      },
      () => {},
    );
    w.register(
      { event: "self.list_workers", internal: true, description: "my view" },
      () => {},
    );

    expect(w.watchEntries(false)).toEqual([
      {
        event: "tool.invoke",
        desc: "Echo a message",
        parameters: {
          type: "object",
          properties: { prefix: { type: "string" } },
        },
      },
    ]);
    expect(w.watchEntries(true)).toHaveLength(2);
  });
});

describe("tool call parsing", () => {
  it("extracts common fields and defaults args to an empty object", () => {
    const evt = makeEvent({
      request_id: "req-7",
      trace_id: "trace-1",
      type: "echo",
      payload: { text: "hi" },
    });
    expect(parseToolCall(evt)).toEqual({
      callID: "req-7",
      name: "echo",
      callerID: "caller.0",
      args: { text: "hi" },
      traceID: "trace-1",
    });

    const bare = parseToolCall(makeEvent({ type: "echo", payload: {} }));
    expect(bare.callID).toBe("");
    expect(bare.name).toBe("echo");
    expect(bare.args).toEqual({});
  });

  it("reads scalar args with defaults", () => {
    const args = { s: "x", n: 2.9, gone: undefined } as Record<
      string,
      unknown
    >;
    expect(argString(args, "s")).toBe("x");
    expect(argString(args, "missing")).toBe("");
    expect(argInt(args, "n", 0)).toBe(2);
    expect(argInt(args, "gone", 5)).toBe(5);
  });
});

describe("replies", () => {
  it("replyCompleted sends request.completed echoing the request id", async () => {
    const ch = new FakeChannel();
    const w = makeWorker(ch);
    await w.replyCompleted("caller.0", "req-7", "ok", "trace-1");

    expect(ch.sent).toHaveLength(1);
    const { evt, targets } = ch.sent[0];
    expect(targets).toEqual(["caller.0"]);
    expect(evt.type).toBe(EventType.RequestCompleted);
    expect(evt.request_id).toBe("req-7");
    expect(evt.trace_id).toBe("trace-1");
    expect(evt.payload).toEqual({ result: "ok" });
  });

  it("an object reply IS the payload; other values wrap as {result}", async () => {
    const ch = new FakeChannel();
    const w = makeWorker(ch);
    await w.replyCompleted("caller.0", "r1", { mounts: ["/a"], primary: "/a" });
    await w.replyCompleted("caller.0", "r2", ["a", "b"]);
    await w.replyCompleted("caller.0", "r3", 42);
    await w.replyObject("caller.0", "r4", { content: [{ type: "image" }] });
    await w.replyString("caller.0", "r5", "Exit code: 0");

    expect(ch.sent[0].evt.payload).toEqual({ mounts: ["/a"], primary: "/a" });
    expect(ch.sent[1].evt.payload).toEqual({ result: ["a", "b"] });
    expect(ch.sent[2].evt.payload).toEqual({ result: 42 });
    expect(ch.sent[3].evt.payload).toEqual({ content: [{ type: "image" }] });
    expect(ch.sent[4].evt.payload).toEqual({ result: "Exit code: 0" });
  });

  it("replyFailed and replyRejected carry error / reason", async () => {
    const ch = new FakeChannel();
    const w = makeWorker(ch);
    await w.replyFailed("caller.0", "r", "boom");
    await w.replyRejected("caller.0", "r", "unsafe");

    expect(ch.sent.map((s) => s.evt.type)).toEqual([
      EventType.RequestFailed,
      EventType.RequestRejected,
    ]);
    expect(ch.sent[0].evt.payload).toEqual({ error: "boom" });
    expect(ch.sent[1].evt.payload).toEqual({ reason: "unsafe" });
  });

  it("replyUnknownTool answers with a request.failed naming the tool", async () => {
    const ch = new FakeChannel();
    const w = makeWorker(ch);
    await w.replyUnknownTool(parseToolCall(makeEvent({
      type: "nope",
      request_id: "req-9",
      trace_id: "t",
      payload: {},
    })));

    const { evt } = ch.sent[0];
    expect(evt.type).toBe(EventType.RequestFailed);
    expect(evt.request_id).toBe("req-9");
    expect(evt.payload).toEqual({ error: "unknown tool: nope" });
  });
});

describe("presence", () => {
  it("broadcasts worker.ready with type + description, self excluded", async () => {
    const ch = new FakeChannel();
    const w = makeWorker(ch);
    w.setPresence({ type: "echo", description: "echoes things" });

    await w.announceReady();

    expect(ch.broadcasts).toHaveLength(1);
    const presence = ch.broadcasts[0];
    expect(presence.type).toBe(EventType.WorkerReady);
    expect(presence.exclude_worker_id).toBe("echo.0");
    expect(presence.transient).toBe(true);
    expect(presence.payload).toEqual({
      type: "echo",
      description: "echoes things",
    });
    expect("watch" in presence.payload).toBe(false);
  });

});

describe("worker.discover (protocol)", () => {
  const tick = () => new Promise((r) => setImmediate(r));

  it("answers a directed request with request.completed + contract", async () => {
    const ch = new FakeChannel();
    const w = makeWorker(ch);
    w.setPresence({ type: "echo", description: "echoes things", publishes: [{ type: "echo.done" }] });
    w.register({ event: "tool.invoke", description: "Echo" }, () => {});
    w.register({ event: "self.x", internal: true, description: "hidden" }, () => {});

    const evt = makeEvent({
      type: EventType.WorkerDiscover,
      worker_id: "webui-hiw",
      request_id: "r1",
    });
    const handled = w.dispatchExtension(evt);
    await tick();

    expect(handled).toBe(true);
    expect(ch.broadcasts).toHaveLength(0);
    expect(ch.sent).toHaveLength(1);
    const reply = ch.sent[0];
    expect(reply.targets).toEqual(["webui-hiw"]);
    expect(reply.evt.type).toBe(EventType.RequestCompleted);
    expect(reply.evt.request_id).toBe("r1");
    expect(reply.evt.payload).toEqual({
      worker_id: "echo.0",
      type: "echo",
      responds_to: [{ event: "tool.invoke", desc: "Echo" }],
      publishes: [{ type: "echo.done" }],
      detail: false,
    });
  });

  it("ignores a discover without a request id", async () => {
    const ch = new FakeChannel();
    const w = makeWorker(ch);
    w.setPresence({ type: "echo" });

    expect(
      w.dispatchExtension(
        makeEvent({ type: EventType.WorkerDiscover, worker_id: "asker.0" }),
      ),
    ).toBe(true);
    await tick();
    expect(ch.sent).toHaveLength(0);
  });

  it("does not fall through to an extension registered for the event", async () => {
    const ch = new FakeChannel();
    const w = makeWorker(ch);
    const hits: string[] = [];
    w.register({ event: EventType.WorkerDiscover }, () => {
      hits.push("extension");
    });
    w.setPresence({ type: "echo" });

    w.dispatchExtension(
      makeEvent({ type: EventType.WorkerDiscover, worker_id: "asker.0", request_id: "r1" }),
    );
    await tick();

    expect(hits).toEqual([]);
    expect(ch.sent.map((s) => s.evt.type)).toEqual([EventType.RequestCompleted]);
  });
});

describe("worker.health", () => {
  const tick = () => new Promise((r) => setImmediate(r));

  it("answers a health request with request.completed + presence", async () => {
    const ch = new FakeChannel();
    const w = makeWorker(ch);
    w.setPresence({ type: "echo", description: "echoes things" });

    w.dispatchExtension(
      makeEvent({
        type: EventType.WorkerHealth,
        worker_id: "prober",
        request_id: "h1",
      }),
    );
    await tick();

    expect(ch.sent).toHaveLength(1);
    const { evt, targets } = ch.sent[0];
    expect(targets).toEqual(["prober"]);
    expect(evt.type).toBe(EventType.RequestCompleted);
    expect(evt.request_id).toBe("h1");
    expect(evt.transient).toBe(true);
    expect(evt.payload).toEqual({ type: "echo", description: "echoes things" });
  });

  it("ignores a health without a request id and its own broadcast", async () => {
    const ch = new FakeChannel();
    const w = makeWorker(ch);
    w.setPresence({ type: "echo", description: "echoes things" });

    w.dispatchExtension(
      makeEvent({ type: EventType.WorkerHealth, worker_id: "prober" }),
    );
    await tick();
    expect(ch.sent).toHaveLength(0);

    w.dispatchExtension(
      makeEvent({
        type: EventType.WorkerHealth,
        worker_id: "echo.0",
        request_id: "h2",
      }),
    );
    await tick();
    expect(ch.sent).toHaveLength(0);
  });

  it("answers a directed self-probe", async () => {
    const ch = new FakeChannel();
    const w = makeWorker(ch);
    w.setPresence({ type: "echo", description: "echoes things" });

    w.dispatchExtension(
      makeEvent({
        type: EventType.WorkerHealth,
        worker_id: "echo.0",
        target_worker_id: "echo.0",
        request_id: "h3",
      }),
    );
    await tick();
    expect(ch.sent).toHaveLength(1);
    expect(ch.sent[0].evt.type).toBe(EventType.RequestCompleted);
  });
});

describe("ready contract", () => {
  it("a registered schema (parameters + response) rides worker.ready", async () => {
    const ch = new FakeChannel();
    const w = makeWorker(ch);
    w.register(
      {
        event: "echo",
        description: "Echo a message",
        parameters: { type: "object", properties: { text: { type: "string" } } },
        response: { type: "object", properties: { echoed: { type: "string" } } },
      },
      () => {},
    );
    w.register(
      { event: "quiet", description: "no schema", internal: true },
      () => {},
    );

    const entries = w.watchEntries(false);
    expect(entries).toHaveLength(1);
    expect(entries[0]["response"]).toEqual({
      type: "object",
      properties: { echoed: { type: "string" } },
    });

    w.setPresence({ type: "echo" });
    const contract = w.contract();
    const responds = contract["responds_to"] as Record<string, unknown>[];
    expect(responds).toHaveLength(1);
    expect(responds[0]["response"]).toBeDefined();
  });
});

const tick = () => new Promise((r) => setImmediate(r));

describe("worker.readme", () => {
  it("answers with the declaration-customized guide", async () => {
    const ch = new FakeChannel();
    const w = makeWorker(ch);
    w.registerReadme("guide", () => "builtin", {
      readme: "hello {{name}}",
      name: "mcp",
    });

    const evt = makeEvent({ type: EventType.WorkerReadme, request_id: "r1" });
    expect(w.dispatchExtension(evt)).toBe(true);
    await tick();

    expect(ch.sent).toHaveLength(1);
    expect(ch.sent[0].evt.type).toBe(EventType.RequestCompleted);
    expect(ch.sent[0].evt.request_id).toBe("r1");
    expect(ch.sent[0].evt.payload["result"]).toBe("hello mcp");
  });

  it("appends, joins lists, and leaves unknown placeholders and JSON braces alone", async () => {
    const ch = new FakeChannel();
    const w = makeWorker(ch);
    w.registerReadme("guide", () => 'call { "x": 1 } and {{known}}', {
      readme_append: "extra {{tools}}",
      known: "yes",
      tools: ["a", "b"],
    });

    w.dispatchExtension(makeEvent({ type: EventType.WorkerReadme, request_id: "r1" }));
    await tick();

    expect(ch.sent[0].evt.payload["result"]).toBe(
      'call { "x": 1 } and yes\nextra a, b',
    );
  });
});

describe("worker.discover", () => {
  const discoverEvent = (
    payload: Record<string, unknown>,
    workerID = "caller.0",
  ): Event =>
    makeEvent({
      type: EventType.WorkerDiscover,
      worker_id: workerID,
      request_id: "r1",
      payload,
    });

  it("returns a thin index by default", async () => {
    const ch = new FakeChannel();
    const w = makeWorker(ch);
    w.register(
      {
        event: "spawn",
        description: "Create a new worker.",
        parameters: { type: "object", properties: { type: { type: "string" } } },
        response: { type: "string" },
      },
      () => {},
    );
    w.register({ event: "my.op", internal: true }, () => {});

    w.dispatchExtension(discoverEvent({}));
    await tick();

    const reply = ch.sent[0];
    expect(reply.evt.type).toBe(EventType.RequestCompleted);
    expect(reply.evt.payload["detail"]).toBe(false);
    expect(reply.evt.payload["responds_to"]).toEqual([
      { event: "spawn", desc: "Create a new worker." },
    ]);
  });

  it("carries schemas for a cap array", async () => {
    const ch = new FakeChannel();
    const w = makeWorker(ch);
    w.register(
      {
        event: "spawn",
        description: "Create a new worker.",
        parameters: { type: "object", properties: { type: { type: "string" } } },
        response: { type: "string" },
      },
      () => {},
    );

    w.dispatchExtension(discoverEvent({ cap: ["spawn"] }));
    await tick();

    const payload = ch.sent[0].evt.payload;
    expect(payload["detail"]).toBe(true);
    const entries = payload["responds_to"] as Record<string, unknown>[];
    expect(entries).toHaveLength(1);
    expect(entries[0]["parameters"]).toBeDefined();
    expect(entries[0]["response"]).toBeDefined();
  });

  it("returns one capability plus its note in cap mode", async () => {
    const ch = new FakeChannel();
    const w = makeWorker(ch);
    w.register({ event: "spawn", description: "Create a new worker." }, () => {});
    w.register({ event: "archive", description: "Archive a worker." }, () => {});
    w.registerCapabilityNotes({
      spawn: (params) =>
        params["worker"] === "reason" ? "# Spawn a reason worker" : "# Spawn",
    });

    w.dispatchExtension(
      discoverEvent({ cap: "spawn", params: { worker: "reason" } }),
    );
    await tick();

    const payload = ch.sent[0].evt.payload;
    expect(payload["cap"]).toEqual(["spawn"]);
    expect(payload["detail"]).toBe(true);
    const entries = payload["responds_to"] as Record<string, unknown>[];
    expect(entries).toHaveLength(1);
    expect(entries[0]["notes"]).toBe("# Spawn a reason worker");

    // A capability without a note carries no notes field.
    w.dispatchExtension(discoverEvent({ cap: "archive" }));
    await tick();
    const archive = (ch.sent[1].evt.payload["responds_to"] as Record<string, unknown>[])[0];
    expect("notes" in archive).toBe(false);
  });

  it("fails an unknown capability, naming what the worker serves", async () => {
    const ch = new FakeChannel();
    const w = makeWorker(ch);
    w.register({ event: "spawn" }, () => {});

    w.dispatchExtension(discoverEvent({ cap: "nope" }));
    await tick();

    expect(ch.sent[0].evt.type).toBe(EventType.RequestFailed);
    const error = ch.sent[0].evt.payload["error"] as string;
    expect(error).toContain('does not serve capability "nope"');
    expect(error).toContain("spawn");
  });

  it("hides internal capabilities from peers", async () => {
    const ch = new FakeChannel();
    const w = makeWorker(ch);
    w.register({ event: "my.op", internal: true }, () => {});

    w.dispatchExtension(discoverEvent({}));
    await tick();
    expect(
      (ch.sent[0].evt.payload["responds_to"] as Record<string, unknown>[]).length,
    ).toBe(0);

    w.dispatchExtension(discoverEvent({ cap: "my.op" }));
    await tick();
    expect(ch.sent[1].evt.type).toBe(EventType.RequestFailed);
  });
});

// ── Bus participation: request, subscribers, the loop ──

/** A channel whose event stream the test feeds, for exercising the loop. */
class LoopChannel extends FakeChannel {
  private controller!: ReadableStreamDefaultController<Uint8Array>;
  private readonly encoder = new TextEncoder();
  private readonly stream = new ReadableStream<Uint8Array>({
    start: (c) => {
      this.controller = c;
    },
  });

  override async *events(): AsyncIterable<Event> {
    const reader = this.stream.getReader();
    const decoder = new TextDecoder();
    let buffer = "";
    for (;;) {
      const { value, done } = await reader.read();
      if (done) return;
      buffer += decoder.decode(value, { stream: true });
      let idx: number;
      while ((idx = buffer.indexOf("\n")) >= 0) {
        const line = buffer.slice(0, idx).trim();
        buffer = buffer.slice(idx + 1);
        if (line) yield JSON.parse(line) as Event;
      }
    }
  }

  push(evt: Event): void {
    this.controller.enqueue(this.encoder.encode(`${JSON.stringify(evt)}\n`));
  }

  closeInput(): void {
    this.controller.close();
  }
}

async function waitFor<T>(what: string, probe: () => T | undefined): Promise<T> {
  const deadline = Date.now() + 2000;
  while (Date.now() < deadline) {
    const v = probe();
    if (v !== undefined) return v;
    await new Promise((r) => setTimeout(r, 5));
  }
  throw new Error(`timed out waiting for ${what}`);
}

describe("bus participation", () => {
  it("resolves a request when its reply arrives on the stream", async () => {
    const ch = new LoopChannel();
    const w = makeWorker(ch);
    await w.start();
    expect(ch.broadcasts.some((e) => e.type === EventType.WorkerReady)).toBe(true);

    const done = w.request("peer.0", makeEvent({ type: "peer.ask" }));
    const ask = await waitFor("the outbound request", () =>
      ch.sent.find((s) => s.evt.type === "peer.ask"),
    );
    expect(ask.evt.request_id).toBeTruthy();
    expect(ask.evt.trace_id).toBeTruthy();

    ch.push(
      makeEvent({
        type: EventType.RequestCompleted,
        worker_id: "peer.0",
        request_id: ask.evt.request_id,
        payload: { result: "pong" },
      }),
    );

    await expect(done).resolves.toMatchObject({ payload: { result: "pong" } });
    await w.stop();
  });

  it("rejects a request with the failed reply's message", async () => {
    const ch = new LoopChannel();
    const w = makeWorker(ch);
    await w.start();

    const done = w.request("peer.0", makeEvent({ type: "peer.ask" }));
    const ask = await waitFor("the outbound request", () =>
      ch.sent.find((s) => s.evt.type === "peer.ask"),
    );
    ch.push(
      makeEvent({
        type: EventType.RequestFailed,
        worker_id: "peer.0",
        request_id: ask.evt.request_id,
        payload: { error: "nope" },
      }),
    );

    await expect(done).rejects.toThrow("nope");
    await w.stop();
  });

  it("times out when no reply arrives", async () => {
    const ch = new LoopChannel();
    const w = makeWorker(ch);
    await w.start();
    await expect(
      w.request("peer.0", makeEvent({ type: "peer.ask" }), { timeoutMs: 20 }),
    ).rejects.toThrow(/timed out/);
    await w.stop();
  });

  it("delivers subscribed events and does not answer them as unknown tools", async () => {
    const ch = new LoopChannel();
    const w = makeWorker(ch);
    const seen: Event[] = [];
    w.onEvent((evt) => seen.push(evt), [EventType.WorkerInput]);
    await w.start();

    ch.push(
      makeEvent({
        type: EventType.WorkerInput,
        worker_id: "peer.0",
        request_id: "r1",
        payload: { content: "hi" },
      }),
    );

    const got = await waitFor("the subscription", () => seen[0]);
    expect(got.request_id).toBe("r1");
    // Give the loop a moment to (wrongly) answer, then assert it did not.
    await new Promise((r) => setTimeout(r, 20));
    expect(ch.sent.some((s) => s.evt.type === EventType.RequestFailed)).toBe(false);
    await w.stop();
  });

  it("answers a request it serves", async () => {
    const ch = new LoopChannel();
    const w = makeWorker(ch);
    w.register({ event: "tool.invoke" }, (evt) => {
      void w.replyCompleted(evt.worker_id, evt.request_id ?? "", "ok", evt.trace_id);
    });
    await w.start();

    ch.push(makeEvent({ type: "tool.invoke", request_id: "call-1" }));

    const reply = await waitFor("the tool reply", () =>
      ch.sent.find((s) => s.evt.type === EventType.RequestCompleted),
    );
    expect(reply.targets).toEqual(["caller.0"]);
    expect(reply.evt.request_id).toBe("call-1");
    await w.stop();
  });

  it("fails in-flight requests when the worker stops", async () => {
    const ch = new LoopChannel();
    const w = makeWorker(ch);
    await w.start();

    const done = w.request("peer.0", makeEvent({ type: "peer.ask" }));
    await waitFor("the outbound request", () => ch.sent.find((s) => s.evt.type === "peer.ask"));
    await w.stop();

    await expect(done).rejects.toThrow(/stopped/);
  });
});

describe("mailbox integration", () => {
  it("filters expired inbound events through the worker mailbox", async () => {
    const ch = new LoopChannel();
    const w = new BaseWorker({ id: "echo.0", channel: ch });
    const seen: Event[] = [];
    w.register({ event: "tool.invoke" }, (evt) => {
      seen.push(evt);
    });
    await w.start();

    ch.push(
      makeEvent({
        type: "tool.invoke",
        expires_at: Date.now() - 1000,
        payload: { which: "old" },
      }),
    );
    ch.push(makeEvent({ type: "tool.invoke", payload: { which: "new" } }));

    const got = await waitFor("the fresh event", () => seen[0]);
    expect(got.payload["which"]).toBe("new");
    await w.stop();
    expect(seen).toHaveLength(1);
  });
});
