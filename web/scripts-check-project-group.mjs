// Offline project binding and browser OAuth UI checks. All provider data is synthetic.
import assert from "node:assert/strict";
import { fileURLToPath } from "node:url";
import { chromium, expect } from "@playwright/test";
import { createServer } from "vite";
import { browserOptions } from "./test/browser-options.mjs";

const server = await createServer({
  root: fileURLToPath(new URL(".", import.meta.url)),
  server: { host: "127.0.0.1", port: 0, hmr: false },
});
await server.listen();
const origin = `http://127.0.0.1:${server.httpServer.address().port}`;
const browser = await chromium.launch(browserOptions);
const page = await browser.newPage();
page.setDefaultTimeout(7000);
const actor = { id: "owner", name: "测试成员", role: "owner" };
const project = { id: "p", name: "示例项目", path: "/project", node_id: "local", ownerId: actor.id, members: ["member"], accessVersion: 1 };
const errors = [], writes = [], unexpected = [];
let reads = 0, doctor = 0, fail = true, binding, job;
const im = "/api/connections/dingtalk/";
const group = { bound: true, current_application: true, conversation_id: "cid+/=", created_at: "2026-01-02T00:00:00.123456789Z" };
const fixtures = {
  "/api/state": { revision: 1, actor, projects: [project], health: { im: { configured: true, connected: true } }, settings: {} },
  "/api/accounts": { accounts: [actor] }, "/api/accounts/invites": { invites: [] }, "/api/me": { actor, passwordSet: true },
  "/api/workspaces": { workspaces: [{ id: "w", name: "示例空间", ownerId: actor.id, version: 1 }] },
  "/api/workspaces/w/projects": { projects: [{ workspaceId: "w", projectId: project.id }] },
  "/api/inbox": { notifications: [], unavailableProjects: [] },
  "/api/connections": { providers: [], nodes: [], dingtalk: { enabled: true, client_id: "bot" }, dingtalk_secret_configured: true },
  "/api/projects/p": project, "/api/projects/p/tasks": { tasks: [] }, "/api/projects/p/nodes": { nodes: [] },
  "/api/superagent/projects/p": { project: {} }, "/api/superagent/models": { catalog: { groups: [] } },
  [im + "operations"]: { operations: [] },
};
page.on("pageerror", error => errors.push(error.message));
await page.addInitScript(() => {
  window.EventSource = class extends EventTarget {
    constructor() { super(); queueMicrotask(() => this.onopen?.()); }
    close() {}
  };
});
await page.route("**/*", async route => {
  const req = route.request(), url = new URL(req.url()), path = url.pathname;
  if (url.origin !== origin) { unexpected.push(url.origin); return route.abort(); }
  if (!path.startsWith("/api/")) return route.continue();
  const reply = (json, status = 200) => route.fulfill({ json, status });
  if (path === im + "project-group") {
    assert.equal(url.searchParams.get("project_id"), "p");
    if (req.method() === "GET") { reads++; return reply(binding); }
    const body = req.postDataJSON();
    writes.push(body);
    if (fail) return reply({ error: "群成员核验失败，请核对群 ID 和成员查询权限。".repeat(35) }, 400);
    binding = { ...binding, ...(body.action === "bind" ? group : { bound: false }) };
    return reply(binding);
  }
  if (path === im + "doctor" && req.method() === "GET") {
    doctor++;
    const checks = ["application", "application_token", "stream", "robot_send", "dws", "authorization"]
      .map(id => ({ id, status: ["dws", "authorization"].includes(id) ? "failed" : "passed", detail: "检查详情" }));
    return reply({ checks, checked_at: "2026-01-02T00:00:00Z" });
  }
  if (path === im + "dws-auth" && req.method() === "GET") return reply(job);
  if (req.method() !== "GET" || path.startsWith(im) && !fixtures[path]) unexpected.push(path);
  return reply(fixtures[path] || {});
});
const button = name => page.getByRole("button", { name, exact: true });
const settings = () => page.goto(origin + "/?view=superagent&project=p&section=settings");
const imSettings = () => page.goto(origin + "/?view=settings&section=im");
const card = page.getByRole("region", { name: "钉钉项目群" });
const field = page.getByRole("textbox", { name: /钉钉群 ID/ });
const bind = button("核验并绑定");
const bounds = () => Promise.all([field.boundingBox(), bind.boundingBox()]);
try {
  for (const width of [1280, 390]) {
    await page.setViewportSize({ width, height: 900 });
    fail = true;
    binding = { configured: true, profile_configured: true, bound: false };
    job = { can_start: false, state: "waiting", flow: "browser", id: "fixture", url: "https://example.invalid/challenge" };
    await settings();
    await expect(button("绑定已有群")).toBeEnabled();
    const beforeWrites = writes.length;
    await button("绑定已有群").click();
    await expect(page.getByRole("dialog", { name: "绑定已有钉钉群" })).toContainText("示例项目");
    await expect(bind).toBeDisabled();
    await field.fill("  cid+/= ");
    assert.equal(writes.length, beforeWrites);
    const before = await bounds();
    await bind.click();
    const feedback = page.getByRole("dialog", { name: "群绑定反馈" });
    await expect(feedback.getByRole("alert")).toBeVisible();
    assert.deepEqual(await bounds(), before, "verification failure moved controls");
    const box = await feedback.boundingBox();
    assert.ok(box.x >= 0 && box.x + box.width <= width + 1 && box.y >= 0 && box.y + box.height <= 901);
    assert.equal(await field.inputValue(), "  cid+/= ");
    await button("收起群绑定反馈").click();
    fail = false;
    await bind.click();
    await expect(card.locator("p[role=status]")).toContainText("已绑定 · cid+/=");
    assert.deepEqual(writes.at(-1), { action: "bind", conversation_id: "cid+/=" });
    await button("查看与解绑").click();
    await expect(page.getByRole("textbox", { name: "已绑定的群 ID" })).toHaveValue("cid+/=");
    await page.keyboard.press("Escape");
    assert.equal(writes.length, beforeWrites + 2);
    await button("查看与解绑").click();
    await button("确认解绑").click();
    await expect(card.locator("p[role=status]")).toHaveText("未绑定");
    assert.deepEqual(writes.at(-1), { action: "unbind", conversation_id: "cid+/=", created_at: group.created_at });
    binding.profile_configured = false;
    await settings();
    await button("绑定已有群").click();
    await expect(page.getByText(/完成 DWS 网页授权/)).toBeVisible();
    await expect(bind).toHaveCount(0);
    const beforeDoctor = doctor;
    await page.getByRole("link", {name: "查看 IM 设置"}).click();
    await expect(page.getByText(/当前为远程访问/)).toBeVisible();
    await expect(button("连接 DWS")).toHaveCount(0);
    await expect(page.getByRole("link", {name: "打开授权网页"})).toHaveCount(0);
    assert.equal(doctor, beforeDoctor, "opening IM implicitly initiated provider diagnostics");
    await button("运行检查").click();
    await expect(page.getByText("机器人检查通过")).toBeVisible();
    await expect(page.getByText("未就绪", { exact: true })).toBeVisible();
    assert.equal(doctor, beforeDoctor + 1);
    job = { can_start: true, state: "idle", id: "" };
    await button("刷新授权状态").click();
    await expect(button("连接 DWS")).toBeEnabled();
    const location = await button("连接 DWS").boundingBox();
    job = { can_start: true, state: "waiting", flow: "browser", id: "fixture", url: "https://example.invalid/challenge" };
    await button("刷新授权状态").click();
    const link = page.getByRole("link", { name: "打开授权网页" });
    await expect(link).toBeVisible();
    assert.deepEqual(await link.boundingBox(), location, "challenge moved authorization controls");
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
    console.log(`PASS project group binding, confirmation, IM diagnostics and local/remote OAuth at ${width}px`);
  }
  const beforeReads = reads;
  actor.role = "member";
  actor.id = "member";
  await settings();
  await expect(card).toContainText("由平台所有者管理");
  await expect(button("绑定已有群")).toHaveCount(0);
  await imSettings();
  await expect(page.getByRole("heading", { name: "钉钉", exact: true })).toBeVisible();
  await expect(button("运行检查")).toHaveCount(0);
  assert.equal(reads, beforeReads);
  assert.deepEqual(unexpected, []);
  assert.deepEqual(errors, []);
} catch (error) {
  console.error((await page.locator("body").innerText()).slice(-1600));
  throw error;
} finally {
  await browser.close();
  await server.close();
}
