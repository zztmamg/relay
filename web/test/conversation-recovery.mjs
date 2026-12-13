import assert from "node:assert/strict";
import { fileURLToPath } from "node:url";
import { build, stop } from "esbuild";
import { chromium } from "@playwright/test";
import { browserOptions } from "./browser-options.mjs";

// Use the real conversation, resource cache and reconnect timers. Only the
// two transports are simulated, so the tests require no account or runtime.
const bundle = await build({
  stdin: {
    resolveDir: fileURLToPath(new URL("../src", import.meta.url)),
    loader: "tsx",
    contents: `
      import { createRoot } from "react-dom/client";
      import { ProductConversation } from "./ProductConversation";
      import { LiveUpdates } from "./LiveUpdates";
      import "./ui/theme.css";
      import "./product.css";
      const kind = location.search.slice(1);
      const conversation = { id: "c", kind, sessionId: "s", projectId: kind === "project_assistant" ? "p" : undefined };
      createRoot(document.getElementById("root")).render(
        <LiveUpdates revision={1} onState={()=>{}} onConnection={()=>{}}>
          <ProductConversation actorId="user" conversation={conversation}/>
        </LiveUpdates>
      );
    `,
  },
  bundle: true, write: false, outdir: "out", jsx: "automatic", platform: "browser",
});
stop();
const code = ext => bundle.outputFiles.find(file => file.path.endsWith(ext)).text;
const browser = await chromium.launch(browserOptions);
const origin = "https://relay.test";
const time = Date.parse("2026-01-01T12:00:00Z");
const event = (seq, type, data = {}) => ({ seq, type, time: time + seq, data });
const content = text => [{ type: "text", text }];
const errors = [];
async function open(kind, api, clock = false) {
  const page = await browser.newPage({ viewport: { width: 390, height: 850 } });
  page.setDefaultTimeout(7000);
  page.on("pageerror", error => errors.push(error.message));
  if (clock) await page.clock.install({ time: new Date(time) });
  await page.addInitScript(() => {
    window.streams = [];
    window.EventSource = class extends EventTarget {
      constructor(url) {
        super();
        if (url.includes("/follow")) {
          this.url = url;
          streams.push(this);
        } else {
          window.resourceStream = this;
          this.timer = setInterval(() => this.dispatchEvent(new Event("heartbeat")), 20_000);
        }
        queueMicrotask(() => this.onopen?.());
      }
      emit(value, lastEventId = "") { this.onmessage({ data: JSON.stringify(value), lastEventId }); }
      close() { clearInterval(this.timer); this.closed = true; }
    };
  });
  await page.route("**/*", route => {
    const req = route.request(), url = new URL(req.url());
    const ok = (json, status = 200) => route.fulfill({ json, status });
    if (url.pathname === "/") return route.fulfill({
      contentType: "text/html",
      body: '<!doctype html><meta charset="utf-8"><link rel="stylesheet" href="/style.css"><div id="root" style="height:100vh"></div><script src="/bundle.js"></script>',
    });
    if (url.pathname === "/bundle.js") return route.fulfill({ contentType: "text/javascript", body: code(".js") });
    if (url.pathname === "/style.css") return route.fulfill({ contentType: "text/css", body: code(".css") });
    if (url.pathname === "/api/connections") return ok({ nodes: [], providers: [] });
    if (url.pathname === "/api/sessions/s/events") return ok({});
    if (url.pathname.startsWith("/api/media")) return ok({ id: "file", type: "text", name: "demo.txt" });
    if (url.pathname.startsWith("/api/conversations/c/")) return api(url, req, ok);
    return route.fulfill({ status: 404, json: {} });
  });
  await page.goto(origin + "/?" + kind);
  await page.waitForFunction(() => streams.length > 0);
  return page;
}
const emit = (page, frame, cursor) => page.evaluate(([value, id]) => streams.at(-1).emit(value, id), [frame, cursor]);
const button = (page, name) => page.getByRole("button", { name, exact: true });
const session = (events, running) => ({ sessionId: "s", events, running, children: [], facts: [], nextAfter: events.at(-1)?.seq || 0 });

try {
  for (const recover of ["stream", "http"]) {
    let reads = 0, polls = 0, done = false;
    const start = [
      event(1, "turn/end", { reason: "completed" }),
      event(2, "turn/start"),
      event(3, "assistant/message", { content: content("正在查找资料") }),
      event(4, "tool/call", { callId: "read", name: "read_file", arguments: { path: "guide.md" } }),
    ];
    const finish = [
      event(5, "tool/result", { callId: "read", content: content("读取成功") }),
      event(6, "assistant/message", { content: content("资料已找到") }),
      event(7, "turn/end", { reason: "completed" }),
    ];
    const page = await open("assistant", (url, req, ok) => {
      if (url.pathname.endsWith("/messages")) {
        polls++;
        return ok({ next: 0, messages: [], hasMore: false });
      }
      reads++;
      const after = Number(url.searchParams.get("after"));
      return ok({ ...session((done ? [...start, ...finish] : start).filter(e => e.seq > after), !done), nextAfter: done ? 7 : 4 });
    }, true);
    assert.equal(await button(page, "会话更多操作").count(), 0, "no empty menu on a personal assistant");
    await page.clock.pauseAt(new Date((await page.evaluate(() => Date.now())) + 1000));
    await emit(page, { type: "snapshot", events: start }, "4");
    await emit(page, { type: "status", running: true });
    await button(page, "停止").waitFor();
    const status = page.locator(".product-conversation .sr-only[aria-live=polite]");
    const sendPosition = await button(page, "发送").boundingBox();
    const initialReads = reads, initialPolls = polls;
    await page.clock.runFor(18_000);
    await page.locator(".agent-live-tail-text").filter({ hasText: "正在重新连接" }).waitFor();
    assert.doesNotMatch(await status.textContent(), /已完成/);
    for (let i = 0; i < 5; i++) await page.clock.runFor(5_000);
    await page.clock.runFor(2_000);
    await page.locator(".agent-live-tail-summary").filter({ hasText: "实时更新中断" }).waitFor();
    assert.ok(reads > initialReads && polls > initialPolls, "a silent session must poll both resources");
    assert.ok(await button(page, "停止").isVisible());
    assert.equal(await status.textContent(), "实时更新已中断");
    assert.deepEqual(await button(page, "发送").boundingBox(), sendPosition);
    assert.match(await page.evaluate(() => streams.at(-1).url), /follow\?after=4$/);
    done = true;
    if (recover === "stream") {
      await emit(page, { type: "snapshot", events: [...start, ...finish] }, "7");
      await emit(page, { type: "status", running: false });
    } else {
      await page.clock.runFor(5_000);
    }
    await page.getByText("资料已找到", { exact: true }).waitFor();
    await button(page, "停止").waitFor({ state: "hidden" });
    assert.equal(await status.textContent(), "已完成");
    assert.equal(await page.locator(".agent-live-tail-summary").count(), 0);
    assert.equal(await page.locator(".agent-tool .spin").count(), 0);
    assert.equal(await page.locator(".agent-tool").count(), 1);
    await page.clock.runFor(1000); // let a read queued by the last tick finish
    const beforeIdle = reads;
    await page.clock.runFor(6_000);
    assert.equal(reads, beforeIdle, "the five-second poll stops after completion");
    await page.close();
    console.log("PASS 45s silent tool call, cursor reconnect and " + recover + " recovery");
  }

  const question = n => ({
    id: "q" + n, inputId: "in" + n, sequence: n, text: "第" + n + "个问题", actorId: "user",
    createdAt: new Date(time + n * 1000).toISOString(), effect: "router", deliveryState: "accepted", runtimeDelivery: { state: "processed" },
  });
  const answer = n => ({
    id: "answer" + n, inputId: "in" + n, text: "相同的正式回答", kind: "answer",
    createdAt: new Date(time + n * 1000 + 100).toISOString(),
  });
  const posts = [];
  let saved, complete = false, available = true;
  const page = await open("project_assistant", (url, req, ok) => {
    if (url.pathname.endsWith("/session")) return ok(session([event(1, "turn/start"),
      event(2, "assistant/message", { content: content("草稿或其他来源的回答") })], true));
    if (req.method() === "POST") {
      const body = req.postDataJSON();
      posts.push(body);
      saved = { ...question(3), ...body, deliveryState: posts.length === 1 ? "failed" : "accepted",
        error: posts.length === 1 ? "请检查项目目录" : undefined };
      return ok(saved, 202);
    }
    const messages = [question(1), question(2), ...(saved ? [saved] : [])];
    return ok({
      messages: messages.filter(m => m.sequence > Number(url.searchParams.get("after"))),
      updates: saved ? [saved] : [], next: messages.length, hasMore: false,
      repliesStatus: available ? "available" : "unavailable",
      replies: available ? [answer(1), answer(1), ...(complete ? [answer(2)] : []), { ...answer(9), text: "其他线程" }] : [],
    });
  });
  const replies = page.locator(".product-timeline .product-ai");
  await replies.first().waitFor();
  await emit(page, { type: "stream", attempt: "a", content: content("尚未正式提交的输出") });
  assert.equal(await replies.count(), 1);
  assert.doesNotMatch(await page.locator(".product-timeline").innerText(), /草稿|尚未正式|其他线程/);
  complete = true;
  await emit(page, { type: "events", events: [event(3, "turn/end", { reason: "completed" })] }, "3");
  await replies.nth(1).waitFor();
  assert.equal(await page.getByText("相同的正式回答", { exact: true }).count(), 2);
  await button(page, "会话更多操作").click();
  assert.equal(await button(page, "刷新讨论").count(), 0);
  await button(page, "查看项目助手全部处理记录").click();
  await page.getByText("草稿或其他来源的回答", { exact: true }).waitFor();
  await button(page, "返回对话").click();
  available = false;
  await page.evaluate(() => window.resourceStream.dispatchEvent(new MessageEvent("resources", {
    data: JSON.stringify({ topics: ["conversation:c"] }),
  })));
  await page.getByText("项目助手的回复暂不可读取，已保存讨论不受影响。").waitFor();
  assert.equal(await replies.count(), 2);
  available = true;
  console.log("PASS delivered reply IDs, separate identical answers, process and unavailable source");

  const input = page.getByRole("textbox", { name: "消息内容" });
  await input.fill("请查一下附件");
  await page.locator("input[type=file]").setInputFiles({ name: "demo.txt", mimeType: "text/plain", buffer: Buffer.from("test") });
  await button(page, "移除 demo.txt").waitFor();
  await button(page, "发送").click();
  await page.getByText("已保存，未送达助手").waitFor();
  assert.equal(await input.inputValue(), "");
  await page.reload();
  await page.getByText("已保存，未送达助手").waitFor();
  await page.getByRole("link", { name: "demo.txt" }).waitFor();
  await input.fill("另一条草稿");
  await button(page, "重试").click();
  await button(page, "重试").waitFor({ state: "hidden" });
  assert.equal(posts.length, 2);
  assert.deepEqual(posts[1], posts[0]);
  assert.deepEqual(posts[1].attachments, ["file"]);
  assert.equal(await input.inputValue(), "另一条草稿");
  assert.equal(await page.getByText("请查一下附件", { exact: true }).count(), 1);
  assert.deepEqual(errors, []);
  console.log("PASS 202 delivery failure, persisted row, retry ID, attachment and independent draft");
} finally {
  await browser.close();
}
