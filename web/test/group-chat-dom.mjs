import assert from "node:assert/strict";
import { mkdtemp, rm } from "node:fs/promises";
import { fileURLToPath, pathToFileURL } from "node:url";
import { join } from "node:path";
import { build, stop } from "esbuild";
import { JSDOM } from "jsdom";

const root = fileURLToPath(new URL("..", import.meta.url));
const temporary = await mkdtemp(join(root, ".group-chat-test-"));
const dom = new JSDOM('<!doctype html><html><body></body></html>', { url: "https://relay.test/", pretendToBeVisual: true });
for (const key of ["window", "document", "navigator", "HTMLElement", "HTMLDialogElement", "HTMLInputElement", "Element", "Node", "Event", "CustomEvent", "MessageEvent", "MouseEvent", "KeyboardEvent", "MutationObserver", "localStorage", "sessionStorage", "location", "customElements", "CSSStyleSheet", "Document", "ShadowRoot", "DocumentFragment", "DOMParser", "NodeFilter"])
  Object.defineProperty(globalThis, key, { configurable: true, value: dom.window[key] });
for (const key of Object.getOwnPropertyNames(dom.window))
  if (/^HTML.*Element$/.test(key) && !(key in globalThis)) Object.defineProperty(globalThis, key, { configurable: true, value: dom.window[key] });
globalThis.getComputedStyle = dom.window.getComputedStyle.bind(dom.window);
globalThis.requestAnimationFrame = dom.window.requestAnimationFrame.bind(dom.window);
globalThis.cancelAnimationFrame = dom.window.cancelAnimationFrame.bind(dom.window);
globalThis.IS_REACT_ACT_ENVIRONMENT = true;
globalThis.ResizeObserver = class { observe() {} unobserve() {} disconnect() {} };
window.matchMedia = () => ({ matches: false, addEventListener() {}, removeEventListener() {} });
HTMLElement.prototype.scrollIntoView = function () {};
HTMLElement.prototype.hasPointerCapture = () => false;
HTMLElement.prototype.setPointerCapture = function () {};
HTMLElement.prototype.releasePointerCapture = function () {};
HTMLDialogElement.prototype.showModal = function () { this.setAttribute("open", ""); };
HTMLDialogElement.prototype.close = function () { this.removeAttribute("open"); };
globalThis.EventSource = class extends window.EventTarget {
  constructor() { super(); this.timer = setTimeout(() => this.onopen?.(), 0); }
  close() { clearTimeout(this.timer); }
};

const project = { id: "p", name: "测试项目", ownerId: "owner", members: ["member"], admins: [], accessVersion: 1 };
const group = { id: "group", kind: "project_group", projectId: "p", title: "项目群", context: {}, version: 1 };
const human = { id: "one", text: "原始群消息", actorId: "member", sequence: 1, createdAt: "2026-11-12T00:00:00Z", effect: "discussion_only", deliveryState: "saved", delivery: "discussion_only" };
const ai = { id: "ai", text: "原始 AI 群回复", createdAt: "2026-11-12T00:00:01Z", kind: "reply" };
let task, createBody, collaborationBody, sentBody, askedBody;
const assistantMessages = [];
const assistant = { id: "assistant", kind: "project_assistant", projectId: "p", title: "项目助手", context: {}, version: 1 };
let groupPreviewCalls = 0;
const messages = [human];
globalThis.fetch = async (path, options = {}) => {
  const url = new URL(path, location.origin), method = options.method || "GET";
  const body = options.body ? JSON.parse(options.body) : undefined;
  const json = data => new Response(JSON.stringify(data), { headers: { "Content-Type": "application/json" } });
  if (url.pathname === "/api/connections") return json({ nodes: [] });
  if (url.pathname === "/api/projects/p") return json(project);
  if (url.pathname === "/api/projects/p/group") return json(group);
  if (url.pathname === "/api/projects/p/assistant") return json(assistant);
  if (url.pathname === "/api/conversations/assistant/messages") {
    if (method === "POST") {
      askedBody = body;
      const message = { ...body, sequence: assistantMessages.length + 1, actorId: "owner", createdAt: new Date().toISOString(), effect: "router", deliveryState: "accepted",
        runtimeDelivery: { state: "failed", decision: "ignore", reason: "项目助手未将本条消息建立为任务；消息已保留。" } };
      assistantMessages.push(message); return json(message);
    }
    return json({ messages: assistantMessages, next: assistantMessages.length, hasMore: false, replies: assistantMessages.length ? [{ id: "answer", text: "这两条说的是同一个问题。", createdAt: new Date().toISOString(), kind: "answer" }] : [], repliesStatus: "available" });
  }
  if (url.pathname === "/api/projects/p/tasks") {
    if (method === "GET") return json({ tasks: task ? [task] : [] });
    createBody = body;
    task = { entry: { ...body, ownerId: "owner", projectId: "p", version: 1, collaborationVersion: 1,
      messageSource: { conversationId: "group", messages: [{ ...human, kind: "message" }, { ...ai, kind: "reply" }] } },
      conversationId: "discussion", allowedActions: ["dispatch"], runtimeStatus: "unbound" };
    return json(task);
  }
  if (url.pathname.endsWith("/collaboration")) {
    collaborationBody = body;
    Object.assign(task.entry, { participants: body.participants, syncToGroup: body.syncToGroup, collaborationVersion: body.version + 1 });
    return json(task.entry);
  }
  if (url.pathname === "/api/conversations/discussion") return json({ id: "discussion", kind: "task", projectId: "p", taskId: task.entry.id, title: task.entry.title, context: {}, version: 1 });
  if (url.pathname.endsWith("/messages/preview")) {
    if (url.pathname.includes("/group/")) groupPreviewCalls++;
    return json({ effect: body.delivery === "ai" ? "router" : "discussion_only", reason: "保存群消息" });
  }
  if (url.pathname.endsWith("/messages")) {
    if (method === "POST") {
      sentBody = body;
      const message = { ...body, sequence: messages.length + 1, actorId: "owner", createdAt: new Date().toISOString(), effect: body.delivery === "ai" ? "router" : "discussion_only", deliveryState: "saved",
        ...(body.delivery === "ai" ? { runtimeDelivery: { state: "failed", decision: "ignore", reason: "项目助手未将本条消息建立为任务；消息已保留。" } } : {}) };
      messages.push(message); return json(message);
    }
    const isGroup = url.pathname.includes("/group/"), after = Number(url.searchParams.get("after") || 0);
    return json({ messages: isGroup ? messages.filter(message => message.sequence > after) : [], next: isGroup ? messages.length : 0, hasMore: false,
      replies: isGroup ? [ai] : [], taskUpdates: isGroup && task?.entry.syncToGroup ? [{ id: task.entry.id, title: task.entry.title, status: "讨论中", createdAt: "2026-11-12T00:00:02Z" }] : [] });
  }
  throw new Error(`Unexpected request ${method} ${path}`);
};

let cleanup;
try {
  await build({ stdin: { contents: 'export { ProjectWorkspace } from "./ProjectWorkspace"; export { LiveUpdates } from "./LiveUpdates";', resolveDir: join(root, "src"), loader: "tsx" },
    outfile: join(temporary, "view.mjs"), bundle: true, packages: "external", platform: "node", format: "esm", loader: { ".css": "empty" } });
  stop();
  const React = await import("react");
  const { render, screen, within, waitFor, fireEvent, cleanup: clean } = await import("@testing-library/react");
  cleanup = clean;
  const userEvent = (await import("@testing-library/user-event")).default;
  const user = userEvent.setup({ document });
  const { ProjectWorkspace, LiveUpdates } = await import(pathToFileURL(join(temporary, "view.mjs")));
  function Harness() {
    const [route, setRoute] = React.useState({ section: "group", taskId: "" });
    const onState = React.useCallback(() => {}, []), onConnection = React.useCallback(() => {}, []);
    return React.createElement(LiveUpdates, { onState, onConnection, revision: 1 },
      React.createElement(ProjectWorkspace, { projectId: "p", actorId: "owner", owner: true, ...route, onLeave() {}, onNavigate(taskId, section = "tasks") { setRoute({ taskId, section }); } }));
  }
  render(React.createElement(Harness));
  await screen.findByText("原始群消息");
  await screen.findByRole("heading", { name: "测试项目群" });
  assert.equal(screen.queryByRole("button", { name: "消息处理选项" }), null);
  assert.equal(screen.queryByLabelText("提醒项目成员"), null);
  const composer = screen.getByRole("textbox", { name: "消息内容" });
  await user.type(composer, "@mem");
  await screen.findByRole("option", { name: "member", exact: true });
  await user.keyboard("{Enter}");
  assert.equal(sentBody, undefined, "Enter must select a mention without sending the message");
  assert.equal(composer.value, "@member ");
  await user.type(composer, "请看一下");
  await user.keyboard("{Enter}");
  await waitFor(() => assert.deepEqual(sentBody?.mentions, ["member"]));
  assert.equal(sentBody.delivery, "discussion_only", "ordinary @ messages never request AI handling");
  await waitFor(() => assert.equal(composer.value, ""));
  await user.type(composer, "@owner");
  await user.keyboard("{Tab}");
  await user.clear(composer);
  await user.type(composer, "不带提及");
  const beforeNewline = messages.length;
  await user.keyboard("{Shift>}{Enter}{/Shift}");
  assert.equal(messages.length, beforeNewline);
  await user.type(composer, "第二行");
  await user.keyboard("{Enter}");
  await waitFor(() => assert.equal(sentBody?.text, "不带提及\n第二行"));
  assert.equal(sentBody.mentions, undefined, "deleting visible text removes its notification target");
  await waitFor(() => assert.equal(composer.value, ""));
  await user.type(composer, "@all");
  await screen.findByRole("option", { name: "全体成员" });
  await user.keyboard("{Enter}");
  await user.type(composer, "同步一下");
  await user.keyboard("{Enter}");
  await waitFor(() => assert.equal(sentBody?.mentionAll, true));
  assert.equal(sentBody.delivery, "discussion_only", "@all does not request AI handling");
  await waitFor(() => assert.equal(composer.value, ""));
  await user.type(composer, "输入法确认");
  const beforeComposition = messages.length;
  fireEvent.keyDown(composer, { key: "Enter", isComposing: true, keyCode: 229 });
  assert.equal(messages.length, beforeComposition, "IME composition cannot send a group message");
  await user.clear(composer);
  await user.click(screen.getByRole("button", { name: "回复 项目助手 的消息" }));
  await user.type(composer, "按这个继续讨论{Enter}");
  await waitFor(() => assert.equal(sentBody?.text, "> 回复 项目助手：\n> 原始 AI 群回复\n\n按这个继续讨论"));
  assert.equal(sentBody.replyTo, undefined, "public AI replies are quoted without inventing a discussion-message ID");
  await waitFor(() => assert.equal(composer.value, ""));
  assert.equal(screen.queryByRole("button", { name: "请 AI 处理" }), null, "the group composer has no AI button; messages are handed over from the message itself");
  assert.equal(groupPreviewCalls, 0, "typing and sending group messages never ask a model to classify them");
  // Right-click a message: the same menu opens at the pointer and hands the
  // message to the project assistant's shared conversation.
  fireEvent.contextMenu(screen.getByRole("article", { name: "member 的消息", exact: true }), { clientX: 40, clientY: 40 });
  await user.click(await screen.findByRole("button", { name: "交给项目助手" }));
  await waitFor(() => assert.equal(askedBody?.delivery, "ai"));
  assert.match(askedBody.text, /> member：原始群消息/);
  await screen.findByText("这两条说的是同一个问题。");
  assert.equal(screen.queryByText("项目助手未将本条消息建立为任务；消息已保留。"), null, "answering without a task is not shown as a failure");
  await user.click(screen.getByRole("button", { name: "项目群", exact: true }));
  await screen.findByRole("heading", { name: "测试项目群" });
  assert.equal(screen.queryByRole("button", { name: "共同讨论", exact: true }), null);
  assert.equal(screen.queryByRole("button", { name: "多选群消息创建任务" }), null);
  await user.click(within(screen.getByRole("article", { name: "member 的消息", exact: true })).getByRole("button", { name: "多选 member 的消息" }));
  assert.equal(screen.getByRole("checkbox", { name: "选择 member 的第 1 条消息" }).checked, true);
  await user.click(screen.getByRole("checkbox", { name: "选择项目助手的消息 ai" }));
  await user.click(within(screen.getByRole("toolbar", { name: "选择群消息" })).getByRole("button", { name: "创建任务" }));
  let dialog = screen.getByRole("dialog", { name: "从群消息创建任务" });
  await user.clear(within(dialog).getByLabelText("标题"));
  await user.type(within(dialog).getByLabelText("标题"), "从群聊选择的任务");
  assert.equal(within(dialog).getByLabelText("同步到项目群").checked, false);
  await user.click(within(dialog).getByLabelText("member"));
  await user.click(within(dialog).getByLabelText("owner"));
  await user.click(within(dialog).getByLabelText("同步到项目群"));
  await user.click(within(dialog).getByRole("button", { name: "保存并开始讨论" }));
  await screen.findByRole("heading", { name: "从群聊选择的任务" });
  assert.deepEqual(createBody.source, { conversationId: "group", messageIds: ["one"], replyIds: ["ai"] });
  assert.deepEqual(createBody.participants, ["member"]);
  assert.equal(createBody.syncToGroup, true);
  await user.click(screen.getByRole("button", { name: "项目群", exact: true }));
  await screen.findByRole("article", { name: "同步任务：从群聊选择的任务" });
  await user.type(screen.getByRole("textbox", { name: "消息内容" }), "普通群聊仍然可用");
  await user.click(screen.getByRole("button", { name: "发送", exact: true }));
  await screen.findByText("普通群聊仍然可用");
  assert.equal(sentBody.delivery, "discussion_only");
  await user.click(screen.getByRole("button", { name: "查看任务", exact: true }));
  await screen.findByRole("heading", { name: "从群聊选择的任务" });
  await user.click(screen.getByRole("button", { name: "参与人员", exact: true }));
  dialog = screen.getByRole("dialog", { name: "参与人员与群同步" });
  await user.click(within(dialog).getByLabelText("同步到项目群"));
  await user.click(within(dialog).getByRole("button", { name: "保存", exact: true }));
  await waitFor(() => assert.ok(collaborationBody));
  assert.deepEqual(collaborationBody, { version: 1, participants: ["member"], syncToGroup: false });
  console.log("PASS group chat: inline @ and @all, mention removal, keyboard/IME, mixed message selection, task creation and group sync");
} finally { cleanup?.(); stop(); dom.window.close(); await rm(temporary, { recursive: true, force: true }); }
