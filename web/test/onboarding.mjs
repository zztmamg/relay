// Only synthetic data and an ephemeral local Vite host. No live Relay or SSH.
import assert from "node:assert/strict";
import { fileURLToPath } from "node:url";
import { chromium, expect } from "@playwright/test";
import { createServer } from "vite";
import { checkPanelMotion } from "./panel-motion.mjs";
import { browserOptions } from "./browser-options.mjs";

const server = await createServer({
  root: fileURLToPath(new URL("..", import.meta.url)),
  server: { host: "127.0.0.1", port: 0, hmr: false },
});
await server.listen();
const browser = await chromium.launch(browserOptions);
const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
const errors = [], requests = [];
page.on("pageerror", error => errors.push(error.message));
page.setDefaultTimeout(6000);
const owner = { id: "owner", name: "所有者", role: "owner" };
const member = { id: "member", name: "成员", role: "member" };
const project = { id: "p", name: "共享项目", path: "/project", node_id: "shared", ownerId: owner.id, members: [member.id, ...Array.from({ length: 12 }, (_, i) => "user" + i)], admins: [], accessVersion: 1 };
const restricted = { ...project, id: "q", name: "受限项目", node_id: "local", path: "/other" };
const shared = { id: "shared", name: "共享节点", runtime_ready: true, owner_id: owner.id };
const mine = { id: "mine", name: "个人节点", runtime_ready: true, owner_id: member.id };
const manual = { id: "manual", name: "manual", ssh_host: "node.invalid", runtime_ready: false, owner_id: owner.id, can_manage: true };
const config = { providers: [{ id: "fixture", models: [{ id: "test" }] }], dingtalk: { enabled: false }, nodes: [shared],
  local_node_visible: true, local_node_ready: true, work_node: "", work_node_ready: false };
const assistant = { id: "assistant", sessionId: "assistant-session", title: "个人助手", workspaceId: "w", context: {}, kind: "assistant", version: 1 };
const group = { id: "group", title: "项目群", projectId: project.id, context: {}, kind: "project_group", version: 1 };
const saved = { id: "saved", sessionId: "saved-session", title: "历史会话", workspaceId: "w", context: { nodeId: "shared", projectId: "p" }, kind: "chat", version: 1 };
const unstarted = "会话还没开始。发送第一条消息后，再来查看文件与产物。";
let fileState = "unstarted";
const upgraded = new Set();
const updateQueries = [];
const previous = { id: "one", text: "已保存的内容", actorId: owner.id, sequence: 1, createdAt: "2026-12-01T12:00:00Z", deliveryState: "saved", effect: "discussion_only" };
let actor = member, projects = [project, restricted], needsApproval = false;
await page.addInitScript(() => {
  window.EventSource = class extends EventTarget {
    constructor() { super(); queueMicrotask(() => this.onopen?.()); }
    close() {}
  };
});
await page.route("**/api/**", async route => {
  const req = route.request(), url = new URL(req.url()), path = url.pathname;
  if (req.method() !== "GET") requests.push({ path, body: req.postDataJSON() });
  const reply = json => route.fulfill({ json });
  if (path === "/api/connections/node/update") {
    if (req.method() === "POST") upgraded.add(req.postDataJSON().id);
    else updateQueries.push(url.searchParams.get("id"));
    const done = upgraded.has(url.searchParams.get("id"));
    return reply({ found: done, update: { state: done ? "done" : "running" } });
  }
  if (path === "/api/nodes") {
    const id = url.searchParams.get("node");
    const outdated = id !== "local" && !upgraded.has(id);
    const name = config.nodes.find(node => node.id === id)?.name || id;
    return reply({ nodes: [{ id, name, status: "online", git: true, wiki_protocol: 1,
      component_version: outdated ? 0 : 1, available_component_version: 1, component_outdated: outdated }] });
  }
  const fixtures = {
    "/api/state": { revision: 1, actor, projects, health: { im: {} }, settings: {} },
    "/api/accounts": { accounts: [owner, member] }, "/api/accounts/invites": { invites: [] },
    "/api/me": { actor, passwordSet: true, workNode: config.work_node },
    "/api/workspaces": { workspaces: [{ id: "w", name: "示例空间", ownerId: actor.id, version: 1 }] },
    "/api/workspaces/w/projects": { projects: projects.map(p => ({ workspaceId: "w", projectId: p.id })) },
    "/api/workspaces/w/assistant": assistant, "/api/conversations/assistant": assistant, "/api/conversations/saved": saved,
    "/api/inbox": { notifications: [], unavailableProjects: [] }, "/api/connections": config,
    "/api/projects/p": project, "/api/projects/p/group": group, "/api/projects/p/tasks": { tasks: [] },
    "/api/projects/p/nodes": { nodes: [{ ...shared, ready: true, primary: true, share: { state: "active", requireApproval: needsApproval } }] },
    "/api/projects/q/nodes": { nodes: [
      { id: "local", ready: true, primary: true },
      { ...shared, ready: true, share: { state: "active", requireApproval: true } },
      { id: "unbound", ready: true, chatAllowed: false, share: { state: "active" } },
      { id: "pending", ready: false, chatAllowed: true, share: { state: "active" } },
    ] },
    "/api/projects/p/assistant": { ...group, id: "router", title: "项目助手", kind: "project_assistant" },
    "/api/conversations/router/session": { sessionId: "router-session", events: [], facts: [], nextAfter: 0, hasMore: false },
    "/api/superagent/models": { catalog: { groups: [] } },
    "/api/nodes/enroll": { id: "new", state: "pending", code: "example" },
    "/api/nodes/enroll/new": { id: "new", state: "pending" },
  };
  if (fixtures[path]) return reply(fixtures[path]);
  if (/^\/api\/conversations\/(assistant|saved)\/session$/.test(path))
    return reply({ sessionId: path.split("/")[3] + "-session", events: [], facts: [], latestSequence: -1, nextAfter: -1, hasMore: false });
  if (path.endsWith("/session/files")) {
    if (fileState === "unstarted") return reply({ kind: "unstarted", path: ".", message: unstarted });
    if (fileState === "pending") return route.fulfill({ status: 409, json: { error: "工作目录准备中，请稍后重新读取。" } });
    return reply({ kind: "directory", path: ".", nodeId: "mine", directory: "/example", version: "1",
      entries: [{ name: "example.txt", type: "file", path: "example.txt" }] });
  }
  if (path === "/api/chats") return reply(req.method() === "GET" ? { chats: [saved] } : saved);
  if (path === "/api/account/work-node") {
    config.work_node = req.postDataJSON().nodeId;
    config.work_node_ready = config.work_node === mine.id;
    return reply({ ok: true });
  }
  if (path.endsWith("/messages")) {
    const messages = path.includes("/group/") ? [previous, { ...previous, id: "two", actorId: member.id, sequence: 2, text: "群消息回复", replyTo: "one" }] : [previous];
    return reply({ messages, next: messages.length, hasMore: false, replies: [] });
  }
  if (path.endsWith("/shares")) return reply({ shares: [] });
  return reply({});
});
const button = name => page.getByRole("button", { name, exact: true });
const open = (query = "") => page.goto(`http://127.0.0.1:${server.httpServer.address().port}/?workspace=w&${query}`);
const resize = (width, height = 844) => page.setViewportSize({ width, height });
const editor = page.getByRole("textbox", { name: "消息内容" });
const guide = page.getByRole("complementary", { name: "开始使用" });
const save = page.getByRole("dialog").getByRole("button", { name: "保存", exact: true });
const select = async (field, name) => {
  await page.getByRole("combobox", { name: field, exact: true }).click();
  await page.getByRole("option", { name, exact: true }).click();
};
const checkWidth = async () => assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
async function checkConversationFiles() {
  fileState = "unstarted";
  const initialWrites = requests.length;
  const dialog = page.getByRole("dialog", { name: "文件与产物", exact: true });
  const reload = dialog.getByRole("button", { name: "重新读取" });
  await checkPanelMotion(button("文件与产物"), true);
  await expect(dialog.getByText(unstarted)).toBeVisible();
  await expect(dialog).not.toContainText(/undefined|代码差异/);
  await expect(dialog.locator('[title*="undefined"]')).toHaveCount(0);
  await expect(button("下载原文件")).toBeDisabled();
  assert.ok(await dialog.evaluate(el => el.scrollWidth <= el.clientWidth + 1));
  const narrow = page.viewportSize().width < 700;
  await expect.poll(() => dialog.evaluate(el => el.matches(":modal"))).toBe(narrow);
  await dialog.evaluate(el => Promise.all(el.getAnimations().map(a => a.finished)));
  const panel = await dialog.boundingBox();
  assert.ok(Math.abs(panel.x + panel.width - page.viewportSize().width) < 2);
  if (!narrow) {
    const box = await editor.boundingBox();
    assert.ok(box.x + box.width <= panel.x);
    const draft = await editor.inputValue();
    await editor.fill("并排编辑");
    await editor.fill(draft);
    const divider = dialog.getByRole("separator");
    await divider.press("ArrowLeft");
    await expect.poll(async () => (await dialog.boundingBox()).width).toBe(panel.width + 24);
  }
  const initial = await reload.boundingBox();
  fileState = "pending";
  await reload.click();
  await expect(dialog.getByRole("alert")).toContainText("工作目录准备中");
  await expect(dialog.getByText(unstarted)).toHaveCount(0);
  assert.deepEqual(await reload.boundingBox(), initial);
  await button("收起文件反馈").click();
  fileState = "ready";
  await reload.click();
  await expect(dialog.getByText("example.txt")).toBeVisible();
  await expect(dialog).not.toContainText(/undefined|代码差异/);
  assert.deepEqual(await reload.boundingBox(), initial);
  if (narrow) await page.mouse.click(2, 300);
  else await checkPanelMotion(button("关闭文件面板"), false);
  await expect(dialog).toHaveCount(0);
  await expect(button("文件与产物")).toBeFocused();
  await page.emulateMedia({ reducedMotion: "reduce" });
  await button("文件与产物").click();
  await expect(dialog).toBeVisible();
  assert.equal(await dialog.evaluate(el => el.getAnimations().length), 0);
  await page.keyboard.press("Escape");
  await expect(dialog).toHaveCount(0);
  await page.emulateMedia({ reducedMotion: "no-preference" });
  assert.equal(requests.length, initialWrites);
}
const contrast = async (selector, pseudo = null) => {
  const ratio = await page.locator(selector).first().evaluate((node, pseudo) => {
    const luminance = rgb => rgb.match(/[0-9]+/g).slice(0, 3).map(n => Number(n) / 255)
      .map(c => c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4)
      .reduce((sum, c, i) => sum + c * [0.2126, 0.7152, 0.0722][i], 0);
    const fg = luminance(getComputedStyle(node, pseudo).color);
    while (node.parentElement && getComputedStyle(node).backgroundColor === "rgba(0, 0, 0, 0)") node = node.parentElement;
    const bg = luminance(getComputedStyle(node).backgroundColor);
    return (Math.max(fg, bg) + 0.05) / (Math.min(fg, bg) + 0.05);
  }, pseudo);
  assert.ok(ratio >= 4.5, `${selector} contrast ${ratio}`);
};
try {
  await open();
  await expect(guide).toContainText("个人助手需要你自己的节点");
  await expect(editor).toHaveAttribute("placeholder", /接入/);
  await expect(editor).not.toHaveAttribute("aria-expanded");
  await contrast(".setup-guide li.is-done");
  await contrast("#personal-chat-title");
  await contrast('button[title="查看已归档的会话"]');
  await contrast(".mention-editor textarea", "::placeholder");
  await expect(page.getByText(previous.text, { exact: true })).toBeVisible();
  await editor.fill("保留草稿");
  await editor.press("Enter");
  await expect(button("发送")).toBeDisabled();
  await expect(editor).toHaveValue(/保留草稿/);
  assert.equal(requests.length, 0);
  const before = await editor.boundingBox();
  await button("关闭开始使用提示").click();
  assert.deepEqual(await editor.boundingBox(), before);
  await button("新建会话").click();
  await page.getByLabel("会话名称").fill("私人会话");
  await expect(save).toBeDisabled();
  const box = await save.boundingBox();
  await select("项目上下文", restricted.name);
  await expect(page.getByRole("status").filter({ hasText: "需申请" })).toBeVisible();
  await expect(save).toBeDisabled();
  assert.deepEqual(await save.boundingBox(), box);
  await select("项目上下文", project.name);
  await expect(save).toBeEnabled();
  await select("项目上下文", "不关联项目");
  await expect(save).toBeDisabled();
  await expect(page.getByPlaceholder("节点上的绝对路径")).toHaveValue("");
  await select("项目上下文", project.name);
  await save.click();
  await expect(page).toHaveURL(/chat=saved/);
  assert.deepEqual(requests.at(-1).body.context, { projectId: project.id, nodeId: "shared", directory: "/project" });
  await editor.fill("共享节点可用");
  await expect(button("发送")).toBeEnabled();
  await checkConversationFiles();
  needsApproval = true;
  await page.reload();
  await expect(editor).toHaveAttribute("placeholder", /查看历史/);
  await expect(button("发送")).toBeDisabled();
  await expect(page.getByText(previous.text, { exact: true })).toBeVisible();

  await resize(390);
  await open("view=settings&section=account");
  const work = page.getByRole("region", { name: "个人助手" });
  await expect(work.getByRole("link", { name: "节点与主机" })).toBeVisible();
  await expect(work.getByRole("combobox")).toBeDisabled();
  await contrast(".account-work-hint");
  await checkWidth();
  config.nodes.push(mine);
  await page.evaluate(() => localStorage.clear());
  await open();
  await guide.getByRole("button", { name: "选择工作节点" }).click();
  await expect(page).toHaveURL(/section=account/);
  await work.getByRole("combobox").click();
  await expect(page.getByRole("option")).toHaveCount(1);
  await page.getByRole("option", { name: mine.name }).click();
  const workSave = work.getByRole("button", { name: "保存" });
  const workBox = await workSave.boundingBox();
  await workSave.click();
  await expect(work.getByText(/已保存/)).toBeVisible();
  assert.deepEqual(await workSave.boundingBox(), workBox);
  await page.goBack();
  await expect(editor).toHaveValue(/保留草稿/);
  await expect(button("发送")).toBeEnabled();
  await checkConversationFiles();

  actor = owner;
  projects = [];
  Object.assign(config, { providers: [], nodes: [manual, shared], work_node_ready: true, work_node: "local" });
  await open();
  await guide.getByRole("button", { name: "去设置" }).click();
  await expect(page.getByRole("tab", { name: "模型与供应商" })).toHaveAttribute("aria-selected", "true");
  await page.reload();
  await expect(page.getByRole("button", { name: /添加供应商/ })).toBeVisible();
  await page.getByRole("tab", { name: "模型与供应商" }).press("ArrowLeft");
  await expect(page.getByRole("tab", { name: "账号与成员" })).toBeFocused();
  await page.goBack();
  await expect(page.getByRole("tab", { name: "模型与供应商" })).toHaveAttribute("aria-selected", "true");
  await open();
  await guide.getByRole("button", { name: "去项目" }).click();
  const modal = page.getByRole("dialog", { name: "创建项目" });
  await modal.getByRole("combobox").click();
  await expect(page.getByRole("option", { name: /仅登记 SSH/ })).toHaveAttribute("aria-disabled", "true");
  await page.getByRole("option", { name: shared.name }).click();
  await modal.getByLabel("项目名称").fill("测试");
  await expect(modal.getByRole("button", { name: "创建项目" })).toBeDisabled();
  await modal.getByLabel("项目目录").fill("/example");
  await expect(modal.getByRole("button", { name: "创建项目" })).toBeEnabled();
  await checkWidth();
  await open("view=nodes");
  await expect(page.getByText("组件需更新", { exact: true })).toHaveCount(2);
  assert.equal(upgraded.size, 0, "opening the page must not trigger an upgrade");
  const row = page.locator(".node-row").filter({ has: page.getByLabel(shared.name+" 的名称") });
  await row.locator("summary").click();
  await expect(row.getByText("旧版（未上报） → v1")).toBeVisible();
  await checkWidth();
  const edit = row.getByRole("button", { name: "编辑连接" });
  await edit.scrollIntoViewIfNeeded();
  const editPos = await edit.boundingBox();
  await row.getByRole("button", { name: "更新节点组件" }).click();
  await expect(row.getByText("v1", { exact: true })).toBeVisible();
  await expect(row.getByText("组件需更新")).toHaveCount(0);
  await expect(row.getByRole("button", { name: "更新节点组件" })).toHaveCount(0);
  assert.deepEqual(await edit.boundingBox(), editPos);
  await expect(page.getByText("组件需更新", { exact: true })).toHaveCount(1);
  assert.deepEqual([...upgraded], ["shared"]);
  await page.getByText("仅登记 SSH", { exact: true }).click();
  await button("生成新接入命令").click();
  await expect(page.getByLabel("节点安装命令")).toHaveValue(/example/);
  assert.deepEqual(requests.at(-1), { path: "/api/nodes/enroll", body: {} });
  await checkWidth();

  actor = member;
  projects = [project];
  await resize(1280);
  config.nodes = [shared];
  upgraded.clear();
  updateQueries.length = 0;
  await open("view=nodes");
  await page.getByText("组件需更新", { exact: true }).click();
  await expect(page.getByText("旧版（未上报） → v1")).toBeVisible();
  await expect(button("更新节点组件")).toHaveCount(0);
  assert.deepEqual(updateQueries, [], "ordinary members have no node management rights");
  await open("project=p&section=assistant");
  await expect(page.locator(".conversation-shared-note")).toBeVisible();
  await contrast(".conversation-shared-note");
  await contrast(".project-breadcrumb");
  await resize(320);
  await expect(page.locator(".conversation-shared-note")).toBeInViewport();
  await checkWidth();
  await resize(390);
  await open("project=p&section=group");
  await expect(page.locator(".group-reply-preview")).toBeVisible();
  await contrast(".group-reply-preview");
  await contrast(".mention-editor textarea", "::placeholder");
  await editor.fill("@");
  await expect(editor).not.toHaveAttribute("aria-expanded");
  await expect(page.getByRole("listbox", { name: "提及成员" })).toBeVisible();
  await editor.press("ArrowUp");
  await expect(page.getByRole("option", { selected: true })).toBeInViewport();
  await expect(editor).toBeFocused();
  await editor.press("Escape");
  await expect(page.getByRole("listbox")).toHaveCount(0);
  await editor.fill("@mem");
  await editor.press("Enter");
  await expect(editor).toHaveValue("@member ");
  await resize(844, 390);
  await checkWidth();
  assert.deepEqual(errors, []);
  console.log("Onboarding, private chat access, conversation files, node setup, contrast and mention keyboard checks passed.");
} finally {
  await browser.close();
  await server.close();
}
