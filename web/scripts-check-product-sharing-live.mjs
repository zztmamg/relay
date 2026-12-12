import assert from "node:assert/strict";
import { readFile, mkdir, writeFile } from "node:fs/promises";
import { chromium, expect } from "@playwright/test";
import { browserOptions } from "./test/browser-options.mjs";

const metadata = JSON.parse(
  await readFile(process.env.RELAY_UI_PREVIEW_METADATA, "utf8"),
);
const origin = process.env.RELAY_UI_URL || "http://127.0.0.1:5178";
if (new URL(origin).hostname !== "127.0.0.1")
  throw new Error("Only the isolated loopback preview is allowed.");
const output = "/tmp/relay-ui-workflows-evidence";
await mkdir(output, { recursive: true });
const browser = await chromium.launch(browserOptions),
  page = await browser.newPage({ viewport: { width: 1440, height: 980 } });
page.setDefaultTimeout(15000);
const errors = [],
  checks = [];
page.on("pageerror", (e) => errors.push(e.message));
const select = async (label, name) => {
  await page.getByRole("combobox", { name: label, exact: true }).click();
  await page.getByRole("option", { name, exact: true }).click();
};
const api = (path) =>
  page.evaluate(async (path) => {
    const r = await fetch(path);
    return { status: r.status, value: await r.json() };
  }, path);
const closeFeedback = async () => {
  for (const b of await page
    .getByRole("button", { name: /^收起.*反馈$/ })
    .all())
    if (await b.isVisible()) await b.click();
};
try {
  await page.goto(origin);
  await page.getByRole("button", { name: "我是所有者，使用恢复令牌", exact: true }).click();
  await page.getByLabel("所有者恢复令牌").fill(metadata.ownerToken);
  await page.getByRole("button", { name: "登录", exact: true }).click();
  await page.getByRole("button", { name: "新项目", exact: true }).click();
  const title = `共享退出验证 ${Date.now().toString(36)}`;
  await page.getByLabel("项目名称", { exact: true }).fill(title);
  await page.getByLabel("项目目录", { exact: true }).fill(metadata.directory);
  await page.getByRole("button", { name: "创建项目", exact: true }).click();
  await page.getByRole("heading", { name: title, exact: true }).waitFor();
  const projectId = new URL(page.url()).searchParams.get("project");
  checks.push("create logical project through actual product API");
  await page.getByRole("button", { name: "节点与连接", exact: true }).click();
  await page
    .getByRole("combobox", { name: "将 local 共享给项目", exact: true })
    .waitFor();
  await select("将 local 共享给项目", title);
  await page.getByRole("button", { name: "共享节点", exact: true }).click();
  await expect
    .poll(
      async () =>
        ((await api("/api/nodes/local/shares")).value.shares || []).find(
          (s) => s.projectId === projectId,
        )?.state,
    )
    .toBe("active");
  checks.push("node owner explicitly shares local node with selected project");
  await closeFeedback();
  await page.getByRole("button", { name: title, exact: true }).click();
  await page.getByRole("button", { name: "项目设置", exact: true }).click();
  await page.getByLabel("成员账号", { exact: true }).fill("member");
  await page.getByRole("button", { name: "保存成员关系", exact: true }).click();
  await expect
    .poll(async () =>
      ((await api(`/api/projects/${projectId}`)).value.members || []).includes(
        "member",
      ),
    )
    .toBe(true);
  await closeFeedback();
  await page.getByLabel("成员账号", { exact: true }).fill("member");
  await select("成员角色", "转交所有权");
  await page.getByRole("button", { name: "保存成员关系", exact: true }).click();
  await expect
    .poll(async () => (await api(`/api/projects/${projectId}`)).value.ownerId)
    .toBe("member");
  checks.push(
    "add member then transfer project ownership with actual version checks",
  );
  await closeFeedback();
  await page.getByRole("button", { name: "退出项目", exact: true }).click();
  await page.getByRole("button", { name: "确认退出项目", exact: true }).click();
  await expect
    .poll(async () => (await api(`/api/projects/${projectId}`)).status)
    .toBe(404);
  checks.push(
    "leave project immediately revokes former member project visibility",
  );
  await page.getByRole("button", { name: "节点与连接", exact: true }).click();
  await expect
    .poll(
      async () =>
        ((await api("/api/nodes/local/shares")).value.shares || []).find(
          (s) => s.projectId === projectId,
        )?.state,
      { timeout: 30000 },
    )
    .toBe("withdrawn");
  checks.push(
    "idle share automatically withdraws after project exit without a second confirmation",
  );
  await page.screenshot({
    path: `${output}/node-sharing-withdrawn-desktop.png`,
    fullPage: true,
  });
  assert.deepEqual(errors, []);
  await writeFile(
    `${output}/sharing-checks.json`,
    JSON.stringify(
      {
        checks,
        errors,
        scope:
          "real Go and DSH; idle node share, not an active remote job or synchronization outage",
      },
      null,
      2,
    ),
  );
  console.log(JSON.stringify({ checks, errors }, null, 2));
} catch (error) {
  await page.screenshot({
    path: `${output}/sharing-failure.png`,
    fullPage: true,
  });
  console.error(
    JSON.stringify(
      {
        checks,
        errors,
        text: (await page.locator("body").innerText()).slice(-4000),
      },
      null,
      2,
    ),
  );
  throw error;
} finally {
  await browser.close();
}
