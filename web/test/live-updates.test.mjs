import assert from "node:assert/strict";
import { build, stop } from "esbuild";
import { fileURLToPath } from "node:url";
import { setImmediate as settle } from "node:timers/promises";
const cases = [];
const test = (name, run) => cases.push({ name, run });

const bundle = await build({ stdin: { contents: 'export * from "./live"; export * from "./api"; export * from "./live-conversation"; export * from "./mentions";',
  resolveDir: fileURLToPath(new URL("../src", import.meta.url)), loader: "ts" }, bundle: true, write: false, format: "esm", platform: "browser" });
stop();
const { LiveClient, ApiError, loadDiscussion, loadSession, readMentions, activeMention } = await import(`data:text/javascript;base64,${Buffer.from(bundle.outputFiles[0].text).toString("base64")}`);
for (const name of ["document", "window", "location", "EventSource"])
  if (!(name in globalThis)) Object.defineProperty(globalThis, name, { value: undefined, configurable: true, writable: true });

class Stream extends EventTarget {
  static instances = [];
  closed = false;
  constructor() { super(); Stream.instances.push(this); }
  close() { this.closed = true; }
  open() { this.onopen?.(); }
  message(value) { this.onmessage?.({ data: JSON.stringify(value) }); }
  event(type, value = {}) { this.dispatchEvent(new MessageEvent(type, { data: JSON.stringify(value) })); }
}
function environment(t) {
  const document = Object.assign(new EventTarget(), { visibilityState: "visible", cookie: "" });
  t.mock.property(globalThis, "document", document);
  t.mock.property(globalThis, "window", new EventTarget());
  t.mock.property(globalThis, "location", { origin: "https://relay.test" });
  t.mock.property(globalThis, "navigator", { onLine: true });
  t.mock.property(globalThis, "EventSource", Stream);
  Stream.instances = [];
  let now = 0, id = 0;
  const timers = new Map();
  t.mock.method(Date, "now", () => now);
  t.mock.method(globalThis, "setTimeout", (callback, delay = 0) => { timers.set(++id, { callback, due: now + delay }); return id; });
  t.mock.method(globalThis, "clearTimeout", id => timers.delete(id));
  return { document, async tick(ms) {
    const target = now + ms;
    while (true) {
      const entry = [...timers.entries()].sort((a, b) => a[1].due - b[1].due)[0];
      if (!entry || entry[1].due > target) break;
      now = entry[1].due; timers.delete(entry[0]); entry[1].callback(); await settle();
    }
    now = target; await settle();
  } };
}

test("24 hours visible: one shared read per minute; 24 hours hidden: zero reads and zero streams", async t => {
  const { document, tick } = environment(t);
  let reads = 0, states = 0;
  const client = new LiveClient(() => states++, () => {}), stop = client.start();
  const resource = client.resource("/api/conversations/c/session", async () => ++reads, true, ["conversation:c"]);
  const unsubscribe = resource.subscribe(() => {}), unsubscribe2 = resource.subscribe(() => {});
  Stream.instances[0].open(); Stream.instances[0].message({ revision: 1 });
  await tick(0);
  for (let i = 0; i < 24 * 60 * 3; i++) {
    await tick(20_000);
    Stream.instances[0].event("heartbeat");
    Stream.instances[0].message({ revision: 1 }); // repeated legacy revision is also harmless
  }
  assert.equal(reads, 1441);
  assert.equal(states, 0);
  assert.equal(Stream.instances.length, 1);
  document.visibilityState = "hidden"; document.dispatchEvent(new Event("visibilitychange"));
  await tick(24 * 60 * 60_000);
  assert.equal(reads, 1441);
  assert.equal(Stream.instances[0].closed, true);
  assert.equal(Stream.instances.length, 1);
  document.visibilityState = "visible"; document.dispatchEvent(new Event("visibilitychange"));
  Stream.instances[1].open();
  await tick(0);
  assert.equal(reads, 1442);
  unsubscribe(); unsubscribe2(); stop();
});

test("event bursts coalesce, updates during a read are not lost, and hidden stale responses cannot win", async t => {
  const { document, tick } = environment(t);
  const client = new LiveClient(() => {}, () => {});
  const stop = client.start();
  let resolve, reads = 0, signal;
  const resource = client.resource("session", current => { reads++; signal = current; return new Promise(r => { resolve = r; }); }, true, ["session:s"]);
  const off = resource.subscribe(() => {});
  await tick(0);
  for (let i = 0; i < 20; i++) client.invalidate({ topics: ["session:s"] });
  resolve("first"); await settle(); await tick(1000);
  assert.equal(reads, 2);
  document.visibilityState = "hidden"; document.dispatchEvent(new Event("visibilitychange"));
  assert.equal(signal.aborted, true);
  resolve("stale"); await settle();
  assert.equal(resource.snapshot.data, "first");
  off(); stop();
});

test("HTTP errors back off and authorization errors stop automatic retries", async t => {
  const { tick } = environment(t);
  t.mock.method(Math, "random", () => 0);
  const client = new LiveClient(() => {}, () => {});
  let reads = 0;
  const resource = client.resource("errors", async () => { reads++; throw new ApiError("unavailable", reads < 3 ? 503 : 403); }, true, []);
  const off = resource.subscribe(() => {});
  await tick(0); assert.equal(reads, 1);
  await tick(999); assert.equal(reads, 1);
  await tick(1); assert.equal(reads, 2);
  await tick(1999); assert.equal(reads, 2);
  await tick(1); assert.equal(reads, 3);
  await tick(60 * 60_000); assert.equal(reads, 3);
  resource.refresh(); await tick(150); assert.equal(reads, 4);
  off();
});

test("SSE reconnect backs off even when a proxy repeatedly opens then drops the stream", async t => {
  const { tick } = environment(t);
  t.mock.method(Math, "random", () => 0);
  const client = new LiveClient(() => {}, () => {}), stop = client.start();
  Stream.instances[0].open(); Stream.instances[0].onerror();
  await tick(999); assert.equal(Stream.instances.length, 1);
  await tick(1); assert.equal(Stream.instances.length, 2);
  Stream.instances[1].open(); Stream.instances[1].onerror();
  await tick(1999); assert.equal(Stream.instances.length, 2);
  await tick(1); assert.equal(Stream.instances.length, 3);
  stop();
});

test("authorized changes recover an unavailable resource, and mutation results survive an older read", async t => {
  const { tick } = environment(t);
  const client = new LiveClient(() => {}, () => {});
  let available = false, resolve;
  const resource = client.resource("resource", async () => {
    if (!available) throw new ApiError("missing", 404);
    return new Promise(done => { resolve = done; });
  }, true, ["conversation:c"]);
  const off = resource.subscribe(() => {});
  await tick(0);
  assert.equal(resource.snapshot.data, undefined);
  available = true;
  client.invalidate({ topics: ["conversation:c"] });
  await tick(1000);
  resource.replace("mutation result");
  resolve("older read"); await settle();
  assert.equal(resource.snapshot.data, "mutation result");
  off();
});

test("discussion cursors preserve history, refresh pending receipts, and fetch group replies once per cycle", async t => {
  environment(t);
  const calls = [], signal = new AbortController().signal;
  const old = { id: "old", sequence: 1, effect: "assistant", runtimeDelivery: { state: "delivered" } };
  const complete = { id: "complete", sequence: 2, effect: "assistant", runtimeDelivery: { state: "processed" } };
  const page = { messages: [{ id: "new", sequence: 3, effect: "discussion_only" }], next: 3, hasMore: false,
    updates: [{ ...old, runtimeDelivery: { state: "processed" } }], replies: [{ id: "reply" }], repliesStatus: "available" };
  t.mock.method(globalThis, "fetch", async path => { calls.push(new URL(path, location.origin)); return new Response(JSON.stringify(page)); });
  const result = await loadDiscussion("/api/conversations/c", signal, { messages: [old, complete], next: 2, replies: [], repliesStatus: "" });
  assert.equal(calls[0].searchParams.get("after"), "2");
  assert.deepEqual(calls[0].searchParams.getAll("refresh"), ["old"]);
  assert.deepEqual(result.messages.map(m => m.id), ["old", "complete", "new"]);
  assert.equal(result.messages[0].runtimeDelivery.state, "processed");
  calls.length = 0;
  await loadDiscussion("/api/conversations/c", signal, result);
  assert.equal(calls[0].searchParams.get("after"), "3");
  assert.deepEqual(calls[0].searchParams.getAll("refresh"), []);
  page.hasMore = true;
  await assert.rejects(() => loadDiscussion("/api/conversations/c", signal, result), /游标未前进/);
});

test("native session cursors drain pages and restart only when the authoritative session changes", async t => {
  environment(t);
  const calls = [], signal = new AbortController().signal;
  t.mock.method(globalThis, "fetch", async path => {
    const after = Number(new URL(path, location.origin).searchParams.get("after")); calls.push(after);
    return new Response(JSON.stringify({ sessionId: "new", events: after === -1 ? [{ seq: 1 }] : [], facts: [], nextAfter: 1, hasMore: false }));
  });
  const result = await loadSession("/api/conversations/c/session", signal, { sessionId: "old", nextAfter: 80, events: [{ seq: 80 }], facts: [] });
  assert.deepEqual(calls, [80, -1]);
  assert.deepEqual(result.events, [{ seq: 1 }]);
});

test("inline mentions match complete members, clear with the text, and exclude code, emails and links", async () => {
  assert.deepEqual(readMentions("@member 请看 @owner，@member", ["owner", "member"]), { ids: ["member", "owner"], all: false });
  assert.deepEqual(readMentions("test@member.example https://host/@owner `@member` ```\n@owner\n``` \\@owner @unknown", ["owner", "member"]), { ids: [], all: false });
  assert.deepEqual(readMentions("@全体成员 请看", ["member"]), { ids: [], all: true });
  assert.deepEqual(readMentions("@all", ["member"]), { ids: [], all: true });
  assert.deepEqual(readMentions("@all", ["all"]), { ids: ["all"], all: false });
  assert.deepEqual(readMentions("请@张三 看 @Jane Doe", ["张三", "Jane Doe"]), { ids: ["张三", "Jane Doe"], all: false });
  assert.deepEqual(readMentions("@member-extra", ["member", "member-extra"]), { ids: ["member-extra"], all: false });
  assert.deepEqual(readMentions("已经删除提及", ["member"]), { ids: [], all: false });
  assert.deepEqual(activeMention("请 @me", 5), { start: 2, query: "me" });
  assert.equal(activeMention("email@me", 8), undefined);
  assert.equal(activeMention("`@me", 4), undefined);
  assert.equal(activeMention("@member ", 8), undefined);
});

for (const { name, run } of cases) {
  const restore = [];
  const replace = (object, key, value) => {
    const descriptor = Object.getOwnPropertyDescriptor(object, key);
    restore.push(() => descriptor ? Object.defineProperty(object, key, descriptor) : delete object[key]);
    Object.defineProperty(object, key, { value, configurable: true, writable: true });
  };
  try { await run({ mock: { property: replace, method: replace } }); console.log(`PASS ${name}`); }
  finally { for (const reset of restore.reverse()) reset(); }
}
