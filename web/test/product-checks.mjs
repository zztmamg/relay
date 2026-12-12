import assert from "node:assert/strict";
import { createServer } from "vite";
import { chromium, expect } from "@playwright/test";
import { fileURLToPath } from "node:url";
import { browserOptions } from "./browser-options.mjs";

export async function runProductChecks(scenario) {
  const server = await createServer({
    root: fileURLToPath(new URL("..", import.meta.url)),
    server: { host: "127.0.0.1", port: 0 },
  });
  await server.listen();
  const browser = await chromium.launch(browserOptions),
    page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
  page.setDefaultTimeout(10000);
  const errors = [],
    calls = [],
    sent = [];
  page.on("pageerror", (e) => errors.push(e.message));
  const origin = `http://127.0.0.1:${server.httpServer.address().port}`;
  const projects = [
    {
      id: "p",
      name: "项目甲",
      path: "/p",
      node_id: "local",
      ownerId: "owner",
      accessVersion: 1,
      members: ["member"],
      admins: [],
      resources: [],
    },
    {
      id: "q",
      name: "项目乙",
      path: "/q",
      node_id: "local",
      ownerId: "owner",
      accessVersion: 1,
      members: [],
      resources: [],
    },
  ];
  const conversations = {
    assistant: {
      id: "assistant",
      kind: "assistant",
      ownerId: "owner",
      workspaceId: "space",
      title: "个人助手",
      context: {},
      sessionId: "assistant-session",
      version: 1,
      createdAt: new Date().toISOString(),
    },
    "task-conversation": {
      id: "task-conversation",
      kind: "task",
      projectId: "p",
      taskId: "task",
      title: "核查任务",
      context: {},
      version: 1,
      createdAt: new Date().toISOString(),
    },
    group: {
      id: "group",
      kind: "project_group",
      projectId: "p",
      title: "项目群",
      context: {},
      version: 1,
      createdAt: new Date().toISOString(),
    },
  };
  const tasks = [
    {
      entry: {
        id: "task",
        ticketId: "ticket",
        projectId: "p",
        ownerId: "owner",
        version: 1,
        title: "核查任务",
        goal: "检查资料",
        acceptance: "保留证据",
        constraints: "",
        delivery: "",
        start: { inputId: "start" },
        createdAt: new Date().toISOString(),
      },
      conversationId: "task-conversation",
      allowedActions: ["input", "pause", "stop", "discuss"],
      runtimeStatus: "available",
      runtime: {
        id: "ticket",
        sessionId: "worker",
        questions: [],
        plan: {
          version: 1,
          goal: "核查完整来源",
          scope: "只读",
          steps: ["读取资料"],
          acceptance: ["提供证据"],
          completionTarget: "report",
          deliveryTargets: [{ resourceId: "service", kind: "deployment" }],
        },
      },
    },
  ];
  const events = Array.from({ length: 230 }, (_, i) => ({
    seq: i + 1,
    time: Date.now() + i,
    type: "assistant/message",
    data: { content: [{ type: "text", text: `历史回答 ${i + 1}` }] },
    truncated: false,
  }));
  const messages = { assistant: [], "task-conversation": [], group: [] };
  for (const [index, input] of [
    [0, {kind:"human_input", request_id:"legacy-human", text:"迁移前用户原话"}],
    [1, {kind:"human_input", request_id:"already-saved", text:"已保存的用户输入"}],
    [2, {kind:"runtime_context", text:"内部上下文不应出现在列表"}],
  ]) events[index] = {...events[index], type:"user/message", data:{content:[{type:"text",text:JSON.stringify(input)}]}};
  messages.assistant.push({id:"already-saved",conversationId:"assistant",actorId:"owner",sequence:1,text:"已保存的用户输入",delivery:"ai",deliveryState:"accepted",createdAt:new Date(Date.now()-1000).toISOString()});
  let failInput = false,
    failLoad = false,
    failModel = false,
    catalogReads = 0,
    sendDelay = 80,
    model = { provider: "fixture", model: "a" },
    revision = 1;
  let memory = {
    version: 1,
    user: "",
    memory: "",
    limits: { user: 1375, memory: 2200 },
  };
  await page.addInitScript(() => {
    const streams = new Set();
    window.EventSource = class extends EventTarget {
      static CONNECTING = 0; static OPEN = 1; static CLOSED = 2;
      constructor(url) { super(); this.url=url; this.readyState=1; streams.add(this); queueMicrotask(() => this.onopen?.()); }
      close() { this.readyState=2; streams.delete(this); }
    };
    window.relayFixtureFrames = frames => {for(const stream of streams)if(stream.url?.includes('/sessions/'))for(const frame of frames)stream.onmessage?.({data:JSON.stringify(frame),lastEventId:frame.cursor?String(frame.cursor):''});};
    window.relayFixtureUpdate = topics => {
      for (const stream of streams) stream.dispatchEvent(new MessageEvent("resources", { data: JSON.stringify({ topics }) }));
    };
  });
  await page.route("**/api/**", async (route) => {
    const req = route.request(),
      url = new URL(req.url()),
      path = url.pathname;
    calls.push(path);
    const ok = (json) => route.fulfill({ json });
    if (path === "/api/events")
      return route.fulfill({
        contentType: "text/event-stream",
        body: ": fixture\n\n",
      });
    if (path === "/api/state")
      return ok({
        revision,
        actor: { id: "owner", name: "所有者", role: "owner" },
        projects,
        settings: {},
        health: { im: {} },
      });
    if (path === "/api/workspaces")
      return ok({
        workspaces: [
          {
            id: "space",
            name: "个人空间",
            ownerId: "owner",
            version: 1,
            assistantId: "assistant",
            createdAt: new Date().toISOString(),
          },
        ],
      });
    if (path === "/api/workspaces/space/projects")
      return ok({ projects: projects.map((project) => ({ workspaceId: "space", projectId: project.id, pinned: false })) });
    if (path === "/api/accounts")
      return ok({ accounts: [{ id: "owner", username: "owner", name: "所有者", role: "owner" }, { id: "member", name: "成员甲", role: "member" }] });
    if (path === "/api/me") return ok({ actor: { id: "owner", name: "所有者", role: "owner" }, passwordSet: true });
    if (path === "/api/accounts/invites") return ok({ invites: [] });
    if (path === "/api/workspaces/space/assistant")
      return ok(conversations.assistant);
    if (path === "/api/chats") return ok({ chats: [] });
    if (path === "/api/workspaces/space/memory") return ok(memory);
    if (path === "/api/workspaces/space/memory/operations") {
      memory = {
        ...memory,
        memory: req.postDataJSON().content,
        version: memory.version + 1,
      };
      return ok({
        id: req.postDataJSON().id,
        version: memory.version,
        current: memory,
      });
    }
    if (path === "/api/inbox")
      return ok({ notifications: [], unavailableProjects: [] });
    if (path === "/api/connections")
      return ok({ nodes: [], providers: [], dingtalk: { enabled: false } });
    if (path === "/api/superagent/models") {
      catalogReads++;
      return ok({
        catalog: {
          groups: [
            {
              id: "fixture",
              name: "测试模型",
              models: [
                { id: "a", name: "模型 A" },
                { id: "b", name: "模型 B" },
              ],
            },
          ],
          failures: [],
        },
        unavailable: [],
      });
    }
    if (path === "/api/conversations/assistant/session/model") {
      if (failModel)
        return route.fulfill({
          status: 503,
          json: { error: "模型配置无法保存。".repeat(50) },
        });
      model = req.postDataJSON();
      return ok({ model });
    }
    const match = path.match(/^\/api\/conversations\/([^/]+)(?:\/(.*))?$/);
    if (match) {
      const id = match[1],
        tail = match[2];
      if (!tail)
        return conversations[id]
          ? ok(conversations[id])
          : route.fulfill({ status: 404, json: { error: "会话不可访问" } });
      if (tail === "messages/preview") {
        const input = req.postDataJSON();
        return ok({
          effect:
            input.delivery === "discussion_only"
              ? "discussion_only"
              : id === "assistant"
                ? "assistant"
                : id === "group"
                  ? "router"
                  : "worker",
          reason: "按当前讨论关系投递",
        });
      }
      if (tail === "messages") {
        if (req.method() === "GET") {
          if (failLoad)
            return route.fulfill({
              status: 503,
              json: { error: "讨论读取失败。".repeat(60) },
            });
          const after = Number(url.searchParams.get("after") || 0),
            limit = Number(url.searchParams.get("limit") || 200),
            rows = (messages[id] || [])
              .filter((m) => m.sequence > after)
              .slice(0, limit);
          return ok({
            messages: rows,
            updates: (messages[id] || []).filter(message => url.searchParams.getAll("refresh").includes(message.id)),
            next: rows.at(-1)?.sequence || after,
            hasMore: (messages[id] || []).some(
              (m) => m.sequence > (rows.at(-1)?.sequence || after),
            ),
            ...(id === "group"
              ? {
                  replies: [
                    {
                      id: "reply",
                      text: "Router 已关联核查任务",
                      kind: "reply",
                      ticketId: "ticket",
                      createdAt: new Date().toISOString(),
                    },
                  ],
                  repliesStatus: "available",
                }
              : {}),
          });
        }
        const body = req.postDataJSON();
        sent.push(body);
        await new Promise((r) => setTimeout(r, sendDelay));
        if (failInput)
          return route.fulfill({
            status: 503,
            json: { error: "消息投递失败。".repeat(60) },
          });
        const old = messages[id].find((m) => m.id === body.id);
        if (old) return ok(old);
        const message = {
          ...body,
          conversationId: id,
          inputId: body.id,
          actorId: "owner",
          sequence: messages[id].length + 1,
          source: "web",
          createdAt: new Date().toISOString(),
          effect:
            body.delivery === "discussion_only"
              ? "discussion_only"
              : id === "assistant"
                ? "assistant"
                : "worker",
          deliveryState: "accepted",
          runtimeDelivery: { state: "queued" },
        };
        messages[id].push(message);
        return ok(message);
      }
      if (tail === "session") {
        const list =
          id === "assistant"
            ? events
            : [
                {
                  seq: 1,
                  time: Date.now(),
                  type: "assistant/message",
                  data: {
                    content: [{ type: "text", text: "Worker 已读取完整资料" }],
                  },
                  truncated: false,
                },
              ];
        const after = Number(url.searchParams.get("after") || -1),
          limit = Number(url.searchParams.get("limit") || 100),
          rows = list.filter((e) => e.seq > after).slice(0, limit);
        return ok({
          sessionId: id === "assistant" ? "assistant-session" : "worker",
          events: rows,
          facts: [],
          nextAfter: rows.at(-1)?.seq || after,
          hasMore: list.some((e) => e.seq > (rows.at(-1)?.seq || after)),
          model: { lastUsed: model, next: model },
        });
      }
      if (tail === "follow")
        return ok({ following: req.postDataJSON().following });
    }
    const pm = path.match(/^\/api\/projects\/(p|q)(?:\/(.*))?$/);
    if (pm) {
      const id = pm[1],
        tail = pm[2];
      if (!tail) return ok(projects.find((p) => p.id === id));
      if (tail === "tasks") {
        if (req.method() === "GET")
          return ok({ tasks: id === "p" ? tasks : [] });
        const input = req.postDataJSON(),
          task = {
            entry: {
              ...input,
              version: 1,
              projectId: id,
              ownerId: "owner",
              createdAt: new Date().toISOString(),
            },
            conversationId: "new-conversation",
            allowedActions: ["discuss", "dispatch"],
            runtimeStatus: "unbound",
          };
        tasks.push(task);
        conversations["new-conversation"] = {
          id: "new-conversation",
          kind: "task",
          projectId: id,
          taskId: input.id,
          title: input.title,
          context: {},
          version: 1,
        };
        messages["new-conversation"] = [];
        return ok(task);
      }
      if (tail === "group") return ok(conversations.group);
      if (tail === "sessions")
        return ok({
          runtime: {
            sessions: [
              { sessionId: "router", role: "router", activity: "idle" },
            ],
          },
          chats: [],
          runtimeStatus: "available",
        });
      if (tail?.endsWith("/approval")) {
        const value = req.postDataJSON();
        assert.equal(value.version, 1);
        tasks[0].runtime.plan.approval = { actorId: "owner" };
        return ok({});
      }
      if (tail?.endsWith("/pause")) {
        tasks[0].runtime.pause = { state: "paused" };
        return ok({});
      }
      if (tail?.endsWith("/stop")) {
        tasks[0].runtime.ended = { by: "human", outcome: "cancelled" };
        tasks[0].runtime.executionStop = { state: "stopped" };
        tasks[0].allowedActions = ["discuss"];
        return ok({});
      }
      if (tail?.endsWith("/dispatch")) return ok({ id: "task", version: 1 });
      if (tail?.endsWith("/follow")) return ok({ following: true });
      if (tail === "mcp") return ok({ servers: [] });
      if (tail === "wiki") return ok({ enabled: false, canManage: true });
    }
    if (path.startsWith("/api/sessions/"))
      return ok({
        sessionId: "router",
        events: [],
        facts: [],
        hasMore: false,
        nextAfter: 0,
      });
    if (path.startsWith("/api/superagent/projects/"))
      return ok({ project: { routerModel: null, workerModel: null } });
    return route.fulfill({
      status: 404,
      json: { error: "Unimplemented test route " + path },
    });
  });
  async function closeFeedback() {
    for (const button of await page
      .getByRole("button", { name: /^收起.*反馈$/ })
      .all())
      if (await button.isVisible()) await button.click();
  }
  try {
    if (scenario === "snapshot") {
      // Visual baseline: open the main screens with the fixture data and save
      // one screenshot each, so two builds can be compared pixel by pixel.
      const out = process.env.RELAY_SNAPSHOT_DIR;
      assert.ok(out, "RELAY_SNAPSHOT_DIR is required");
      const pages = {
        personal: "/",
        project: "/?view=superagent&project=p",
        task: "/?view=superagent&project=p&task=task",
        group: "/?view=superagent&project=p&section=group",
        wiki: "/?view=superagent&project=p&section=wiki",
        "project-settings": "/?view=superagent&project=p&section=settings",
        nodes: "/?view=nodes",
        settings: "/?view=settings",
      };
      for (const width of [1280, 390]) {
        await page.setViewportSize({ width, height: 900 });
        for (const [name, path] of Object.entries(pages)) {
          await page.goto(origin + path);
          await page.waitForLoadState("networkidle").catch(() => {});
          await page.waitForTimeout(600);
          await page.addStyleTag({ content: "*,*::before,*::after{animation:none!important;transition:none!important;caret-color:transparent!important}" });
          await page.screenshot({ path: `${out}/${name}-${width}.png`, fullPage: true });
        }
      }
    } else if (scenario === "experience") {
      await page.goto(origin);
      await page.getByText("历史回答 230", {exact:true}).waitFor();
      const at=Date.now()+1000;
      const live=[{seq:240,time:at,type:'assistant/message',data:{content:[{type:'text',text:'我已定位问题，接下来检查读取路径。'}]}},{seq:241,time:at+1,type:'tool/call',data:{callId:'read-one',name:'read',arguments:JSON.stringify({file_path:'/project/runtime/src/plugin.ts'})}},{seq:242,time:at+2,type:'tool/result',data:{callId:'read-one',content:[{type:'text',text:'文件内容：已读取配置与会话处理逻辑。'}]}}];
      await page.evaluate(({live})=>window.relayFixtureFrames([{type:'events',events:live},{type:'status',running:true,children:[{id:'child',label:'检查存储',parentId:'assistant-session',mode:'continuable',activity:'running',task:'核查记录保存和分页。',latestAction:'read internal/store/store.go',result:'已经确认记录按 scope 查询。'}],projections:{contextPressure:{projectedTokens:41000,contextWindow:100000},contextBreakdown:{systemTokens:1000,toolsTokens:3000,messageTokens:30000},inbox:{'next-turn':[{id:'pending',content:[{type:'text',text:JSON.stringify({kind:'human_input',text:'请再检查重连'})}]}]}}}]),{live});
      await expect(page.getByText('我已定位问题，接下来检查读取路径。',{exact:true})).toBeVisible();
      await expect(page.locator('.agent-tool-summary')).toContainText('/project/runtime/src/plugin.ts');
      await page.locator('.agent-tool-summary').click();
      await expect(page.locator('.agent-tool-details')).toContainText('已读取配置');
      const composer=page.locator('.product-composer');
      const before=await composer.boundingBox();
      await page.evaluate(()=>window.relayFixtureFrames([{type:'stream',attempt:'one',content:[{type:'text',text:'这是还在生成中的回答。'}]}]));
      await expect(page.locator('.agent-stream')).toContainText('这是还在生成中的回答');
      assert.equal((await composer.boundingBox()).y,before.y);
      await page.getByRole('button', { name: '选择模型与思考等级', exact: true }).click();
      await expect(page.getByText('已用约 41%')).toBeVisible();
      await page.keyboard.press('Escape');
      for(const width of [1280,390]){
        await page.setViewportSize({width,height:900});
        await page.getByRole('button',{name:/队友/}).click();
        await expect(page.getByRole('region',{name:'协作团队'})).toContainText('核查记录保存和分页');
        assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),'no horizontal overflow');
        await page.screenshot({path:`/tmp/relay-experience-${width}.png`,fullPage:true});
        await page.getByRole('region',{name:'协作团队'}).getByRole('button',{name:'关闭',exact:true}).click();
      }
    } else if (scenario === "personal") {
      await page.goto(origin);
      await page.getByText("历史回答 230", { exact: true }).waitFor();
      await expect(page.locator('.product-timeline').getByText('迁移前用户原话',{exact:true})).toHaveCount(1);
      await expect(page.locator('.product-timeline').getByText('已保存的用户输入',{exact:true})).toHaveCount(1);
      await expect(page.locator('.product-timeline').getByText('内部上下文不应出现在列表',{exact:true})).toHaveCount(0);
      assert.equal(catalogReads, 0);
      const input = page.getByLabel("消息内容"),
        composer = page.locator(".product-composer"),
        scroll = page.locator(".product-timeline");
      await expect
        .poll(() =>
          scroll.evaluate((e) => e.scrollHeight - e.scrollTop - e.clientHeight),
        )
        .toBeLessThan(3);
      await scroll.evaluate((e) => (e.scrollTop = 100));
      await page
        .getByRole("button", { name: "回到最新消息", exact: true })
        .waitFor();
      const reading = await scroll.evaluate((e) => e.scrollTop);
      events.push({
        seq: 231,
        time: Date.now() + 1000,
        type: "assistant/message",
        data: { content: [{ type: "text", text: "追加回答" }] },
        truncated: false,
      });
      await page.evaluate(() => window.relayFixtureUpdate(["conversation:assistant"]));
      await page.getByText("追加回答", { exact: true }).waitFor();
      assert.equal(await scroll.evaluate((e) => e.scrollTop), reading);
      await page
        .getByRole("button", { name: "回到最新消息", exact: true })
        .click();
      await input.fill("保留草稿");
      // Leave the chat and come back: the unsent draft is kept.
      await page.getByRole("button", { name: "个人记忆", exact: true }).click();
      await page.getByRole("button", { name: "个人助手", exact: true }).click();
      await expect(input).toHaveValue("保留草稿");
      await page.reload();
      await expect(input).toHaveValue("保留草稿");
      for (const width of [1280, 390]) {
        await page.setViewportSize({ width, height: 900 });
        await page.waitForTimeout(250);
        await input.scrollIntoViewIfNeeded();
        const before = await composer.boundingBox();
        failInput = true;
        sendDelay = 350;
        await page.getByRole("button", { name: "发送", exact: true }).click();
        await expect(input).toHaveAttribute("readonly", "");
        await page
          .getByRole("alert")
          .filter({ hasText: "消息投递失败" })
          .waitFor();
        assert.deepEqual(await composer.boundingBox(), before);
        assert.equal(await input.inputValue(), "保留草稿");
        const failedId = sent.at(-1).id;
        await closeFeedback();
        failInput = false;
        await page.getByRole("button", { name: "发送", exact: true }).click();
        await expect(input).toHaveValue("");
        assert.equal(sent.at(-1).id, failedId);
        await closeFeedback();
        await input.fill("保留草稿");
        await page.getByRole("button", { name: "发送", exact: true }).click();
        await expect(input).toHaveValue("");
        assert.notEqual(sent.at(-1).id, failedId);
        await closeFeedback();
        await input.fill("保留草稿");
        await page.waitForTimeout(400);
        await expect(page.getByRole("button", { name: "查看发送预览" })).toHaveCount(0);
        assert.equal(calls.some((p) => p.endsWith("/messages/preview")), false);
        assert.equal(
          await page.evaluate(
            () => document.documentElement.scrollWidth <= innerWidth,
          ),
          true,
        );
        // The model menu applies a choice immediately; a failure keeps the
        // menu open and shows why.
        await page
          .getByRole("button", { name: "选择模型与思考等级", exact: true })
          .click();
        const modelMenu = page.getByRole("dialog", { name: "模型与思考等级" });
        await modelMenu.locator("[data-pane=model]").click();
        await modelMenu.getByRole("menuitemradio", { name: /模型 B/ }).waitFor();
        failModel = true;
        await modelMenu.getByRole("menuitemradio", { name: /模型 B/ }).click();
        await page
          .getByRole("alert")
          .filter({ hasText: "模型配置无法保存" })
          .waitFor();
        await closeFeedback();
        failModel = false;
        // Dismissing the error also closes the menu; open it again to retry.
        if (!(await modelMenu.isVisible())) {
          await page.getByRole("button", { name: "选择模型与思考等级", exact: true }).click();
          await modelMenu.locator("[data-pane=model]").click();
        }
        await modelMenu.getByRole("menuitemradio", { name: /模型 B/ }).click();
        await page.getByRole("button", { name: "选择模型与思考等级", exact: true }).filter({ hasText: "模型 B" }).waitFor();
        assert.equal(model.model, "b");
        await page.screenshot({
          path: `/tmp/relay-product-personal-${width}.png`,
        });
      }
    } else if (scenario === "navigation") {
      await page.goto(origin + "/?view=superagent&project=p");
      await page.getByRole("button", { name: /核查任务/ }).click();
      await page
        .getByRole("heading", { name: "核查任务", exact: true })
        .waitFor();
      assert.equal(new URL(page.url()).searchParams.get("task"), "task");
      await page.reload();
      await page
        .getByRole("heading", { name: "核查任务", exact: true })
        .waitFor();
      await page
        .getByRole("button", { name: "返回任务列表", exact: true })
        .click();
      await page.goBack();
      await page
        .getByRole("heading", { name: "核查任务", exact: true })
        .waitFor();
      await page.getByRole("button", { name: "项目群", exact: true }).click();
      await page.getByText("Router 已关联核查任务").waitFor();
      await page
        .getByRole("button", { name: "查看关联任务", exact: true })
        .click();
      await page
        .getByRole("heading", { name: "核查任务", exact: true })
        .waitFor();
      await page.goto(origin + "/?view=superagent&project=p&task=missing");
      await page.getByText("此事项不存在或你已无权访问。").waitFor();
      assert.equal(await page.getByLabel("消息内容").count(), 0);
      await page
        .getByRole("button", { name: "返回项目任务", exact: true })
        .click();
      await page.getByRole("button", { name: "新建事项", exact: true }).click();
      await page.getByLabel("标题", { exact: true }).fill("新增事项");
      await page.getByLabel("目标", { exact: true }).fill("先讨论");
      await page
        .getByRole("button", { name: "保存并开始讨论", exact: true })
        .click();
      await page
        .getByRole("heading", { name: "新增事项", exact: true })
        .waitFor();
      assert.ok(new URL(page.url()).searchParams.get("task"));
    } else {
      await page.goto(origin + "/?view=tasks&task=old&agent=old");
      await page.getByLabel("消息内容").waitFor();
      assert.equal(new URL(page.url()).searchParams.get("view"), "superagent");
      assert.equal(new URL(page.url()).searchParams.get("task"), null);
      // Projects are opened from the project view, not the personal page.
      await page.goto(origin + "/?view=superagent&project=p");
      await page.getByRole("button", { name: /核查任务/ }).click();
      await page.getByText(/会发布服务：service/).waitFor();
      await page
        .getByRole("button", { name: "批准这版方案", exact: true })
        .click();
      await closeFeedback();
      await page.getByRole("button", { name: "暂停", exact: true }).click();
      await page.getByText(/任务已暂停。可以直接继续/).waitFor();
      // Continuing sends an explicit request to the task's assistant.
      await page.getByRole("button", { name: "继续实施", exact: true }).click();
      await closeFeedback();
      assert.equal(sent.at(-1).text, "请按已批准的方案继续实施。");
      assert.equal(sent.at(-1).delivery, "ai");
      await page
        .getByRole("button", { name: "过程与工具", exact: true })
        .click();
      await page.getByText("Worker 已读取完整资料", { exact: true }).waitFor();
      await page.getByRole("button", { name: "更多任务操作", exact: true }).click();
      await page.getByRole("button", { name: "终止任务", exact: true }).click();
      await page.getByRole("button", { name: "确认终止", exact: true }).click();
      await closeFeedback();
      assert.equal(await page.getByRole("button", { name: "继续实施", exact: true }).count(), 0, "a stopped task cannot be continued");
      await page.getByRole("button", { name: "共同评论", exact: true }).click();
      await page.getByLabel("消息内容").fill("停止后仅讨论");
      await page.getByRole("button", { name: "发送", exact: true }).click();
      await expect(page.getByLabel("消息内容")).toHaveValue("");
      assert.equal(sent.at(-1).delivery, "discussion_only");
      await page.getByRole("button", { name: "项目设置", exact: true }).click();
      await page
        .getByRole("button", { name: "MCP 工具配置", exact: true })
        .click();
      await page.getByRole("button", { name: "添加服务", exact: true }).click();
      await expect(
        page.getByRole("checkbox", { name: "允许任务助手使用" }),
      ).toBeChecked();
      await page
        .getByRole("dialog", { name: "添加项目 MCP 服务" })
        .getByRole("button", { name: "取消", exact: true })
        .click();
      await page
        .getByRole("dialog", { name: "项目工具" })
        .getByRole("button", { name: "关闭设置窗口" })
        .click();
      await page.setViewportSize({ width: 390, height: 844 });
      await page.getByRole("button", { name: "打开导航与设置" }).click();
      // On a phone, "项目" keeps the drawer open on the project list;
      // choosing a project closes it.
      await page.getByRole("button", { name: "项目", exact: true }).click();
      await page.getByRole("button", { name: "打开项目 项目甲", exact: true }).click();
      assert.equal(
        await page.locator("#workspace-navigation").getAttribute("inert"),
        "",
      );
      assert.equal(
        await page.evaluate(
          () => document.documentElement.scrollWidth <= innerWidth,
        ),
        true,
      );
      assert.equal(
        calls.some(
          (p) =>
            p === "/api/runtimes" ||
            p.startsWith("/api/agents/") ||
            p.startsWith("/api/tasks/"),
        ),
        false,
      );
    }
    assert.deepEqual(errors, []);
    console.log(
      `Product ${scenario}: actual UI interactions, scoped routes and recovery checks passed.`,
    );
  } catch (error) {
    await page.screenshot({
      path: `/tmp/relay-product-${scenario}-failure.png`,
      fullPage: true,
    });
    console.error((await page.locator("body").innerText()).slice(-3500));
    throw error;
  } finally {
    await browser.close();
    await server.close();
  }
}
