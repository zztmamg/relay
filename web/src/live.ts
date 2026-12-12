import { ApiError } from "./api";

export type ResourceChange = { topics?: string[]; projects?: string[] };
export type Snapshot<T> = { data?: T; error: string; loading: boolean };
export type Loader<T> = (signal: AbortSignal, previous?: T) => Promise<T>;
const FALLBACK_MS = 60_000;

export function resourceTopics(url: string): string[] {
  const path = new URL(url, location.origin).pathname.split("/").filter(Boolean).map(decodeURIComponent);
  if (path[1] === "superagent") path.splice(1, 1);
  const kind = path[1], id = path[2];
  if (kind === "workspaces") return id ? [`workspace:${id}`] : ["workspaces"];
  if (kind === "projects") return id ? [`project:${id}`] : ["projects"];
  if (kind === "conversations") return [`conversation:${id}`];
  if (kind === "sessions") return [`session:${id}`];
  if (kind === "nodes") return id ? [`node:${id}`, "nodes"] : ["nodes"];
  if (kind === "chats") return ["chats"];
  return [kind || "state"];
}

/** One read per resource, regardless of how many components display it. */
export class LiveResource<T> {
  snapshot: Snapshot<T> = { error: "", loading: false };
  readonly listeners = new Set<() => void>();
  private controller?: AbortController;
  private timer?: ReturnType<typeof setTimeout>;
  private due = Infinity;
  private dirty = true;
  private failures = 0;
  private blocked = false;
  private lastUsed = Date.now();
  private lastStarted = -Infinity;
  readonly topics: Set<string>;
  constructor(readonly client: LiveClient, readonly key: string, private loader: Loader<T>, readonly fallback: boolean, topics: string[]) {
    this.topics = new Set(topics);
  }
  getSnapshot = () => this.snapshot;
  subscribe = (listener: () => void) => {
    this.listeners.add(listener);
    this.lastUsed = Date.now();
    if (this.listeners.size === 1) this.resume();
    else if (this.dirty || this.snapshot.data === undefined) this.schedule(0);
    else if (this.fallback) this.schedule(FALLBACK_MS);
    return () => {
      this.listeners.delete(listener);
      if (!this.listeners.size) this.pause();
    };
  };
  private publish(value: Snapshot<T>) {
    this.snapshot = value;
    this.listeners.forEach(listener => listener());
  }
  replace = (data: T) => {
    this.pause(); // A read begun before a successful mutation cannot overwrite it.
    this.dirty = false;
    this.publish({ data, error: "", loading: false });
    if (this.fallback) this.schedule(FALLBACK_MS);
  };
  refresh = () => {
    this.blocked = false;
    this.failures = 0;
    this.dirty = true;
    this.schedule(0);
  };
  invalidate() {
    this.dirty = true;
    // An authorized server hint can reveal a newly created/restored resource;
    // terminal HTTP errors still have no timer-driven retry.
    this.blocked = false;
    this.schedule(this.failures ? Math.min(FALLBACK_MS, 1000 * 2 ** Math.min(this.failures - 1, 6)) : 150);
  }
  resume() {
    this.blocked = false;
    this.failures = 0;
    this.dirty = true;
    this.schedule(0);
  }
  pause() {
    clearTimeout(this.timer);
    this.timer = undefined;
    this.due = Infinity;
    if (this.controller) {
      this.controller.abort();
      this.controller = undefined;
      this.dirty = true;
    }
    if (this.snapshot.loading) this.publish({ ...this.snapshot, loading: false });
  }
  unused() { return !this.listeners.size && Date.now() - this.lastUsed > 5 * 60_000; }
  private schedule(delay: number) {
    if (!this.client.active || !this.listeners.size || this.controller || this.blocked) return;
    if (delay === 150) delay = Math.max(delay, 1000 - (Date.now() - this.lastStarted));
    if (this.timer && this.due <= Date.now() + delay) return;
    clearTimeout(this.timer);
    this.due = Date.now() + delay;
    this.timer = setTimeout(() => { this.timer = undefined; this.due = Infinity; void this.load(); }, delay);
  }
  private async load() {
    if (!this.client.active || !this.listeners.size || this.controller) return;
    const controller = new AbortController();
    this.controller = controller;
    this.lastStarted = Date.now();
    this.dirty = false;
    this.publish({ ...this.snapshot, loading: true });
    try {
      const data = await this.loader(controller.signal, this.snapshot.data);
      if (controller.signal.aborted) return;
      this.failures = 0;
      this.publish({ data, error: "", loading: false });
    } catch (error) {
      if (controller.signal.aborted) return;
      this.failures++;
      this.blocked = error instanceof ApiError && [401, 403, 404].includes(error.status);
      this.publish({ data: this.blocked ? undefined : this.snapshot.data,
        error: error instanceof Error ? error.message : "读取失败，请重试", loading: false });
    } finally {
      if (this.controller === controller) {
        this.controller = undefined;
        if (!controller.signal.aborted && !this.blocked) {
          if (this.failures) this.schedule(Math.min(FALLBACK_MS, 1000 * 2 ** Math.min(this.failures - 1, 6)) * (1 + Math.random() * .2));
          else if (this.dirty) this.schedule(150);
          else if (this.fallback) this.schedule(FALLBACK_MS);
        }
      }
    }
  }
}

/** The stream carries invalidation hints; HTTP and native session cursors remain authoritative. */
export class LiveClient {
  readonly resources = new Map<string, LiveResource<unknown>>();
  private stream?: EventSource;
  private reconnect?: ReturnType<typeof setTimeout>;
  private watchdog?: ReturnType<typeof setTimeout>;
  private stateFallback?: ReturnType<typeof setTimeout>;
  private attempts = 0;
  private started = false;
  private connectedOnce = false;
  private resumed = false;
  private lastRevision = -1;
  active = document.visibilityState !== "hidden" && navigator.onLine !== false;
  constructor(private onState: () => void, private onConnection: (live: boolean) => void, revision = -1) { this.lastRevision = revision; }
  resource<T>(key: string, loader: Loader<T>, fallback: boolean, topics: string[]) {
    for (const [id, item] of this.resources) if (item.unused()) this.resources.delete(id);
    let item = this.resources.get(key) as LiveResource<T> | undefined;
    if (!item) {
      item = new LiveResource(this, key, loader, fallback, topics);
      this.resources.set(key, item as LiveResource<unknown>);
    }
    topics.forEach(topic => item!.topics.add(topic));
    return item;
  }
  invalidate(change?: ResourceChange) {
    const topics = new Set([...(change?.topics || []), ...(change?.projects || []).map(id => `project:${id}`)]);
    this.resources.forEach(item => {
      if (!change || topics.has("*") || [...item.topics].some(topic => topics.has(topic))) item.invalidate();
    });
  }
  start() {
    this.started = true;
    document.addEventListener("visibilitychange", this.visibility);
    window.addEventListener("online", this.visibility);
    window.addEventListener("offline", this.visibility);
    this.visibility();
    return () => {
      this.started = false;
      document.removeEventListener("visibilitychange", this.visibility);
      window.removeEventListener("online", this.visibility);
      window.removeEventListener("offline", this.visibility);
      this.disconnect();
      clearTimeout(this.stateFallback);
      this.stateFallback = undefined;
      this.resources.forEach(item => item.pause());
    };
  }
  private visibility = () => {
    const active = document.visibilityState !== "hidden" && navigator.onLine !== false;
    const changed = active !== this.active;
    this.active = active;
    if (!active) {
      this.disconnect();
      clearTimeout(this.stateFallback);
      this.stateFallback = undefined;
      this.resources.forEach(item => item.pause());
    } else {
      if (changed) {
        this.resources.forEach(item => item.resume());
        this.onState();
        this.resumed = true;
      }
      this.connect();
    }
  };
  private disconnect() {
    clearTimeout(this.reconnect);
    clearTimeout(this.watchdog);
    this.reconnect = undefined;
    this.stream?.close();
    this.stream = undefined;
  }
  private keepAlive = () => {
    clearTimeout(this.watchdog);
    this.watchdog = setTimeout(() => this.failed(), 55_000);
  };
  private failed() {
    this.disconnect();
    this.onConnection(false);
    if (!this.active || !this.started) return;
    this.reconcileState();
    const delay = Math.min(30_000, 1000 * 2 ** Math.min(this.attempts++, 5)) * (1 + Math.random() * .2);
    this.reconnect = setTimeout(() => { this.reconnect = undefined; this.connect(); }, delay);
  }
  private reconcileState() {
    if (this.stateFallback) return;
    this.stateFallback = setTimeout(() => {
      this.stateFallback = undefined;
      if (this.active && this.started) { this.onState(); this.reconcileState(); }
    }, FALLBACK_MS);
  }
  private connect() {
    if (this.stream || this.reconnect || !this.started || !this.active) return;
    const stream = new EventSource("/api/events");
    this.stream = stream;
    stream.onopen = () => {
      if (this.stream !== stream) return;
      this.onConnection(true);
      clearTimeout(this.stateFallback);
      this.stateFallback = undefined;
      this.keepAlive();
      this.invalidate(); // Repair the snapshot/subscribe race on the first connection too.
      if (this.connectedOnce && !this.resumed) {
        this.onState();
      }
      this.resumed = false;
      this.connectedOnce = true;
    };
    stream.onmessage = event => {
      if (this.stream !== stream) return;
      this.keepAlive();
      this.attempts = 0;
      try {
        const value = JSON.parse(event.data) as { revision: number; state?: boolean };
        // The first snapshot has already been fetched by App. Legacy servers
        // send only revisions; repeated heartbeats must not cause HTTP reads.
        if (value.state === true || value.state === undefined && this.lastRevision >= 0 && value.revision > this.lastRevision) this.onState();
        this.lastRevision = value.revision;
      } catch { /* A malformed hint is repaired by the next read/reconnect. */ }
    };
    stream.addEventListener("heartbeat", () => { if (this.stream === stream) { this.keepAlive(); this.attempts = 0; } });
    stream.addEventListener("resources", event => {
      if (this.stream !== stream) return;
      this.keepAlive();
      try { this.invalidate(JSON.parse((event as MessageEvent).data)); } catch { this.invalidate(); }
    });
    stream.onerror = () => { if (this.stream === stream) this.failed(); };
  }
}
