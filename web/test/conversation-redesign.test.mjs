import test, { after } from "node:test";
import assert from "node:assert/strict";
import { mkdtemp, rm } from "node:fs/promises";
import { fileURLToPath, pathToFileURL } from "node:url";
import { join } from "node:path";
import { setImmediate as settle } from "node:timers/promises";
import { build, stop } from "esbuild";
import { JSDOM } from "jsdom";

const root = fileURLToPath(new URL("..", import.meta.url));
const temporary = await mkdtemp(join(root, ".redesign-test-"));
const dom = new JSDOM("<!doctype html><html><body></body></html>", {
  url: "https://relay.test/",
  pretendToBeVisual: true,
});
for (const key of [
  "window",
  "document",
  "HTMLElement",
  "HTMLButtonElement",
  "Element",
  "Node",
  "Event",
  "CustomEvent",
  "MessageEvent",
  "MouseEvent",
  "KeyboardEvent",
  "Document",
  "DocumentFragment",
]) {
  Object.defineProperty(globalThis, key, {
    configurable: true,
    value: dom.window[key],
  });
}
if (!("EventSource" in globalThis)) {
  Object.defineProperty(globalThis, "EventSource", {
    configurable: true,
    writable: true,
    value: undefined,
  });
}
Object.defineProperty(globalThis, "navigator", {
  configurable: true,
  writable: true,
  value: { userAgent: dom.window.navigator.userAgent, onLine: true },
});
Object.defineProperty(document, "hidden", {
  configurable: true,
  writable: true,
  value: false,
});
globalThis.getComputedStyle = dom.window.getComputedStyle.bind(dom.window);
globalThis.IS_REACT_ACT_ENVIRONMENT = true;
globalThis.ResizeObserver = class {
  observe() {}
  unobserve() {}
  disconnect() {}
};

await build({
  stdin: {
    contents: `
      export * from "./SessionQueue";
      export * from "./useSessionStream";
      export * from "./LiveTail";
      export * from "./AgentActivity";
    `,
    resolveDir: join(root, "src"),
    loader: "tsx",
  },
  outfile: join(temporary, "redesign.mjs"),
  bundle: true,
  packages: "external",
  platform: "node",
  format: "esm",
  loader: { ".css": "empty" },
});
stop();

const React = await import("react");
const { render, screen, fireEvent, cleanup, act } = await import(
  "@testing-library/react"
);
const {
  resolvePendingInputs,
  performQueueAction,
  useSessionStream,
  LiveTail,
  TeamPanel,
  toolActivitySummary,
} = await import(pathToFileURL(join(temporary, "redesign.mjs")));

after(async () => {
  cleanup();
  dom.window.close();
  await rm(temporary, { recursive: true, force: true });
});

class MockEventSource extends EventTarget {
  static CONNECTING = 0;
  static OPEN = 1;
  static CLOSED = 2;
  static instances = [];
  readyState = 1;
  closed = false;
  constructor(url) {
    super();
    this.url = url;
    MockEventSource.instances.push(this);
  }
  close() {
    this.readyState = 2;
    this.closed = true;
  }
  emitOpen() {
    this.onopen?.();
  }
  emitError(readyState = 2) {
    this.readyState = readyState;
    this.onerror?.();
  }
  emitMessage(value, lastEventId = "") {
    this.onmessage?.({ data: JSON.stringify(value), lastEventId });
  }
}

function installClockAndDom(t, { probeStatus = 503 } = {}) {
  MockEventSource.instances = [];
  let currentProbeStatus = probeStatus;
  t.mock.property(globalThis, "EventSource", MockEventSource);
  t.mock.property(document, "hidden", false);
  t.mock.property(navigator, "onLine", true);
  let now = 1_700_000_000_000;
  let nextId = 0;
  const timers = new Map();
  const intervals = new Set();
  t.mock.method(Date, "now", () => now);
  t.mock.method(globalThis, "setTimeout", (cb, ms = 0) => {
    const id = ++nextId;
    timers.set(id, { cb, due: now + ms, interval: 0 });
    return id;
  });
  t.mock.method(globalThis, "clearTimeout", (id) => {
    timers.delete(id);
  });
  t.mock.method(globalThis, "setInterval", (cb, ms = 0) => {
    const id = ++nextId;
    intervals.add(id);
    timers.set(id, { cb, due: now + ms, interval: ms });
    return id;
  });
  t.mock.method(globalThis, "clearInterval", (id) => {
    intervals.delete(id);
    timers.delete(id);
  });
  const fetchCalls = [];
  t.mock.method(globalThis, "fetch", async (url, init) => {
    fetchCalls.push({ url: String(url), init });
    return new Response("{}", {
      status: currentProbeStatus,
      headers: { "Content-Type": "application/json" },
    });
  });
  async function tick(ms) {
    const target = now + ms;
    while (true) {
      const next = [...timers.entries()].sort((a, b) => a[1].due - b[1].due)[0];
      if (!next || next[1].due > target) break;
      const [id, entry] = next;
      now = entry.due;
      if (entry.interval > 0 && intervals.has(id)) {
        timers.set(id, { ...entry, due: now + entry.interval });
      } else {
        timers.delete(id);
      }
      await act(async () => {
        entry.cb();
        await settle();
      });
    }
    now = target;
    await act(async () => {
      await settle();
    });
  }
  return {
    tick,
    fetchCalls,
    getNow: () => now,
    setProbeStatus: (s) => {
      currentProbeStatus = s;
    },
  };
}

test("resolvePendingInputs distinguishes unknown vs human_input queues and performQueueAction posts payload", async (t) => {
  const unknown = resolvePendingInputs(undefined);
  assert.equal(unknown.known, false);
  assert.deepEqual(unknown.items, []);

  const parsed = resolvePendingInputs({
    "next-step": [
      {
        id: "internal",
        content: [
          {
            type: "text",
            text: JSON.stringify({ kind: "project_reply", text: "ignore" }),
          },
        ],
      },
      {
        id: "dsh-superagent:req-1",
        content: [
          {
            type: "text",
            text: JSON.stringify({
              kind: "human_input",
              request_id: "req-1",
              text: "先查这个",
              channel: "web",
            }),
          },
        ],
      },
    ],
    "next-turn": [
      {
        id: "dsh-superagent:req-2",
        content: [
          {
            type: "text",
            text: JSON.stringify({
              kind: "human_input",
              request_id: "req-2",
              text: "来自钉钉补充",
              channel: "im",
            }),
          },
        ],
      },
    ],
    otherQueue: [
      {
        id: "ignored",
        content: [
          {
            type: "text",
            text: JSON.stringify({
              kind: "human_input",
              request_id: "req-3",
              text: "skip",
            }),
          },
        ],
      },
    ],
  });

  assert.equal(parsed.known, true);
  assert.equal(parsed.items.length, 2);
  assert.equal(parsed.byRequestId.get("req-1")?.kind, "next-step");
  assert.equal(parsed.byRequestId.get("req-2")?.channel, "im");

  let posted;
  t.mock.method(globalThis, "fetch", async (url, init) => {
    posted = { url: String(url), method: init.method, body: JSON.parse(init.body) };
    return new Response(JSON.stringify({ accepted: true }), {
      status: 200,
      headers: { "Content-Type": "application/json" },
    });
  });
  await performQueueAction(
    "/api/conversations/c1/queue",
    parsed.items[0].item,
    "edit",
    "改一下内容",
  );
  assert.deepEqual(posted, {
    url: "/api/conversations/c1/queue",
    method: "POST",
    body: {
      itemId: "dsh-superagent:req-1",
      action: "edit",
      text: "改一下内容",
    },
  });
});

test("useSessionStream stays idle without sessionId and handles backoff, probes, stall, offline and terminal statuses", async (t) => {
  const { tick, fetchCalls, setProbeStatus } = installClockAndDom(t, { probeStatus: 503 });
  let latest;
  function Probe({ id }) {
    latest = useSessionStream(id);
    return null;
  }

  const view = render(React.createElement(Probe, { id: undefined }));
  assert.equal(latest.link, "idle");
  assert.equal(MockEventSource.instances.length, 0);

  view.rerender(React.createElement(Probe, { id: "sess-backoff" }));
  assert.equal(MockEventSource.instances.length, 1);
  assert.equal(MockEventSource.instances[0].url, "/api/sessions/sess-backoff/follow");

  await act(async () => {
    MockEventSource.instances[0].emitOpen();
    MockEventSource.instances[0].emitMessage(
      { type: "status", running: true, children: [], projections: {} },
      "14",
    );
  });
  assert.equal(latest.link, "live");
  assert.equal(latest.running, true);

  // Simulate fatal disconnect (CLOSED) -> probes /events?limit=1 -> 503 -> 1s backoff -> reopens with ?after=14
  await act(async () => {
    MockEventSource.instances[0].emitError(MockEventSource.CLOSED);
    await settle();
  });
  assert.equal(latest.link, "retrying");
  assert.equal(fetchCalls.length, 1);
  assert.equal(fetchCalls[0].url, "/api/sessions/sess-backoff/events?limit=1");
  await tick(900);
  assert.equal(MockEventSource.instances.length, 1);
  await tick(100);
  assert.equal(MockEventSource.instances.length, 2);
  assert.equal(
    MockEventSource.instances[1].url,
    "/api/sessions/sess-backoff/follow?after=14",
  );

  // Stall watchdog triggers after 15s without frames
  await tick(15_000);
  assert.equal(latest.link, "retrying");
  assert.equal(fetchCalls.length, 2);
  await tick(2_000);
  assert.equal(MockEventSource.instances.length, 3);

  // Offline / online transitions
  navigator.onLine = false;
  await act(async () => {
    window.dispatchEvent(new window.Event("offline"));
  });
  assert.equal(latest.offline, true);
  assert.equal(latest.link, "retrying");
  navigator.onLine = true;
  await act(async () => {
    window.dispatchEvent(new window.Event("online"));
  });
  assert.equal(latest.offline, false);
  assert.equal(MockEventSource.instances.length, 4);

  view.unmount();
  await tick(0);

  // Terminal 403 / 401 / 404 probe
  for (const [id, status, expectedReason] of [
    ["sess-403", 403, "forbidden"],
    ["sess-401", 401, "unauthorized"],
    ["sess-404", 404, "not_found"],
  ]) {
    MockEventSource.instances = [];
    setProbeStatus(status);
    const termView = render(React.createElement(Probe, { id }));
    const es = MockEventSource.instances[0];
    await act(async () => {
      es.emitError(MockEventSource.CLOSED);
      await settle();
    });
    assert.equal(latest.link, "ended");
    assert.equal(latest.endedReason, expectedReason);
    assert.equal(latest.events.length, 0);
    await tick(10_000);
    assert.equal(MockEventSource.instances.length, 1);
    termView.unmount();
    await tick(0);
  }
});

test("LiveTail enforces status priority, minute counter, 20s stale gate + dismiss, and coarse aria-live announcements", async (t) => {
  const { tick, getNow } = installClockAndDom(t);
  let refreshed = 0;
  const props = {
    running: true,
    stopping: false,
    events: [
      { seq: 1, time: getNow(), type: "turn/start", data: {} },
      { seq: 2, time: getNow(), type: "tool/call", data: { callId: "c1", name: "bash", arguments: JSON.stringify({ command: "npm test" }) } },
    ],
    live: { attempt: "a1", content: [{ type: "text", text: "草稿" }] },
    children: [{ id: "ch1", label: "审计", mode: "continuable", activity: "running" }],
    link: "live",
    offline: false,
    hasActiveWork: true,
    lastFrameAt: getNow(),
    onRefresh: () => {
      refreshed += 1;
    },
  };

  const view = render(React.createElement(LiveTail, props));
  assert.match(document.body.textContent, /正在运行命令 · npm test · 1 位队友在工作/);
  const announcer = document.querySelector(".sr-only[aria-live='polite']");
  assert.ok(announcer);

  // Higher priority: retry beats tool call; compaction beats retry; stopping beats all
  view.rerender(
    React.createElement(LiveTail, {
      ...props,
      events: [
        ...props.events,
        { seq: 3, time: getNow(), type: "llm/retry", data: { retry: 2 } },
      ],
    }),
  );
  assert.match(document.body.textContent, /模型请求失败，正在自动重试（第 2 次）/);

  view.rerender(
    React.createElement(LiveTail, {
      ...props,
      events: [
        ...props.events,
        { seq: 3, time: getNow(), type: "compaction/start", data: { compactionId: "cmp1" } },
      ],
    }),
  );
  assert.match(document.body.textContent, /正在整理上下文/);

  view.rerender(
    React.createElement(LiveTail, {
      ...props,
      stopping: true,
    }),
  );
  assert.match(document.body.textContent, /正在停止，等当前命令收尾…/);

  // Turn older than 60s appends minute counter
  view.rerender(
    React.createElement(LiveTail, {
      ...props,
      stopping: false,
      events: [{ seq: 1, time: getNow() - 125_000, type: "turn/start", data: {} }],
      live: undefined,
      children: [],
    }),
  );
  assert.match(document.body.textContent, /正在思考 · 2 分钟/);

  // Disconnecting suppresses warning before 20s and shows after 20s; dismiss hides it
  const disconnectAt = getNow();
  view.rerender(
    React.createElement(LiveTail, {
      ...props,
      lastFrameAt: disconnectAt - 1000,
      link: "retrying",
      offline: false,
      hasActiveWork: true,
    }),
  );
  assert.doesNotMatch(document.body.textContent, /实时更新中断/);
  await tick(19_500);
  assert.doesNotMatch(document.body.textContent, /实时更新中断/);
  await tick(500);
  assert.match(document.body.textContent, /实时更新中断 · 显示的是/);

  fireEvent.click(screen.getByRole("button", { name: "刷新" }));
  assert.equal(refreshed, 1);

  fireEvent.click(screen.getByRole("button", { name: "关闭此提示" }));
  assert.doesNotMatch(document.body.textContent, /实时更新中断/);

  // Re-establish live, then complete turn -> polite announcer emits "已完成"
  view.rerender(
    React.createElement(LiveTail, {
      ...props,
      running: true,
      link: "live",
      hasActiveWork: true,
    }),
  );
  view.rerender(
    React.createElement(LiveTail, {
      ...props,
      running: false,
      link: "live",
      hasActiveWork: false,
      events: [
        ...props.events,
        { seq: 10, time: getNow(), type: "turn/end", data: { reason: "completed" } },
      ],
    }),
  );
  assert.equal(announcer.textContent, "已完成");

  // Ended terminal notice hides refresh button
  view.rerender(
    React.createElement(LiveTail, {
      ...props,
      running: false,
      link: "ended",
      endedReason: "unauthorized",
      hasActiveWork: false,
    }),
  );
  assert.match(document.body.textContent, /登录状态已失效，无法继续接收更新/);
  assert.equal(screen.queryByRole("button", { name: "刷新" }), null);

  view.unmount();
  await tick(0);
});

test("toolActivitySummary and TeamPanel copy match redesign rules", () => {
  assert.equal(
    toolActivitySummary({
      seq: 1,
      time: 1,
      type: "tool/call",
      data: { name: "read_file", arguments: JSON.stringify({ file_path: "src/app.ts" }) },
    }).activeText,
    "正在读取 · src/app.ts",
  );
  assert.equal(
    toolActivitySummary({
      seq: 2,
      time: 2,
      type: "tool/call",
      data: { name: "grep_search", arguments: JSON.stringify({ pattern: "TODO" }) },
    }).activeText,
    "正在检索 · TODO",
  );

  const emptyView = render(
    React.createElement(TeamPanel, {
      session: { sessionId: "s", events: [], facts: [], children: [] },
      onSelect: () => {},
    }),
  );
  assert.equal(emptyView.container.textContent, "");
  emptyView.unmount();

  const teamView = render(
    React.createElement(TeamPanel, {
      session: {
        sessionId: "s",
        events: [],
        facts: [],
        children: [
          { id: "c1", label: "检查存储", mode: "continuable", activity: "running" },
          { id: "c2", label: "梳理文档", mode: "continuable", activity: "idle" },
        ],
      },
      onSelect: () => {},
    }),
  );
  assert.ok(teamView.getByRole("button", { name: /队友 · 1 位在工作/ }));
  teamView.unmount();
});
