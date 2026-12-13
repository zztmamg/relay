// Browser-level regression checks. Only synthetic local routes are used.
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
const page = await browser.newPage({ viewport: { width: 1280, height: 844 } });
const errors = [];
page.on("pageerror", error => errors.push(error.message));
page.setDefaultTimeout(6000);
const actor = { id: "owner", name: "测试成员", role: "owner" };
const project = { id: "p", name: "示例项目", path: "/project", node_id: "local", ownerId: actor.id, members: [], accessVersion: 1 };
const conversations = {
  task: { id: "task", kind: "task", taskId: "one" },
  group: { id: "group", kind: "project_group" },
  shared: { id: "shared", kind: "project_assistant" },
};
const task = {
  entry: { id: "one", ticketId: "ticket", title: "核对用户请求", goal: "汇总审批结果", ownerId: actor.id, version: 1 },
  conversationId: "task", runtimeStatus: "available", allowedActions: ["input", "pause", "stop"],
  runtime: {
    id: "ticket", sessionId: "worker", execution: { directory: "/project" },
    plan: { version: 3, goal: "核对项目资料", scope: "对照原始请求，核对交付范围。".repeat(70), acceptance: ["提交报告", "保留依据"] },
  },
};
const tasks = [task], approvals = [], messages = [], creations = [], dispatches = [];
let config = { routerModel: { provider: "sample", model: "a" } };
let assistantOpened = false, rejectRead = true, savedConfig;
const fixtures = {
  "/api/state": { revision: 1, actor, projects: [project], health: { im: {} }, settings: {} },
  "/api/accounts": { accounts: [actor] }, "/api/me": { actor, passwordSet: true },
  "/api/workspaces": { workspaces: [{ id: "w", name: "示例空间", ownerId: actor.id, version: 1 }] },
  "/api/workspaces/w/projects": { projects: [{ workspaceId: "w", projectId: project.id }] },
  "/api/inbox": { notifications: [], unavailableProjects: [] },
  "/api/connections": { providers: [], nodes: [], dingtalk: { enabled: false } },
  "/api/projects/p": project, "/api/projects/p/nodes": { nodes: [] },
  "/api/superagent/models": { catalog: { groups: [{ id: "demo", name: "测试", models: [{ id: "worker", name: "演示模型" }] }] } },
};
await page.addInitScript(() => {
  window.EventSource = class extends EventTarget {
    constructor() { super(); queueMicrotask(() => this.onopen?.()); }
    close() {}
  };
});
await page.route("**/api/**", async route => {
  const req = route.request(), path = new URL(req.url()).pathname;
  const reply = (json, status = 200) => route.fulfill({ json, status });
  if (fixtures[path]) return reply(fixtures[path]);
  if (path.endsWith("/ticket/files")) {
    const file = new URL(req.url()).searchParams.get("path");
    const current = { nodeId: "local", path: file, version: "1", directory: "/project" };
    if (file === "result.txt") return reply({ ...current, kind: "file", text: "文件预览内容" });
    return reply({ ...current, kind: "directory", entries: [{ name: "result.txt", type: "file", path: "result.txt" }] });
  }
  if (path.endsWith("/ticket/changes")) return reply({ task_id: "ticket", scope: "working", files: [], base_commit: "example", version: "1" });
  if (path === "/api/superagent/projects/p") {
    if (req.method() === "PUT") {
      savedConfig = req.postDataJSON();
      config = { ...config, ...savedConfig };
    } else if (rejectRead) return reply({ error: "暂时无法读取" }, 404);
    return reply({ project: config });
  }
  if (path === "/api/projects/p/tasks") {
    if (req.method() === "GET") return reply({ tasks });
    const body = req.postDataJSON();
    creations.push(body);
    const entry = { ...body, version: 1, ownerId: actor.id, startFailure: "工作目录为空。" };
    tasks.push({ entry, conversationId: "saved", runtimeStatus: "unbound", allowedActions: ["dispatch"] });
    conversations.saved = { id: "saved", kind: "task", taskId: entry.id };
    return reply({ entry, conversationId: "saved", dispatchError: entry.startFailure }, 202);
  }
  if (path.endsWith("/dispatch")) {
    dispatches.push({ path, body: req.postDataJSON() });
    const entry = tasks.at(-1).entry;
    entry.start = { inputId: "first", acceptedAt: new Date().toISOString() };
    delete entry.startFailure;
    return reply(entry);
  }
  if (path.endsWith("/approval")) {
    const decision = req.postDataJSON();
    approvals.push(decision);
    task.runtime.planDecision = decision;
    return reply({});
  }
  if (path.endsWith("/group")) return reply(conversations.group);
  if (path === "/api/projects/p/assistant") {
    assistantOpened = true;
    return reply(conversations.shared);
  }
  if (path.endsWith("/session")) return reply({ events: [], sessionId: "worker", facts: [], hasMore: false });
  if (path.endsWith("/messages")) {
    if (req.method() === "GET") {
      const group = path.includes("/group/");
      const original = { id: "source", text: "核对这条群消息", actorId: actor.id, sequence: 1, deliveryState: "saved", effect: "discussion_only", createdAt: new Date().toISOString() };
      return reply({ messages: group ? [original] : [], next: group ? 1 : 0, hasMore: false, replies: [] });
    }
    const body = req.postDataJSON();
    const retry = messages.some(message => message.text === body.text);
    messages.push(body);
    return reply({ ...body, deliveryState: retry ? "accepted" : body.text.includes("继续") ? "pending" : "failed" }, 202);
  }
  const conversation = conversations[path.split("/").pop()];
  if (conversation) return reply(conversation);
  return reply({});
});
const button = name => page.getByRole("button", { name, exact: true });
const open = query => page.goto(`http://127.0.0.1:${server.httpServer.address().port}/?view=superagent&project=p&${query}`);
const resize = width => page.setViewportSize({ width, height: 844 });
const approval = button("批准这版方案");
const go = page.getByRole("button", { name: /去处理/ });
try {
  // Saving settings must work before anyone opens the project assistant.
  await open("section=settings");
  await page.getByText("模型与 GitHub 交付设置").click();
  await expect(page.getByText(/运行配置暂不可用/)).toBeVisible();
  await expect(button("保存运行设置")).toBeDisabled();
  await button("收起运行配置反馈").click();
  rejectRead = false;
  await button("重新读取运行配置").click();
  await expect(button("保存运行设置")).toBeEnabled();
  await page.getByPlaceholder("owner/repository").fill("example/project");
  config.routerModel.model = "b";
  await button("重新读取运行配置").click();
  await expect(page.getByRole("combobox", { name: "项目助手", exact: true })).toContainText("sample/b");
  await expect(page.getByPlaceholder("owner/repository")).toHaveValue("example/project");
  await button("保存运行设置").click();
  await expect(page.getByText("已保存项目运行设置。")).toBeVisible();
  assert.deepEqual(savedConfig, { github: { repository: "example/project", cli: "" } });
  await button("收起运行配置反馈").click();
  await page.getByRole("combobox", { name: "任务助手", exact: true }).click();
  await page.getByRole("option", { name: "测试 / 演示模型" }).click();
  await button("保存运行设置").click();
  await expect(page.getByText("已保存项目运行设置。")).toBeVisible();
  assert.deepEqual(savedConfig, { workerModel: { provider: "demo", model: "worker" } });
  assert.equal(assistantOpened, false);

  await open("task=one");
  const details = page.getByRole("region", { name: "任务资料" });
  await expect(details).toBeVisible();
  const files = page.getByRole("dialog", { name: "任务文件与产物" });
  await checkPanelMotion(button("文件与差异"), true);
  await expect(details).toBeHidden();
  await expect(files.getByRole("separator")).toBeVisible();
  await button("代码差异").click();
  await expect(files.getByText(/基线 example/)).toBeVisible();
  await button("返回文件").click();
  await button("result.txt").click();
  await expect(files.getByText("文件预览内容")).toBeVisible();
  await resize(390);
  await expect.poll(() => files.evaluate(el => el.matches(":modal"))).toBe(true);
  await expect(files.getByText("文件预览内容")).toBeVisible();
  await button("上级目录").click();
  await expect(button("result.txt")).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(files).toHaveCount(0);
  await expect(button("文件与差异")).toBeFocused();
  await expect(details).toBeHidden();
  await button("任务资料").click();
  await expect(details).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(details).toBeHidden();
  await expect(button("任务资料")).toBeFocused();
  await button("任务资料").click();
  await button("关闭任务资料").click();
  await expect(details).toBeHidden();
  await page.locator(".task-plan > summary").click();
  await expect(approval).toBeHidden();
  await go.click();
  await expect(approval).toBeInViewport({ ratio: 1 });
  await expect(button("要求修订")).toBeInViewport({ ratio: 1 });
  await expect(page.getByRole("group", { name: "处理方案 v3" })).toBeFocused();
  assert.deepEqual(approvals, []);
  await button("过程与工具").click();
  await expect(approval).toHaveCount(0);
  await go.click();
  await expect(approval).toBeInViewport({ ratio: 1 });
  for (const width of [320, 390, 768, 1024, 1440]) {
    await resize(width);
    await go.click();
    await expect(approval).toBeInViewport({ ratio: 1 });
    await expect(button("要求修订")).toBeInViewport({ ratio: 1 });
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
  }
  await button("要求修订").click();
  await page.getByLabel("需要改什么").fill("保留完整出处");
  await button("提交修改意见").click();
  await expect(page.getByText(/已记录修订决定。消息已保存，投递失败/)).toBeVisible();
  await button("重试发送修改意见").click();
  await expect(page.getByRole("dialog", { name: /要求修订方案/ })).toHaveCount(0);
  assert.deepEqual(approvals, [{ decision: "reject", version: 3 }]);
  assert.equal(messages.length, 2);
  assert.deepEqual(messages[0], messages[1]);

  delete task.runtime.plan;
  delete task.runtime.planDecision;
  task.runtime.questions = [{ id: "q", question: "需要哪一份材料？" }];
  await resize(390);
  await open("task=one");
  await page.getByRole("button", { name: /等待回答.*去处理/ }).click();
  await expect(button("提交回答")).toBeInViewport({ ratio: 1 });
  await expect(page.getByRole("form", { name: "需要你的回答" })).toBeFocused();
  await expect(page.getByLabel("回答任务问题")).toBeEditable();
  task.runtime.questions = [];
  task.runtime.pause = { state: "paused", at: "test" };
  await open("task=one");
  await expect(button("继续实施")).toBeVisible();
  const more = button("更多任务操作");
  const beforeFeedback = await more.boundingBox();
  await button("继续实施").click();
  await expect(page.getByText(/消息已保存，正在等待投递回执/)).toBeVisible();
  assert.deepEqual(await more.boundingBox(), beforeFeedback);
  await button("收起项目反馈").click();
  for (const width of [320, 1280, 390]) {
    await resize(width);
    await more.click();
    await expect(button("编辑事项资料")).toBeVisible();
    await page.keyboard.press("Escape");
    await button("查看项目反馈").click();
    await expect(page.getByText(/消息已保存，正在等待投递回执/)).toBeVisible();
    await button("收起项目反馈").click();
  }
  await button("继续实施").click();
  await expect(page.getByText("已要求继续实施。")).toBeVisible();
  assert.deepEqual(messages[2], messages[3]);

  await open("section=group");
  await page.getByText("核对这条群消息").click({ button: "right" });
  await button("多选").click();
  await button("交给项目助手").click();
  await expect(page.getByText(/消息已保存，投递失败/)).toBeVisible();
  await expect(page.getByRole("toolbar", { name: "选择群消息" })).toBeVisible();
  assert.equal(new URL(page.url()).searchParams.get("section"), "group");
  await button("交给项目助手").click();
  await expect(page).toHaveURL(/section=assistant/);
  assert.deepEqual(messages[4], messages[5]);
  assert.match(messages[5].text, /核对这条群消息/);

  project.path = "";
  await open("section=tasks");
  await button("新建事项").click();
  await page.getByLabel("标题", { exact: true }).fill("保留同一任务");
  await page.getByLabel("目标", { exact: true }).fill("发布前先检查");
  await expect(page.getByLabel("完成条件", { exact: true })).toBeHidden();
  await page.locator(".task-create-options summary").click();
  await page.getByLabel("完成条件", { exact: true }).fill("检查通过");
  await page.getByRole("combobox", { name: "事项开始方式" }).click();
  await page.getByRole("option", { name: "立即交办，提出方案" }).click();
  await button("创建并交办").click();
  await expect(page.getByText(/事项已保存，交办失败/)).toBeVisible();
  await expect(button("去补全工作目录")).toBeVisible();
  assert.equal(new URL(page.url()).searchParams.get("task"), creations[0].id);
  assert.equal(creations[0].acceptance, "检查通过");
  assert.equal(creations[0].startMode, "planning");
  project.path = "/project";
  await page.reload();
  await expect(page.getByText(/事项已保存，交办失败/)).toBeVisible();
  await button("重试交办").click();
  await expect(page.getByText("此版本已交办，等待方案。")).toBeVisible();
  assert.equal(creations.length, 1);
  assert.deepEqual(dispatches, [{ path: `/api/projects/p/tasks/${creations[0].id}/dispatch`, body: { version: 1 } }]);
  assert.deepEqual(errors, []);
  console.log("PASS task settings, mobile approvals, revision/continue receipts, group forwarding and saved task retry");
} catch (error) {
  console.error(errors, (await page.locator("body").innerText()).slice(-1200));
  throw error;
} finally {
  await browser.close();
  await server.close();
}
