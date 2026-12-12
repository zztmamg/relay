import assert from "node:assert/strict";
import { readFile, mkdir, writeFile } from "node:fs/promises";
import { chromium, expect } from "@playwright/test";

// Uses the isolated Go + DSH preview, not a production account or a fake API.
const metadataPath = process.env.RELAY_UI_PREVIEW_METADATA;
if (!metadataPath)
  throw new Error(
    "Set RELAY_UI_PREVIEW_METADATA to the isolated preview metadata file.",
  );
const metadata = JSON.parse(await readFile(metadataPath, "utf8"));
const origin = process.env.RELAY_UI_URL || "http://127.0.0.1:5178";
if (!["127.0.0.1", "localhost"].includes(new URL(origin).hostname))
  throw new Error(
    "Live UI verification is restricted to the isolated local preview.",
  );
const output =
  process.env.RELAY_UI_EVIDENCE || "/tmp/relay-ui-workflows-evidence";
await mkdir(output, { recursive: true });
const browser = await chromium.launch({
  headless: true,
  ...(process.env.RELAY_BROWSER_PATH
    ? { executablePath: process.env.RELAY_BROWSER_PATH }
    : { channel: "chrome" }),
  ...(process.env.RELAY_BROWSER_SINGLE_PROCESS
    ? { args: ["--single-process", "--no-zygote", "--disable-gpu"] }
    : {}),
});
const context = await browser.newContext({
  viewport: { width: 1440, height: 980 },
});
const page = await context.newPage();
page.setDefaultTimeout(15000);
const errors = [],
  requests = [],
  checks = [];
page.on("pageerror", (error) => errors.push(error.message));
page.on("request", (request) => {
  const path = new URL(request.url()).pathname;
  if (
    request.method() === "POST" &&
    /\/conversations\/[^/]+\/messages$/.test(path)
  )
    requests.push({ path, body: request.postDataJSON() });
});
const api = (path) =>
  page.evaluate(async (path) => {
    const response = await fetch(path, { credentials: "include" });
    if (!response.ok) throw new Error(`${path}: ${response.status}`);
    return response.json();
  }, path);
const closeFeedback = async () => {
  for (const button of await page
    .getByRole("button", { name: /^收起.*反馈$/ })
    .all())
    if (await button.isVisible()) await button.click();
};
const select = async (label, name) => {
  if (label === "本条消息的处理方式") await page.getByRole("button", {name:"消息处理选项",exact:true}).click();
  await page.getByRole("combobox", { name: label, exact: true }).click();
  await page.getByRole("option", { name, exact: true }).click();
  if (label === "本条消息的处理方式") await page.keyboard.press("Escape");
};
const stamp = Date.now().toString(36);
try {
  await page.goto(origin);
  await page.getByRole("button", { name: "我是所有者，使用恢复令牌", exact: true }).click();
  await page.getByLabel("所有者恢复令牌").fill(metadata.ownerToken);
  await page.getByRole("button", { name: "登录", exact: true }).click();
  await page.getByRole("button", { name: "个人空间更多操作", exact: true }).waitFor();
  const state = await api("/api/state");
  const project = state.projects[0];
  assert.ok(project, "the isolated preview provides a project");
  await page.screenshot({
    path: `${output}/personal-desktop.png`,
    fullPage: true,
  });
  checks.push("login and personal workspace render against real Go API");
  for (let i = 0; i < 2; i++) {
    await closeFeedback();
    await page.getByRole("button", { name: "个人空间更多操作", exact: true }).click();
    await page.getByRole("button", { name: "新空间", exact: true }).click();
    await page
      .getByLabel("空间名称", { exact: true })
      .fill(`同名空间 ${stamp}`);
    await page
      .getByRole("dialog")
      .getByRole("button", { name: "保存", exact: true })
      .click();
    await expect(
      page.getByRole("dialog", { name: "新建个人空间", exact: true }),
    ).toHaveCount(0);
  }
  const workspaces = (await api("/api/workspaces")).workspaces.filter(
    (w) => w.name === `同名空间 ${stamp}`,
  );
  assert.equal(
    workspaces.length,
    2,
    "two successful same-name operations must create different IDs",
  );
  checks.push("two same-name personal spaces create distinct records");
  const workspaceId = new URL(page.url()).searchParams.get("workspace");
  for (let i = 0; i < 2; i++) {
    await closeFeedback();
    await page
      .getByRole("button", { name: "新建私人 Chat", exact: true })
      .click();
    await page
      .getByLabel("会话名称", { exact: true })
      .fill(`同名 Chat ${stamp}`);
    await page.getByLabel("默认工作目录", { exact: true }).fill(project.path);
    await page
      .getByRole("dialog")
      .getByRole("button", { name: "保存", exact: true })
      .click();
    await expect(
      page.getByRole("dialog", { name: "新建私人 Chat", exact: true }),
    ).toHaveCount(0);
    await expect(
      page.getByRole("heading", { name: `同名 Chat ${stamp}`, exact: true }),
    ).toBeVisible();
  }
  const chats = (
    await api(`/api/chats?workspaceId=${workspaceId}`)
  ).chats.filter((c) => c.title === `同名 Chat ${stamp}`);
  assert.equal(chats.length, 2);
  checks.push(
    "two same-name private Chats create distinct persistent sessions",
  );
  const conversationId = new URL(page.url()).searchParams.get("chat");
  const text = `重复输入 ${stamp}`;
  for (let i = 0; i < 2; i++) {
    await closeFeedback();
    await page.getByLabel("消息内容").fill(text);
    await page.getByRole("button", { name: "发送", exact: true }).click();
    await expect(page.getByLabel("消息内容")).toHaveValue("");
  }
  const messages = (
    await api(`/api/conversations/${conversationId}/messages`)
  ).messages.filter((m) => m.text === text);
  assert.equal(messages.length, 2);
  assert.notEqual(messages[0].id, messages[1].id);
  checks.push("two successful identical inputs use distinct message IDs");
  await page.getByRole("button", { name: "个人记忆", exact: true }).click();
  await page.getByLabel("新内容", { exact: true }).fill(`记忆验证 ${stamp}`);
  await page.getByRole("button", { name: "保存记忆", exact: true }).click();
  await expect(page.getByLabel("新内容", { exact: true })).toHaveValue("");
  const memory = await api(`/api/workspaces/${workspaceId}/memory`);
  assert.ok(memory.memory.includes(`记忆验证 ${stamp}`));
  checks.push("personal memory writes to real scoped DSH memory");
  await closeFeedback();
  await page
    .getByRole("button", { name: project.name, exact: true })
    .first()
    .click();
  await page.getByRole("button", { name: "新建事项", exact: true }).click();
  await page.getByLabel("标题", { exact: true }).fill(`讨论事项 ${stamp}`);
  await page
    .getByLabel("目标", { exact: true })
    .fill("先讨论并核对用户动线，尚未交办。");
  await page
    .getByRole("button", { name: "保存并开始讨论", exact: true })
    .click();
  await expect(
    page.getByRole("dialog", { name: "创建事项", exact: true }),
  ).toHaveCount(0);
  await expect(
    page.getByRole("heading", { name: `讨论事项 ${stamp}`, exact: true }),
  ).toBeVisible();
  await page.getByLabel("消息内容").fill(`先保存背景 ${stamp}`);
  await page.getByRole("button", { name: "发送", exact: true }).click();
  await expect(page.getByLabel("消息内容")).toHaveValue("");
  let tasks = (await api(`/api/projects/${project.id}/tasks`)).tasks;
  const task = tasks.find((t) => t.entry.title === `讨论事项 ${stamp}`);
  assert.ok(task);
  assert.equal(task.entry.start, undefined);
  const discussion = (
    await api(`/api/conversations/${task.conversationId}/messages`)
  ).messages;
  assert.equal(discussion.at(-1).effect, "discussion_only");
  checks.push(
    "create discussion-only task and save discussion without dispatch",
  );
  await closeFeedback();
  await page.getByRole("button", { name: "交办此版本", exact: true }).click();
  await expect
    .poll(
      async () =>
        (await api(`/api/projects/${project.id}/tasks`)).tasks.find(
          (t) => t.entry.id === task.entry.id,
        )?.entry.start,
    )
    .toBeTruthy();
  checks.push("explicit version-bound dispatch reaches the same task entry");
  await page.screenshot({
    path: `${output}/project-task-desktop.png`,
    fullPage: true,
  });
  await closeFeedback();
  await page.getByRole("button", { name: "项目设置", exact: true }).click();
  await page.getByText("模型与 GitHub 交付设置", { exact: true }).click();
  await page
    .getByRole("combobox", { name: "任务 Worker", exact: true })
    .click();
  await page.getByRole("option", { name: /worker-test/ }).click();
  await page.getByRole("button", { name: "保存运行设置", exact: true }).click();
  await page.getByText("已保存项目运行设置。", { exact: true }).waitFor();
  checks.push(
    "project Worker model configured through the actual model catalog and settings API",
  );
  await closeFeedback();
  await page.getByRole("button", { name: "任务", exact: true }).click();
  await page.getByRole("button", { name: "新建事项", exact: true }).click();
  await page.getByLabel("标题", { exact: true }).fill(`实施事项 ${stamp}`);
  await page
    .getByLabel("目标", { exact: true })
    .fill("生成产物并核对完整批准与问题处理动线。");
  await select("事项开始方式", "立即交办，提出方案");
  await page.getByRole("button", { name: "创建并交办", exact: true }).click();
  await expect(
    page.getByRole("dialog", { name: "创建事项", exact: true }),
  ).toHaveCount(0);
  await page
    .getByRole("button", { name: "批准这版方案", exact: true })
    .waitFor({ timeout: 60000 });
  await expect(page.getByText(/AI 过程暂不可读取/)).toHaveCount(0, {timeout:15000});
  await page.screenshot({
    path: `${output}/plan-approval-desktop.png`,
    fullPage: true,
  });
  await page.getByRole("button", { name: "批准这版方案", exact: true }).click();
  await page.getByLabel("回答任务问题").waitFor({ timeout: 60000 });
  await page.getByLabel("回答任务问题").fill("保持 result.txt 命名。");
  await page.getByRole("button", { name: "提交回答", exact: true }).click();
  const implementationId = new URL(page.url()).searchParams.get("task");
  await expect
    .poll(
      async () =>
        (await api(`/api/projects/${project.id}/tasks`)).tasks.find(
          (t) => t.entry.id === implementationId,
        )?.runtime?.ended?.outcome,
      { timeout: 60000 },
    )
    .toBe("completed");
  checks.push(
    "version-bound plan approval, real DSH Bash artifact, question answer and completion",
  );
  await closeFeedback();
  await page.getByRole("button", { name: "文件与差异", exact: true }).click();
  await page
    .getByRole("dialog", { name: "任务文件与产物", exact: true })
    .waitFor();
  await page
    .getByRole("dialog", { name: "任务文件与产物", exact: true })
    .getByRole("button", { name: "result.txt", exact: true })
    .click();
  await page.getByText("verified", { exact: true }).waitFor();
  await page
    .getByRole("dialog", { name: "任务文件与产物", exact: true })
    .getByRole("button", { name: "关闭设置窗口", exact: true })
    .click();
  checks.push("completed task file button opens actual node artifact");
  await page.getByRole("button", { name: "任务", exact: true }).click();
  await page.getByRole("button", { name: "新建事项", exact: true }).click();
  await page.getByLabel("标题", { exact: true }).fill(`暂停事项 ${stamp}`);
  await page.getByLabel("目标", { exact: true }).fill("LONG_TASK");
  await select("事项开始方式", "立即交办，提出方案");
  await page.getByRole("button", { name: "创建并交办", exact: true }).click();
  await page
    .getByRole("button", { name: "批准这版方案", exact: true })
    .waitFor({ timeout: 60000 });
  await page.getByRole("button", { name: "暂停", exact: true }).click();
  await page.getByText(/任务已暂停。新的有效输入/).waitFor({ timeout: 30000 });
  await closeFeedback();
  await page.getByRole("button", { name: "更多任务操作", exact: true }).click();
  await page.getByRole("button", { name: "终止任务", exact: true }).click();
  await page.getByRole("button", { name: "确认终止", exact: true }).click();
  await expect(
    page.getByRole("dialog", { name: "终止任务", exact: true }),
  ).toHaveCount(0);
  await page.getByRole("button", { name: "过程与工具", exact: true }).click();
  await page.getByText("原会话的公开过程与工具结果", { exact: true }).waitFor();
  checks.push(
    "pause retains task, explicit stop and stopped-task history remain readable",
  );
  await page.getByRole("button", { name: "项目群", exact: true }).click();
  await page.getByLabel("消息内容").fill(`群讨论 ${stamp}`);
  await select("本条消息的处理方式", "仅讨论");
  await page.getByRole("button", { name: "发送", exact: true }).click();
  await expect(page.getByLabel("消息内容")).toHaveValue("");
  checks.push("project group discussion uses its own persistent conversation");
  await closeFeedback();
  await page.getByLabel("消息内容").fill(`请交办一次只读调查 ${stamp}`);
  await select("本条消息的处理方式", "交给 AI 处理");
  await page.getByRole("button", { name: "发送", exact: true }).click();
  await page
    .getByText("先调查并提交方案，等待批准。", { exact: true })
    .waitFor({ timeout: 60000 });
  await page
    .getByRole("button", { name: "查看关联任务", exact: true })
    .first()
    .waitFor();
  checks.push(
    "project group shows actual scoped Router replies and linked task navigation",
  );
  await page.setViewportSize({ width: 390, height: 844 });
  await page.waitForTimeout(300);
  await closeFeedback();
  await page.screenshot({
    path: `${output}/project-group-mobile.png`,
    fullPage: true,
  });
  assert.equal(
    await page.evaluate(
      () => document.documentElement.scrollWidth <= window.innerWidth,
    ),
    true,
    "mobile viewport has no horizontal document overflow",
  );
  checks.push("390px project group has no horizontal document overflow");
  assert.deepEqual(errors, []);
  await writeFile(
    `${output}/checks.json`,
    JSON.stringify(
      {
        checks,
        messageRequests: requests.map((r) => ({ path: r.path, id: r.body.id })),
        errors,
        mode: "real Go and DSH; deterministic fixture model, no real LLM quality claim",
      },
      null,
      2,
    ),
  );
  console.log(JSON.stringify({ checks, output, errors }, null, 2));
} catch (error) {
  await page
    .screenshot({ path: `${output}/failure.png`, fullPage: true })
    .catch(() => {});
  console.error(
    JSON.stringify(
      {
        completed: checks,
        errors,
        pageText: (await page.locator("body").innerText()).slice(-6000),
      },
      null,
      2,
    ),
  );
  throw error;
} finally {
  await browser.close();
}
