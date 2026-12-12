import { useEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import {
  Brain,
  Inbox,
  MessageSquare,
  PanelLeftClose,
  Search,
  Sparkles,
  X,
} from "lucide-react";
import { request } from "./api";
import { AccessDecision } from "./NodeAccess";
import { Button } from "./ui/Button";
import { Select } from "./ui/Select";
import { FeedbackPopover } from "./ui/FeedbackPopover";
import { SettingsDialog, hostChoices, useConnections } from "./Connections";
import { assistantSetup } from "./SetupGuide";
import { AppLink } from "./ui/AppLink";
import { ProductConversation } from "./ProductConversation";
import {
  completeOperation,
  enc,
  json,
  stableId,
  useOperation,
  useResource,
  useInbox,
  useUnreadCount,
  type Conversation,
  type Workspace,
  type ProductProject,
  type Schema,
} from "./product";
import { MarkdownMessage } from "./Conversation";
import "./personal-workspace.css";
import sidebar from "./ui/DshSessionSidebar.module.css";
import { Sidebar, SidebarHeader } from "./ui/Sidebar";
import sidebarStyle from "./ui/Sidebar.module.css";
import type { WorkspaceScopeData } from "./WorkspaceScope";

export type PersonalRoute = {
  workspace?: string;
  conversation?: string;
  section?: string;
};

function useSharedChatNodes(project?: string) {
  const result = useResource<{ nodes: Schema["ProjectNode"][] }>(
    project ? `/api/projects/${enc(project)}/nodes` : undefined, 5000, ["nodes"],
  );
  // A primary binding predating explicit shares is imported on first use.
  // The control host stays owner-only even when visible to project members.
  const nodes = (result.data?.nodes || []).filter(node =>
    node.id !== "local" && !node.owned && node.ready && node.chatAllowed !== false &&
    (node.share ? node.share.state === "active" && !node.share.requireApproval : node.primary),
  );
  return { ...result, nodes };
}
// The first sentence of a notification, without internal ids or machine paths.
function inboxLine(text: string) {
  const first = text.replace(/`/g, "").trim().split(/(?<=[。！？!?])\s*/)[0] || text;
  const plain = first.replace(/[，,]?\s*原始来源 trigger \S+?(?=[。，,]|$)/g, "").replace(/\s*\/(?:private\/)?(?:tmp|opt|home|Users)\/\S+/g, "").trim();
  return plain.length > 120 ? plain.slice(0, 120) + "…" : plain;
}

export function PersonalWorkspace({
  actorId,
  owner,
  scope,
  projects,
  route,
  onNavigate,
  onTask,
  sidebarMount,
  onCollapse,
}: {
  actorId: string;
  owner: boolean;
  scope: WorkspaceScopeData;
  projects: ProductProject[];
  route: PersonalRoute;
  onNavigate: (route: PersonalRoute) => void;
  onTask: (project: string, task: string, section?: string) => void;
  sidebarMount: HTMLElement | null;
  onCollapse: () => void;
}) {
  const unread = useUnreadCount();
  // The count is also in the tab title, so it is visible from another tab.
  useEffect(() => {
    document.title = unread > 0 ? `(${unread}) Relay` : "Relay";
  }, [unread]);
  const workspace = scope.workspace;
  const [showArchived, setShowArchived] = useState(false);
  const chats = useResource<{ chats: Conversation[] }>(
    workspace ? `/api/chats?workspaceId=${enc(workspace.id)}${showArchived ? "&archived=true" : ""}` : undefined,
    5000,
  );
  const assistant = useResource<Conversation>(
    workspace ? `/api/workspaces/${enc(workspace.id)}/assistant` : undefined,
  );
  const selected = workspace ? route.conversation || assistant.data?.id : undefined;
  const conversationResource = useResource<Conversation>(
    selected ? `/api/conversations/${enc(selected)}` : undefined,
    5000,
  );
  const conversation = {
    ...conversationResource,
    data: conversationResource.data?.workspaceId === workspace?.id ? conversationResource.data : undefined,
    error: conversationResource.data && conversationResource.data.workspaceId !== workspace?.id
      ? "该会话不属于当前工作空间。" : conversationResource.error,
  };
  const [dialog, setDialog] = useState<"chat" | "">("");
  const [name, setName] = useState(""),
    [projectId, setProjectId] = useState(""),
    [selectedNode, setSelectedNode] = useState(""),
    [directory, setDirectory] = useState("");
  const op = useOperation();
  const section = ["chat", "memory", "inbox"].includes(route.section || "") ? route.section! : "chat";
  const config = useConnections();
  const own = hostChoices(config.data, owner, actorId).filter(node => node.ready);
  const ownIds = new Set(own.map(node => node.id));
  const context = conversation.data?.kind === "chat" ? conversation.data.context : undefined;
  const currentNode = context?.nodeId || "local";
  const existingShare = useSharedChatNodes(context && !ownIds.has(currentNode) ? context.projectId : undefined);
  const work = config.data && assistantSetup(config.data, actorId, owner);
  const checking = "正在确认工作节点…";
  const sendBlocked = config.error || existingShare.error ? "节点暂不可读取，请重试。" : !config.data ? checking :
    conversation.data?.kind === "assistant" ? work?.message :
    context && !ownIds.has(currentNode) && !existingShare.nodes.some(node => node.id === currentNode)
      ? context.projectId && !existingShare.data && !existingShare.error ? checking
        : "这个会话的节点暂不可用。你可以查看历史，或选择其他节点新建会话。" : undefined;
  const project = projects.find(item => item.id === projectId);
  const shared = useSharedChatNodes(dialog ? projectId : undefined);
  const choices = [...own, ...shared.nodes.map(node => ({ id: node.id, label: `${node.name} · 项目共享` }))];
  const preferred = project ? project.node_id || "local" : config.data?.work_node || (owner ? "local" : "");
  const nodeId = choices.find(item => item.id === (selectedNode || preferred))?.id || "";
  const chatHint = config.error || shared.error ? "节点暂不可读取，请重试。" :
    !config.data || projectId && !shared.data ? checking :
    nodeId ? "会话仅你可见。助手会在所选节点上工作。" :
    choices.length ? "请选择这次会话使用的节点。" :
    projectId ? "该项目没有可直接使用的节点。需申请的节点不能用于私人会话。" :
    "请先接入自己的节点，或选择有可用共享节点的项目。";
  const canCreate = !!name.trim() && !!nodeId && !config.error && !shared.error && (!projectId || !!shared.data) && !op.busy;
  const [chatQuery, setChatQuery] = useState("");
  const [chatSearchExpanded, setChatSearchExpanded] = useState(false);
  const chatSearchRoot = useRef<HTMLDivElement>(null);
  const chatSearchInput = useRef<HTMLInputElement>(null);
  const chatSearchTrigger = useRef<HTMLButtonElement>(null);
  const query = chatQuery.trim().toLocaleLowerCase();
  const [historyHits,setHistoryHits]=useState<{content:string;metadata:{conversationId:string;sequence:number}}[]>([]);
  useEffect(()=>{const abort=new AbortController();if(!query||!workspace){setHistoryHits([]);return}const timer=setTimeout(()=>{void request<{results:typeof historyHits}>(`/api/workspaces/${enc(workspace.id)}/history/search?query=${encodeURIComponent(query)}`,{signal:abort.signal}).then(value=>setHistoryHits(value.results)).catch(()=>{if(!abort.signal.aborted)setHistoryHits([])})},350);return()=>{clearTimeout(timer);abort.abort()}},[query,workspace?.id]);
  const visibleChats = (chats.data?.chats || []).filter((chat) =>
    `${chat.title} ${projects.find((project) => project.id === chat.context.projectId)?.name || ""}`
      .toLocaleLowerCase().includes(query),
  );
  useEffect(() => {
    if (chatSearchExpanded) chatSearchInput.current?.focus({ preventScroll: true });
  }, [chatSearchExpanded]);
  useEffect(() => {
    if (!chatSearchExpanded) return;
    const dismiss = (event: MouseEvent) => {
      if (!(event.target instanceof Node) || chatSearchRoot.current?.contains(event.target)) return;
      chatSearchInput.current?.blur();
      if (!query) setChatSearchExpanded(false);
    };
    document.addEventListener("click", dismiss);
    return () => document.removeEventListener("click", dismiss);
  }, [chatSearchExpanded, query]);
  const closeChatSearch = () => {
    setChatQuery("");
    setChatSearchExpanded(false);
    chatSearchTrigger.current?.focus({ preventScroll: true });
  };
  const navigate = (value: PersonalRoute) =>
    onNavigate({ workspace: workspace?.id, ...value });
  async function save() {
    if (!canCreate) return;
    const value = await op.run(
      async () => {
        if (dialog === "chat") {
          const body = {
            title: name.trim(),
            workspaceId: workspace!.id,
            context: { projectId, nodeId, directory },
          };
          const value = await request<Conversation>(
            "/api/chats",
            json("POST", {
              ...body,
              id: stableId(`relay:new-chat:${actorId}`, JSON.stringify(body)),
            }),
          );
          completeOperation(`relay:new-chat:${actorId}`);
          chats.refresh();
          navigate({ conversation: value.id, section: "chat" });
        }
        return true;
      },
      "已保存。",
    );
    if (value) {
      setDialog("");
      setName("");
    }
  }
  return (
    <section
      className="product-personal personal-workspace"
      aria-label="个人空间"
    >
      {sidebarMount && createPortal(<Sidebar id="personal-space-navigation">
        <SidebarHeader title={workspace?.name || "个人空间"} actions={
          <Button type="button" variant="plain" className={sidebarStyle.iconButton} aria-label="收起会话导航" title="收起会话导航"
            aria-controls="context-navigation" onClick={onCollapse}><PanelLeftClose size={16} /></Button>
        } />
        <div className={sidebarStyle.body}>
        <Button
          type="button"
          variant="plain"
          className={sidebar.newSession}
          disabled={!workspace}
          title="换个话题，保留原对话"
          onClick={() => {
            setName("");
            setProjectId("");
            setSelectedNode("");
            setDirectory("");
            op.clear();
            setDialog("chat");
          }}
        >
          {/* DeepSeek ui-primitives new-chat-outline, MIT; notice in DshSessionSidebar.module.css. */}
          <svg width="14" height="14" viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.5" aria-hidden="true">
            <path d="M2.37091 11.2501C1.58745 9.89288 1.32067 8.29835 1.61969 6.76006C1.91872 5.22177 2.76342 3.8433 3.99826 2.87846C5.2331 1.91362 6.77494 1.42737 8.33988 1.50925C9.90482 1.59113 11.3875 2.23562 12.5149 3.32406C13.6425 4.41269 14.3387 5.87206 14.4754 7.4334C14.612 8.99474 14.18 10.5529 13.2587 11.8209C12.3375 13.0888 10.9891 13.9813 9.46194 14.3337C8.18691 14.628 6.85895 14.5294 5.64989 14.0605C5.1712 13.8748 4.76962 13.4932 4.26534 13.3967C3.67413 13.2835 2.95257 13.5598 2.03794 14.3337" />
            <path d="M8 5V11M5 8H11" />
          </svg>
          新建会话
        </Button>
        <nav className={sidebarStyle.navigation} aria-label="个人空间功能">
          <Button
            type="button" variant="plain" className={sidebarStyle.row}
            aria-current={
              section === "chat" && !route.conversation ? "page" : undefined
            }
            onClick={() => navigate({ section: "chat" })}
          >
            <Sparkles size={16} />
            <span>个人助手</span>
          </Button>
          <Button
            type="button" variant="plain" className={sidebarStyle.row}
            aria-current={section === "inbox" ? "page" : undefined}
            onClick={() => navigate({ section: "inbox" })}
          >
            <Inbox size={16} />
            <span>收件箱</span>
            {unread > 0 && <span className="product-unread" aria-label={`${unread} 条未读`}>{unread > 99 ? "99+" : unread}</span>}
          </Button>
          <Button
            type="button" variant="plain" className={sidebarStyle.row}
            aria-current={section === "memory" ? "page" : undefined}
            onClick={() => navigate({ section: "memory" })}
          >
            <Brain size={16} />
            <span>个人记忆</span>
          </Button>
        </nav>
        <section className={sidebar.region} aria-labelledby="personal-chat-title">
          <div className={sidebar.header} data-searching={chatSearchExpanded}>
            <h3 id="personal-chat-title" className={sidebar.label}>{showArchived ? "已归档" : "会话"}</h3>
            <Button type="button" variant="plain" className={sidebar.archiveToggle} aria-pressed={showArchived}
              title={showArchived ? "回到会话列表" : "查看已归档的会话"} onClick={() => setShowArchived(!showArchived)}>
              {showArchived ? "返回" : "已归档"}
            </Button>
            <div className={sidebar.searchSlot}>
              <div ref={chatSearchRoot} className={sidebar.search} onClick={() => {
                setChatSearchExpanded(true);
                chatSearchInput.current?.focus({ preventScroll: true });
              }}>
                <Button ref={chatSearchTrigger} type="button" variant="plain" className={sidebar.searchButton}
                  aria-label="搜索会话" title="搜索会话" aria-expanded={chatSearchExpanded} aria-controls="personal-chat-search"
                  onClick={() => setChatSearchExpanded(true)}>
                  <Search size={chatSearchExpanded ? 11 : 14} strokeWidth={1.5} aria-hidden="true" />
                </Button>
                <input ref={chatSearchInput} id="personal-chat-search" className={sidebar.searchInput}
                  type="text" role="searchbox" aria-label="搜索会话" aria-hidden={!chatSearchExpanded}
                  placeholder="搜索会话" autoComplete="off" spellCheck={false} maxLength={500}
                  value={chatQuery} tabIndex={chatSearchExpanded ? 0 : -1}
                  onChange={(event) => setChatQuery(event.target.value)}
                  onKeyDown={(event) => {
                    if (event.key !== "Escape") return;
                    event.stopPropagation();
                    closeChatSearch();
                  }} />
                {chatSearchExpanded && <Button type="button" variant="plain" className={sidebar.clearButton}
                  aria-label="清空并收起搜索" title="清空并收起搜索"
                  onClick={(event) => { event.stopPropagation(); closeChatSearch(); }}>
                  <X size={14} strokeWidth={1.5} aria-hidden="true" />
                </Button>}
              </div>
            </div>
          </div>
          <div className={sidebar.list}>
            {!!query&&historyHits.map(hit=><Button key={`${hit.metadata.conversationId}:${hit.metadata.sequence}`} variant="plain" className={sidebar.sessionRow} onClick={()=>{sessionStorage.setItem('relay:history-target',JSON.stringify(hit.metadata));navigate({conversation:hit.metadata.conversationId,section:'chat'});window.dispatchEvent(new Event('relay-history-target'))}}><Search size={14}/><span className={sidebar.title}>{hit.content}</span></Button>)}
            {visibleChats.map((c) => {
              const projectName = projects.find((project) => project.id === c.context.projectId)?.name;
              return <Button key={c.id} type="button" variant="plain" className={sidebar.sessionRow}
                title={c.title} aria-current={selected === c.id && section === "chat" ? "page" : undefined}
                onClick={() => navigate({ conversation: c.id, section: "chat" })}>
                <MessageSquare size={16} strokeWidth={1.5} aria-hidden="true" />
                <span className={sidebar.title}>{c.title}</span>
                {projectName && <small className={sidebar.project}>{projectName}</small>}
              </Button>;
            })}
            {chats.data && !chats.data.chats.length && (
              <p className={sidebar.empty}>{showArchived ? "没有已归档的会话" : "还没有会话"}</p>
            )}
            {chats.data && chats.data.chats.length > 0 && !visibleChats.length && (
              <p className={sidebar.empty}>没有匹配的会话</p>
            )}
          </div>
        </section>
        </div>
      </Sidebar>, sidebarMount)}
      <div className="product-main">
        {section === "chat" && (
          <>
            {conversation.data ? (
              <ProductConversation
                key={conversation.data.id}
                conversation={conversation.data}
                actorId={actorId}
                sendBlocked={sendBlocked}
                onTask={onTask}
                archiveProjects={projects}
                onRefresh={() => { conversation.refresh(); chats.refresh(); }}
              />
            ) : (
              <div className="product-empty">
                <Sparkles size={30} />
                <p>
                  {conversation.error
                    ? "会话暂不可读取，请刷新重试。"
                    : "正在读取会话…"}
                </p>
                <Button onClick={conversation.refresh}>重新读取</Button>
              </div>
            )}
          </>
        )}
        {section === "memory" && workspace && (
          <MemoryPanel key={workspace.id} workspace={workspace} />
        )}
        {section === "inbox" && (
          <InboxPanel
            onTask={onTask}
            onConversation={async (id) => {
              const c = await request<Conversation>(
                `/api/conversations/${enc(id)}`,
              );
              if (c.projectId)
                onTask(
                  c.projectId,
                  c.taskId || "",
                  c.kind === "project_group" ? "group" : c.kind === "project_assistant" ? "assistant" : "tasks",
                );
              else navigate({ conversation: c.id, section: "chat" });
            }}
          />
        )}
      </div>
      {dialog && (
        <SettingsDialog
          title="新建会话"
          onClose={() => setDialog("")}
          busy={op.busy}
        >
          <form
            className="modal-form"
            onSubmit={(e) => {
              e.preventDefault();
              void save();
            }}
          >
              <label>
                <span>会话名称</span>
                <input
                  required
                  autoFocus
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                  maxLength={160}
                />
              </label>
                <fieldset>
                  <label>
                    项目上下文
                    <Select
                      aria-label="项目上下文"
                      value={projectId}
                      onValueChange={(id) => {
                        setProjectId(id);
                        setSelectedNode("");
                        setDirectory(projects.find(item => item.id === id)?.path || "");
                      }}
                    >
                      <option value="">不关联项目</option>
                      {projects.map((p) => (
                        <option key={p.id} value={p.id}>
                          {p.name}
                        </option>
                      ))}
                    </Select>
                  </label>
                  <label>
                    起始节点
                    <Select aria-label="起始节点" aria-describedby="chat-node-hint" value={nodeId}
                      onValueChange={id => { if (id) setSelectedNode(id); }} disabled={!choices.length}>
                      <option value="" disabled>{choices.length ? "请选择节点" : "暂无可用节点"}</option>
                      {choices.map(item => <option key={item.id} value={item.id}>{item.label}</option>)}
                    </Select>
                  </label>
                  <div className="field-hint chat-node-hint" id="chat-node-hint" role="status">
                    {chatHint}{" "}
                    {config.error || shared.error
                      ? <Button type="button" variant="plain" className="text-button" onClick={() => { config.refresh(); shared.refresh(); }}>重试</Button>
                      : !choices.length && chatHint !== checking && <AppLink href="?view=nodes">去节点</AppLink>}
                  </div>
                  <label>
                    起始工作目录
                    <input
                      value={directory}
                      onChange={(e) => setDirectory(e.target.value)}
                      placeholder="节点上的绝对路径"
                    />
                  </label>
                </fieldset>
            <footer className="product-inline-actions">
              <Button
                type="button"
                className="button secondary"
                onClick={() => setDialog("")}
              >
                取消
              </Button>
              <Button
                className="button primary"
                type="submit"
                disabled={!canCreate}
              >
                保存
              </Button>
            </footer>
            <FeedbackPopover
              label="保存反馈"
              items={op.feedback ? [{ id: "save", ...op.feedback }] : []}
            />
          </form>
        </SettingsDialog>
      )}
      {!dialog && (
        <FeedbackPopover
          label="个人空间反馈"
          className="product-feedback"
          items={[
            ...((config.error || existingShare.error) && section === "chat" ? [{ id: "nodes", message: "节点暂不可读取。", tone: "error" as const,
              actions: <Button type="button" onClick={() => { config.refresh(); existingShare.refresh(); }}>重试</Button> }] : []),
            ...(op.feedback ? [{ id: "action", ...op.feedback }] : []),
            ...[chats.error, conversation.error]
              .filter(Boolean)
              .map((message, i) => ({
                id: String(i),
                message,
                tone: "error" as const,
              })),
          ]}
        />
      )}
    </section>
  );
}

function MemoryPanel({ workspace }: { workspace: Workspace }) {
  const base = `/api/workspaces/${enc(workspace.id)}/memory`,
    resource = useResource<Schema["Memory"]>(base);
  // What is being added or changed: `old` is the whole entry being edited.
  const [editing, setEditing] = useState<{ target: "user" | "memory"; old?: string; text: string }>();
  const op = useOperation();
  const apply = (body: { target: "user" | "memory"; action: "add" | "patch" | "remove"; content: string; oldText: string }, done: string) => {
    const payload = { expectedVersion: resource.data!.version, ...body };
    return op.run(() => request(`${base}/operations`, json("POST", { ...payload, id: stableId(`relay:memory-operation:${workspace.id}`, JSON.stringify(payload)) })), done)
      .then(value => { if (value) resource.refresh(); return value; });
  };
  return (
    <section className="product-section">
      <header className="product-view-heading">
        <div>
          <span className="eyebrow">{workspace.name}</span>
          <h2>个人记忆</h2>
          <p>助手在这个工作空间的新会话里会带上这些内容。你可以直接让助手“记住”或“忘记”，也可以在这里改。</p>
        </div>
        <Button onClick={resource.refresh}>刷新</Button>
      </header>
      {resource.data && (
        <div className="product-memory-grid">
          {([["user", "关于你", "你的偏好和习惯"], ["memory", "长期事实", "助手需要一直记得的事"]] as const).map(([id, title, hint]) => {
            const entries = resource.data![id] ? resource.data![id].split("\n§\n") : [];
            return (
              <article key={id}>
                <h3>{title}</h3>
                <span>{hint} · 已用 {[...resource.data![id]].length} / {resource.data!.limits[id]} 字符</span>
                <ul className="product-memory-entries">
                  {entries.map((entry, index) => (
                    <li key={`${index}:${entry}`}>
                      <MarkdownMessage text={entry} />
                      <span>
                        <Button variant="ghost" disabled={op.busy} onClick={() => setEditing({ target: id, old: entry, text: entry })}>修改</Button>
                        <Button variant="ghost" disabled={op.busy} onClick={() => void apply({ target: id, action: "remove", content: "", oldText: entry }, "已删除这条记忆。")}>删除</Button>
                      </span>
                    </li>
                  ))}
                  {!entries.length && <li className="is-empty">还没有内容。</li>}
                </ul>
                <Button disabled={op.busy} onClick={() => setEditing({ target: id, text: "" })}>添加一条</Button>
              </article>
            );
          })}
        </div>
      )}
      {editing && (
        <SettingsDialog title={editing.old === undefined ? "添加记忆" : "修改记忆"} onClose={() => setEditing(undefined)} busy={op.busy}>
          <form className="modal-form" onSubmit={event => {
            event.preventDefault();
            const text = editing.text.trim();
            if (!text) return;
            void apply(editing.old === undefined
              ? { target: editing.target, action: "add", content: text, oldText: "" }
              : { target: editing.target, action: "patch", content: text, oldText: editing.old }, "记忆已保存。")
              .then(value => { if (value) setEditing(undefined); });
          }}>
            <label>内容（一条记忆写一件事）
              <textarea autoFocus required rows={5} value={editing.text} onChange={event => setEditing({ ...editing, text: event.target.value })} />
            </label>
            <div className="product-inline-actions">
              <Button type="button" onClick={() => setEditing(undefined)}>取消</Button>
              <Button type="submit" className="button primary" disabled={op.busy || !editing.text.trim() || editing.text.trim() === editing.old}>保存</Button>
            </div>
          </form>
        </SettingsDialog>
      )}
      <FeedbackPopover className="product-feedback" label="记忆操作" items={op.feedback ? [{ id: "memory", ...op.feedback }] : []} />
    </section>
  );
}

function InboxPanel({
  onTask,
  onConversation,
}: {
  onTask: (p: string, t: string) => void;
  onConversation: (id: string) => Promise<void>;
}) {
  const resource = useInbox(),
    op = useOperation();
  const markRead = (ids: string[]) => request("/api/inbox/read", json("POST", { ids })).then(() => resource.refresh());
  const [unread, setUnread] = useState(true);
  const rows = (resource.data?.notifications || []).filter(
    (n) => !unread || !n.read,
  );
  return (
    <section className="product-section">
      <header className="product-view-heading">
        <div>
          <span className="eyebrow">需要你关注</span>
          <h2>收件箱</h2>
          <p>已读只影响个人提醒，不代表批准或处理任务。</p>
        </div>
        <Button disabled={op.busy || !(resource.data?.notifications || []).some(n => !n.read)}
          onClick={() => void op.run(() => markRead((resource.data?.notifications || []).filter(n => !n.read).map(n => n.id)))}>全部标为已读</Button>
      </header>
      <nav className="product-tabs">
        <Button aria-pressed={unread} onClick={() => setUnread(true)}>
          未读
        </Button>
        <Button aria-pressed={!unread} onClick={() => setUnread(false)}>
          全部
        </Button>
      </nav>
      <div className="product-list">
        {rows.map((n) => (
          <article key={n.id} className="product-inbox-item">
            <span className="product-badge">
              {
                {
                  node_access: "节点访问申请",
                  message: "消息",
                  approval: "待批准",
                  question: "待回答",
                  problem: "受阻或失败",
                  result: "任务结果",
                }[n.kind]
              }
            </span>
            {(n.title || n.projectName) && <small className="product-inbox-context">{[n.projectName, n.title].filter(Boolean).join(" · ")}</small>}
            {/* One line here; the full report is on the task page. */}
            {n.nodeAccess ? <AccessDecision item={n.nodeAccess} refresh={resource.refresh} /> :
              <p className="product-inbox-line">{inboxLine(n.text)}</p>}
            <div className="product-inline-actions">
              {(!n.nodeAccess || n.taskId) && <Button
                onClick={() => {
                  // Opening it is reading it.
                  if (!n.read) void markRead([n.id]).catch(() => {});
                  if (n.projectId && n.taskId) onTask(n.projectId, n.taskId);
                  else if (n.conversationId)
                    void op.run(() => onConversation(n.conversationId!));
                }}
              >
                查看事项
              </Button>}
              {!n.read && (
                <Button
                  disabled={op.busy}
                  onClick={() =>
                    void op
                      .run(
                        () =>
                          request(
                            "/api/inbox/read",
                            json("POST", { ids: [n.id] }),
                          ),
                        "已标记为已读。",
                      )
                      .then((v) => {
                        if (v) resource.refresh();
                      })
                  }
                >
                  标为已读
                </Button>
              )}
            </div>
          </article>
        ))}
        {resource.data && !rows.length && (
          <div className="product-empty">
            <Inbox size={30} />
            <h3>暂时没有{unread ? "未读" : ""}提醒</h3>
            <p>关注任务后，方案、问题与结果会汇集到这里。</p>
          </div>
        )}
      </div>
      <FeedbackPopover
        label="收件箱反馈"
        items={[
          ...(op.feedback ? [{ id: "action", ...op.feedback }] : []),
          ...(resource.error
            ? [{ id: "read", message: resource.error, tone: "error" as const }]
            : []),
          ...(resource.data?.unavailableProjects.length
            ? [
                {
                  id: "unavailable",
                  message: "部分项目运行状态暂不可读取，提醒可能不完整。",
                  tone: "warning" as const,
                },
              ]
            : []),
        ]}
      />
    </section>
  );
}

