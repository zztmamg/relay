import { type ReactNode, useEffect, useRef, useState } from "react";
import {
  ArrowLeft,
  Check,
  CirclePause,
  FolderOpen,
  MessageSquare,
  Plus,
  RefreshCw,
  List,
  Columns3,
  Search,
  ChevronRight,
  MoreHorizontal,
  PanelRight,
  Circle,
  CircleCheck,
  Clock3,
  CircleStop,
  CircleAlert,
  X,
} from "lucide-react";
import * as Popover from "@radix-ui/react-popover";
import "./project-workspace.css";
import { request } from "./api";
import { Button } from "./ui/Button";
import { AppLink } from "./ui/AppLink";
import { DisclosureSummary } from "./ui/DisclosureSummary";
import { Select } from "./ui/Select";
import { FeedbackPopover } from "./ui/FeedbackPopover";
import { SettingsDialog, useHostNames } from "./Connections";
import { MarkdownMessage } from "./Conversation";
import { ProductConversation, ProcessView, type SelectedTaskMessages } from "./ProductConversation";
import { SuperagentFiles, useFilePanel } from "./SuperagentFiles";
import { WikiPanel } from "./Wiki";
import { ProjectWikiLinks } from "./WikiLinks";
import { Deployments } from "./Deployments";
import { ProjectToolsPanel } from "./ProjectTools";
import { ProjectNodes, type ProjectNode } from "./ProjectNodes";
import { ProjectGroupBinding } from "./ProjectGroupBinding";
import { ModelChoice } from "./Superagent";
import {
  completeOperation,
  dateText,
  deliveryIssue,
  enc,
  json,
  stableId,
  taskStage,
  useOperation,
  useResource,
  type ProductProject,
  errorText,
  type ProductTask,
  type Conversation,
  type Message,
  type Schema,
} from "./product";
import { usePeople } from "./people";

async function sendToAssistant(conversationId: string, id: string, text: string) {
  const message = await request<Message>(`/api/conversations/${enc(conversationId)}/messages`,
    json("POST", { id, text, delivery: "ai" }));
  const issue = deliveryIssue(message);
  if (issue) throw new Error(`${issue} 可重试同一条消息。`);
  if (message.deliveryState !== "accepted") throw new Error("助手尚未确认接收，请先核对会话记录。");
  return message;
}

function matchesTaskFilter(task: ProductTask, filter: string) {
  return filter === "all" ||
    filter === "discussion" && !task.entry.start && !task.runtime ||
    filter === "ended" && !!task.runtime?.ended ||
    filter === "active" && !!(task.entry.start || task.runtime) && !task.runtime?.ended;
}

function taskGroup(task: ProductTask) {
  if (task.runtimeStatus === "unavailable") return "unknown";
  if (!task.entry.start && !task.runtime) return "discussion";
  if (task.runtime?.ended) return "ended";
  if (!task.runtime?.plan?.approval || task.runtime.pause || task.runtime.queue?.reason || task.runtime.questions?.some(q=>!q.answer) || task.runtime.report?.state === "blocked") return "waiting";
  return "active";
}

function TaskCollection({tasks,layout,onOpen}:{tasks:ProductTask[];layout:"list"|"board";onOpen:(id:string)=>void}) {
  const people = usePeople();
  const groups = [["discussion","讨论中"],["waiting","待处理"],["active","进行中"],["ended","已结束"],["unknown","状态待核对"]];
  return <div className={`project-task-collection project-task-collection--${layout}`}>
    {groups.filter(([id])=>layout === "board" ? id !== "unknown" || tasks.some(t=>taskGroup(t)===id) : tasks.some(t=>taskGroup(t)===id)).map(([id,label])=>{
      const rows=tasks.filter(t=>taskGroup(t)===id);
      const StatusIcon=id === "ended" ? CircleCheck : id === "active" || id === "waiting" ? Clock3 : Circle;
      return <section className="project-task-group" data-group={id} key={id}>
        <header><StatusIcon size={14}/><strong>{label}</strong><span>{rows.length}</span></header>
        <div>{rows.map(task=>{
          const ended=task.runtime?.ended;
          const tone=ended?.by === "human" ? "stopped" : ended?.outcome === "completed" ? "completed" : ended ? "other-ended" : id;
          const RowIcon=tone === "stopped" ? CircleStop : tone === "other-ended" ? CircleAlert : StatusIcon;
          return <Button key={task.entry.id} className="project-issue-row" data-tone={tone} onClick={()=>onOpen(task.entry.id)}>
          <RowIcon className="project-issue-status" size={15}/>
          <span className="project-issue-text"><strong>{task.entry.title}</strong>{layout === "board" && <small>{task.entry.goal}</small>}</span>
          <span className="project-issue-stage">{taskStage(task)}</span>
          <span className="project-issue-person" title={`创建者：${people.name(task.entry.ownerId)}`}>{people.name(task.entry.ownerId).slice(0,1).toUpperCase()}</span>
          <time>{dateText(task.entry.updatedAt || task.entry.createdAt)}</time>
        </Button>})}{layout === "board" && !rows.length && <p className="project-column-empty">暂无任务</p>}</div>
      </section>;
    })}
    {!tasks.length && layout === "list" && <div className="project-list-empty"><Search size={22}/><span>没有匹配的任务</span></div>}
  </div>;
}

export function ProjectWorkspace({
  projectId,
  taskId,
  section = "tasks",
  actorId,
  owner,
  onNavigate,
  onLeave,
}: {
  projectId: string;
  taskId?: string;
  section?: string;
  actorId: string;
  owner: boolean;
  onNavigate: (task: string, section?: string) => void;
  onLeave: () => void;
}) {
  const people = usePeople();
  const [revision, setRevision] = useState<{ entryId: string; version: number; reason: string; decided: boolean }>();
  const [dispatchFailure, setDispatchFailure] = useState<{ id: string; reason: string }>();
  const hostNames = useHostNames();
  const base = `/api/projects/${enc(projectId)}`,
    project = useResource<ProductProject>(base, 10000),
    tasks = useResource<{ tasks: ProductTask[] }>(`${base}/tasks`, 3000);
  const task = tasks.data?.tasks.find(
    (t) => t.entry.id === taskId || t.entry.ticketId === taskId,
  );
  const [create, setCreate] = useState(false),
    [editing, setEditing] = useState(false),
    [deploy, setDeploy] = useState(false),
    [tools, setTools] = useState(false),
    [stop, setStop] = useState(false);
  const [sourceSelection, setSourceSelection] = useState<SelectedTaskMessages>();
  const [collaborationOpen, setCollaborationOpen] = useState(false);
  const [filter, setFilter] = useState("all");
  const [layout, setLayout] = useState<"list" | "board">("list");
  const [query, setQuery] = useState("");
  const filePanel = useFilePanel();
  const files = filePanel.mounted;
  // Changing breakpoints must not move a focused approval target after navigation.
  const [details, setDetails] = useState(() => ({ visible: window.innerWidth > 700, animate: false }));
  const showDetails = details.visible;
  const setShowDetails = (visible: boolean) => setDetails({ visible, animate: true });
  const detailsButton = useRef<HTMLButtonElement>(null);
  const detailsPanel = useRef<HTMLDivElement>(null);
  const [discussionRequest, setDiscussionRequest] = useState(0);
  useEffect(() => {
    let wide = window.innerWidth > 700;
    setDetails({ visible: wide, animate: false });
    filePanel.reset();
    setDiscussionRequest(0);
    const resize = () => {
      if (wide === (window.innerWidth > 700)) return;
      wide = !wide;
      if (!wide && detailsPanel.current?.contains(document.activeElement)) detailsButton.current?.focus();
      setDetails({ visible: wide, animate: false });
    };
    window.addEventListener("resize", resize);
    return () => window.removeEventListener("resize", resize);
  }, [taskId]);
  const closeDetails = () => {
    setShowDetails(false);
    detailsButton.current?.focus();
  };
  useEffect(() => {
    if (files || !showDetails || !taskId || window.innerWidth > 700) return;
    detailsPanel.current?.focus({ preventScroll: true });
    const escape = (event: KeyboardEvent) => {
      if (event.key === "Escape" && !event.defaultPrevented && !document.querySelector("dialog[open]")) closeDetails();
    };
    window.addEventListener("keydown", escape);
    return () => window.removeEventListener("keydown", escape);
  }, [files, showDetails, taskId]);
  const op = useOperation();
  const conversation = useResource<Conversation>(
    section === "group"
      ? `${base}/group`
      : section === "assistant"
      ? `${base}/assistant`
      : task
        ? `/api/conversations/${enc(task.conversationId)}`
        : undefined,
    5000,
    [`project:${projectId}`],
  );
  const admin =
    project.data?.ownerId === actorId ||
    !!project.data?.admins?.includes(actorId) ||
    (owner && !!project.data && !project.data.accessVersion);
  const revising = revision && revision.entryId === task?.entry.id && revision.version === task.runtime?.plan?.version;
  const failedDispatch = task && !task.runtime && !task.entry.start?.acceptedAt &&
    (task.entry.startFailure || (dispatchFailure?.id === taskId && dispatchFailure?.reason));
  const repairDirectory = admin && owner && project.data?.path === ""
    ? <Button onClick={() => { op.clear(); onNavigate("", "settings"); }}>去补全工作目录</Button> : undefined;
  const members = [
    ...new Set(
      [
        project.data?.ownerId,
        ...(project.data?.admins || []),
        ...(project.data?.members || []),
      ].filter(Boolean) as string[],
    ),
  ];
  const mutate = async (path: string, body: unknown, text: string) => {
    if (tasks.error || !tasks.data) {
      op.report("任务当前状态暂不可读取，请刷新后重试操作。");
      return;
    }
    const value = await op.run(
      () =>
        request(
          `${base}/tasks/${enc(task!.entry.id)}/${path}`,
          json("POST", body),
        ),
      text,
    );
    if (value) {
      if (path === "dispatch") setDispatchFailure(undefined);
      tasks.refresh();
      conversation.refresh();
    }
    return value;
  };
  const dispatch = () => {
    if (task) void mutate("dispatch", { version: task.entry.version }, "此版本已交办，等待方案。");
  };
  return (
    <ProjectWikiLinks key={projectId} projectId={projectId}>
    <section className="product-project" aria-label="项目工作台" data-section={section} data-task={!!taskId} data-details={showDetails} data-animate-details={details.animate && !files || undefined}>
      <header className="project-page-header">
        <div className="project-breadcrumb">
          <span>项目</span><ChevronRight size={13}/>
          <Button onClick={() => onNavigate("", "tasks")}>{project.data?.name || "项目"}</Button>
          <ChevronRight size={13}/><strong>{{tasks:"任务",assistant:"项目助手",group:"项目群",sessions:"会话",wiki:"Wiki",settings:"项目设置"}[section]}</strong>
        </div>
        <div className="project-feedback-slot">
          <FeedbackPopover
            side="bottom"
            label="项目反馈"
            items={[
              ...(op.feedback && !revising && !stop ? [{ id: "action", ...op.feedback,
                actions: section === "group" && op.feedback.tone === "error" ? repairDirectory : undefined }] : []),
              ...(failedDispatch && !op.feedback ? [{
                id: "dispatch", tone: "error" as const,
                message: `事项已保存，${task?.entry.start ? "交办结果待核对。" : "交办失败。"}${failedDispatch}`,
                actions: repairDirectory || (task?.allowedActions.includes("dispatch") &&
                  <Button disabled={op.busy} onClick={dispatch}>重试交办</Button>),
              }] : []),
              ...(tasks.error && tasks.data ? [{
                id: "stale", tone: "error" as const, message: "运行状态读取失败，当前内容是上次读取的记录。请刷新后核对。",
              }] : []),
              ...[project.error, !tasks.data && tasks.error || "", conversation.error]
                .filter(Boolean)
                .map((message, i) => ({
                  id: String(i),
                  message,
                  tone: "error" as const,
                })),
            ]}
          />
        </div>
        <Button
          aria-label="刷新项目"
          onClick={() => {
            project.refresh();
            tasks.refresh();
          }}
        >
          <RefreshCw size={16} />
        </Button>
      </header>
      <nav className="product-tabs product-mobile-tabs" aria-label="项目分区">
        {[
          ["tasks", "任务"],
          ["assistant", "项目助手"],
          ["group", "项目群"],
          ["sessions", "会话"],
          ["wiki", "Wiki"],
          ["settings", "项目设置"],
        ].map(([id, label]) => (
          <Button
            key={id}
            aria-pressed={section === id}
            onClick={() => onNavigate("", id)}
          >
            {label}
          </Button>
        ))}
      </nav>
      {section === "tasks" &&
        (!taskId ? (
          <div className="project-collection">
            <div className="project-collection-toolbar">
              <div className="project-task-filters" aria-label="筛选项目任务">
                {[["all","全部"],["discussion","讨论中"],["active","进行中"],["ended","已结束"]].map(([value,label]) => <Button key={value} aria-pressed={filter === value} onClick={() => setFilter(value)}>{label}<span>{(tasks.data?.tasks || []).filter(t => matchesTaskFilter(t,value)).length}</span></Button>)}
              </div>
              <div className="project-toolbar-actions">
                <label className="project-task-search"><Search size={14}/><input aria-label="搜索项目任务" placeholder="搜索任务…" value={query} onChange={e=>setQuery(e.target.value)}/></label>
                <div className="project-view-switch" aria-label="任务视图"><Button aria-label="列表视图" title="列表视图" aria-pressed={layout === "list"} onClick={()=>setLayout("list")}><List size={16}/></Button><Button aria-label="看板视图" title="看板视图" aria-pressed={layout === "board"} onClick={()=>setLayout("board")}><Columns3 size={16}/></Button></div>
              <Button
                className="button primary"
                onClick={() => { setSourceSelection(undefined); setCreate(true); }}
              >
                <Plus size={15} />
                新建事项
              </Button>
              </div>
            </div>
            <TaskCollection tasks={(tasks.data?.tasks || []).filter(t=>matchesTaskFilter(t,filter) && `${t.entry.title} ${t.entry.goal}`.toLocaleLowerCase().includes(query.trim().toLocaleLowerCase()))} layout={layout} onOpen={id=>onNavigate(id,"tasks")}/>
            {tasks.data && !tasks.data.tasks.length && (
              <div className="product-empty">
                <MessageSquare size={30} />
                <h3>从一件事开始</h3>
                <p>可以先由成员讨论，也可以立即交办，让任务助手提出方案。</p>
                <Button
                  className="button primary"
                  onClick={() => { setSourceSelection(undefined); setCreate(true); }}
                >
                  创建第一件事项
                </Button>
              </div>
            )}
          </div>
        ) : task ? (
          <>
            <header className="product-task-heading">
              <Button
                aria-label="返回任务列表"
                onClick={() => onNavigate("", "tasks")}
              >
                <ArrowLeft size={16} />
              </Button>
              <div>
                {/* When the task waits for this person, the stage itself is the way in:
                    on a phone the details panel starts closed, so a plain label
                    would hide that an approval or a question is waiting. */}
                {task.runtime && !task.runtime.ended && ((task.runtime.plan && !task.runtime.plan.approval && task.runtime.planDecision?.decision !== "reject") || task.runtime.questions?.some(q => !q.answer))
                  ? <Button className="product-badge product-badge-action" onClick={() => {
                      if (window.innerWidth <= 700) setShowDetails(false);
                      setDiscussionRequest(value => value + 1);
                    }}>{taskStage(task)} · 去处理</Button>
                  : <span className="product-badge">{taskStage(task)}</span>}
                <h3>{task.entry.title}</h3>
                <p title={task.runtime?.execution?.directory}>{task.runtime?.nodeId ? `执行节点 · ${hostNames[task.runtime.nodeId] || task.runtime.nodeId}` : task.entry.start || task.entry.ticketId ? "执行节点待确认" : "尚未交办"}</p>
              </div>
              <div className="product-task-actions">
                <Button onClick={() => setCollaborationOpen(true)}>参与人员</Button>
                {task.allowedActions.includes("dispatch") && (
                  <Button
                    className="button primary"
                    disabled={op.busy}
                    onClick={dispatch}
                  >
                    交办此版本
                  </Button>
                )}
                {task.allowedActions.includes("pause") && (
                  <Button
                    disabled={
                      op.busy ||
                      (!!task.runtime?.pause &&
                        task.runtime.pause.state !== "responding" &&
                        task.runtime.pause.state !== "unknown")
                    }
                    onClick={() =>
                      void mutate("pause", {}, task.runtime?.pause?.state === "unknown" ? "正在重新核对暂停结果。" : "暂停请求已记录，等待执行收束。")
                    }
                  >
                    <CirclePause size={15} />
                    {task.runtime?.pause?.state === "unknown" ? "重新核对暂停" : "暂停"}
                  </Button>
                )}
                {task.allowedActions.includes("confirm_stop") && (
                  <Button disabled={op.busy} onClick={() => void mutate("stop", {}, "正在重新核对执行是否已停止。")}>
                    重新核对收尾
                  </Button>
                )}
                {task.runtime?.execution?.directory && (
                  <Button aria-expanded={filePanel.open} aria-controls={files ? "task-files" : undefined} onClick={filePanel.toggle}>
                    <FolderOpen size={15} />
                    文件与差异
                  </Button>
                )}
                <Button ref={detailsButton} aria-label="任务资料" title="任务资料" aria-controls="task-details" aria-expanded={showDetails && !files} onClick={() => { setShowDetails(files || !showDetails); filePanel.close(); }}><PanelRight size={16}/></Button>
                <Popover.Root><Popover.Trigger asChild><Button aria-label="更多任务操作" title="更多任务操作"><MoreHorizontal size={18}/></Button></Popover.Trigger><Popover.Portal><Popover.Content className="project-action-menu" sideOffset={6} align="end" collisionPadding={12}>
                  <Popover.Close asChild><Button onClick={() => setEditing(true)}>编辑事项资料</Button></Popover.Close>
                  {task.runtime && <Popover.Close asChild><Button onClick={() => setDeploy(true)}>发布与迁移</Button></Popover.Close>}
                  {task.allowedActions.includes("stop") && <Popover.Close asChild><Button className="project-danger-action" onClick={() => setStop(true)}>终止任务</Button></Popover.Close>}
                </Popover.Content></Popover.Portal></Popover.Root>
              </div>
            </header>
            <div className="product-task-body" onFocus={event => {
              if (showDetails && window.innerWidth <= 700 && !detailsPanel.current?.contains(event.target)) setShowDetails(false);
            }}>
              <div aria-hidden="true" className="task-details-backdrop" onClick={closeDetails} />
              <div className="product-task-facts" inert={!showDetails || files} id="task-details" ref={detailsPanel} role="region" aria-label="任务资料" tabIndex={-1}>
                <div className="project-properties-heading"><strong>任务资料</strong><span>{taskStage(task)}</span>
                  <Button variant="icon" aria-label="关闭任务资料" onClick={closeDetails}><X size={18} /></Button>
                </div>
                <dl className="project-properties"><div><dt>创建者</dt><dd>{people.name(task.entry.ownerId)}</dd></div><div><dt>执行节点</dt><dd>{task.runtime?.nodeId ? hostNames[task.runtime.nodeId] || task.runtime.nodeId : (task.entry.start || task.entry.ticketId ? "待确认" : "待交办")}</dd></div><div><dt>方案</dt><dd>{task.runtime?.plan ? `v${task.runtime.plan.version} · ${task.runtime.plan.approval ? "已批准" : "待确认"}` : task.runtimeStatus === "unavailable" ? "暂不可读取" : "尚未提出"}</dd></div></dl>
                <dl className="project-properties"><div><dt>参与人员</dt><dd>{(task.entry.participants || [task.entry.ownerId]).map(id => people.name(id)).join("、") || "尚未选择"}</dd></div><div><dt>群内同步</dt><dd>{task.entry.syncToGroup ? "已开启" : "未开启"}</dd></div></dl>
                {task.entry.messageSource && <details className="task-source-messages"><DisclosureSummary>来源群消息 · {task.entry.messageSource.messages.length} 条</DisclosureSummary>
                  {task.entry.messageSource.messages.map(message => <blockquote key={`${message.kind}:${message.id}`}><small>{message.actorId ? people.name(message.actorId) : "项目助手"} · {dateText(message.createdAt)}</small><MarkdownMessage text={message.text} /></blockquote>)}
                </details>}
                {!task.runtime && task.entry.startFailure && <p className="task-start-failure">上次交办失败。{task.entry.startFailure}</p>}
                <details open={!task.runtime?.plan}>
                  <DisclosureSummary>最初的请求 · v{task.entry.version}</DisclosureSummary>
                  <MarkdownMessage text={task.entry.goal} />
                  {task.entry.acceptance && (
                    <p>完成条件：{task.entry.acceptance}</p>
                  )}
                  {task.entry.constraints && (
                    <p>约束：{task.entry.constraints}</p>
                  )}
                </details>
                <div className="product-inline-actions">
                  <Button
                    onClick={() =>
                      void op.run(
                        () =>
                          request(
                            `${base}/tasks/${enc(task.entry.id)}/follow`,
                            json("PUT"),
                          ),
                        "已关注任务。",
                      )
                    }
                  >
                    关注任务
                  </Button>
                  <Button
                    onClick={() =>
                      void op.run(
                        () =>
                          request(
                            `${base}/tasks/${enc(task.entry.id)}/follow`,
                            json("DELETE"),
                          ),
                        "已取消关注。",
                      )
                    }
                  >
                    取消关注
                  </Button>
                </div>
              </div>
              {files && task.runtime && <SuperagentFiles id="task-files" key={task.runtime.id}
                endpoint={`/api/superagent/projects/${enc(projectId)}/tasks/${enc(task.runtime.id)}/files`}
                panelState={filePanel} />}
              {conversation.data && (
                <ProductConversation
                  key={conversation.data.id}
                  conversation={conversation.data}
                  actorId={actorId}
                  members={members}
                  discussionRequest={discussionRequest}
                  lead={<TaskWork task={task} discussionRequest={discussionRequest} onHandled={() => setDiscussionRequest(0)}>{(
                    <>
                {task.runtime?.pause && (
                  <p className="product-state-note">
                    {task.runtime.pause.state === "paused"
                      ? "任务已暂停。可以直接继续，也可以在讨论里提问或要求转向；提问不会自动恢复实施。"
                      : task.runtime.pause.state === "responding"
                        ? "正在处理暂停后的新输入。"
                        : "暂停请求正在收束，结果以实际回执为准。"}
                    {task.runtime.pause.state === "paused" && !task.runtime.ended && (
                      // An explicit request to continue is what the assistant
                      // needs before it resumes; the button sends exactly that.
                      <Button className="button secondary small" disabled={op.busy} onClick={() => void op.run(() => sendToAssistant(
                        task.conversationId, stableId(`continue:${task.entry.id}`, task.runtime!.pause!.at || ""), "请按已批准的方案继续实施。"),
                        "已要求继续实施。").then(() => conversation.refresh())}>继续实施</Button>
                    )}
                  </p>
                )}
                {task.runtime?.plan && (() => {
                  const plan = task.runtime.plan;
                  const pending = !plan.approval && !task.runtime.ended && task.runtime.planDecision?.decision !== "reject";
                  return (
                  <details className="task-plan" open={pending}>
                    <DisclosureSummary>
                      方案 v{plan.version} · {plan.approval ? "已批准" : task.runtime.planDecision?.decision === "reject" ? "已要求修订" : "等你批准"}
                    </DisclosureSummary>
                    <h4>{plan.goal}</h4>
                    {plan.scope && <MarkdownMessage text={plan.scope} />}
                    {!!plan.acceptance?.length && (
                      <>
                        <strong className="task-plan-label">完成后你会得到</strong>
                        <ul>{plan.acceptance.map((s, i) => <li key={i}>{s}</li>)}</ul>
                      </>
                    )}
                    {(plan.pullRequestTarget || !!plan.deliveryTargets?.length) && (
                      <p className="task-plan-delivery">
                        {plan.pullRequestTarget && <>代码交付：{plan.pullRequestTarget.repository} → {plan.pullRequestTarget.baseBranch} · {plan.pullRequestTarget.stage === "merged" ? "合并 PR" : "创建 PR"}</>}
                        {plan.deliveryTargets?.map(target => <span key={target.resourceId}>　会{target.kind === "migration" ? "执行数据库迁移" : "发布服务"}：{target.resourceId}</span>)}
                      </p>
                    )}
                    {!!plan.steps?.length && (
                      <details className="task-plan-steps">
                        <DisclosureSummary>执行步骤 · {plan.steps.length} 步</DisclosureSummary>
                        <ol>{plan.steps.map((s, i) => <li key={i}>{s}</li>)}</ol>
                        {plan.completionTarget && <p>交付目标：{plan.completionTarget}</p>}
                        {plan.codeBase && <p>代码来源：{plan.codeBase.sourceDirectory} · {plan.codeBase.commit}</p>}
                      </details>
                    )}
                    {pending && (
                      <div className="task-plan-actions" role="group" aria-label={`处理方案 v${plan.version}`} tabIndex={-1}>
                        <Button
                          className="button primary"
                          disabled={op.busy}
                          onClick={() => void mutate("approval", { version: plan.version, decision: "approve" }, "已批准这版方案。")}
                        >
                          <Check size={15} />
                          批准这版方案
                        </Button>
                        <Button disabled={op.busy} onClick={() => {
                          op.clear();
                          setRevision({ entryId: task.entry.id, version: plan.version, reason: "", decided: false });
                        }}>要求修订</Button>
                      </div>
                    )}
                  </details>
                  );
                })()}
                {task.runtime?.questions
                  ?.filter((q) => !q.answer)
                  .map((q) => (
                    <Question
                      key={q.id}
                      question={q.question}
                      busy={op.busy}
                      submit={(text) =>
                        mutate(
                          `questions/${enc(q.id)}/answer`,
                          { text },
                          "回答已记录。",
                        )
                      }
                    />
                  ))}
                {task.runtime?.report?.summary && (
                  <div className="task-result" data-ended={!!task.runtime.ended}>
                    <strong className="task-plan-label">{task.runtime.ended ? "结果" : "最新进展"}</strong>
                    <MarkdownMessage text={task.runtime.report.summary} />
                  </div>
                )}
                {task.runtime?.completion && (
                  <details className="task-evidence">
                    <DisclosureSummary>完成依据：每条完成条件怎么验证的</DisclosureSummary>
                    {task.runtime.completion.pull && (
                      <p>
                        <a href={task.runtime.completion.pull.url} target="_blank" rel="noreferrer">{task.runtime.completion.pull.repository} #{task.runtime.completion.pull.number}</a>
                        {" · "}{task.runtime.completion.pull.merged ? "已合并" : "已创建"}
                      </p>
                    )}
                    {task.runtime.completion.evidence.map((item, i) => (
                      <div key={i}>
                        <strong>{task.runtime!.completion!.acceptance[item.criterion]}</strong>
                        <p>{item.explanation}</p>
                      </div>
                    ))}
                  </details>
                )}
                {task.runtime && (task.runtime.plan?.pullRequestTarget || task.runtime.github?.pull || !!task.runtime.github?.operations?.length) && (
                  <GitHubCheck base={base} ticket={task.runtime.id} pushPending={!!task.runtime.github?.operations?.some(o => o.kind === "push" && o.state !== "completed")} onChecked={() => tasks.refresh()} />
                )}
                    </>
                  )}</TaskWork>}
                  allowAI={
                    task.allowedActions.includes("input") ||
                    (!!task.entry.start && !task.runtime)
                  }
                  onRefresh={tasks.refresh}
                  canChangeModel={owner}
                  hasExecution={!!task.runtime?.sessionId}
                />
              )}
            </div>
          </>
        ) : (
          <div className="product-empty">
            <p>
              {tasks.error
                ? "任务状态暂不可读取。"
                : !tasks.data || tasks.loading
                  ? "正在读取…"
                  : "此事项不存在或你已无权访问。"}
            </p>
            <Button onClick={() => onNavigate("", "tasks")}>
              返回项目任务
            </Button>
          </div>
        ))}
      {section === "group" && conversation.data?.kind === "project_group" && (
        <ProductConversation
          key={conversation.data.id}
          conversation={conversation.data}
          actorId={actorId}
          members={members}
          onTask={(_project, task) => onNavigate(task, "tasks")}
          onCreateTask={selection => { setSourceSelection(selection); setCreate(true); }}
          onAskAssistant={async text => {
            // The chosen group messages go to the project's shared conversation
            // with its project assistant, where its answer appears.
            const sent = await op.run(async () => {
              const shared = await request<Conversation>(`${base}/assistant`);
              const id = stableId(`relay:ask-assistant:${projectId}`, text);
              await sendToAssistant(shared.id, id, `请看项目群里的这些消息：\n\n${text}`);
              completeOperation(`relay:ask-assistant:${projectId}`, id);
              return true;
            });
            if (sent) onNavigate("", "assistant");
            return !!sent;
          }}
          groupName={`${project.data?.name || "项目"}群`}
        />
      )}
      {section === "assistant" && conversation.data?.kind === "project_assistant" && (
        <ProductConversation
          key={conversation.data.id}
          conversation={conversation.data}
          actorId={actorId}
          members={members}
          onTask={(_project, task) => onNavigate(task, "tasks")}
        />
      )}
      {section === "sessions" && (
        <ProjectSessions
          projectId={projectId}
          onTask={(id) => onNavigate(id, "tasks")}
        />
      )}
      {section === "wiki" && project.data && (
        <div className="product-section">
          <WikiPanel key={project.data.id} project={project.data} />
        </div>
      )}
      {section === "settings" && project.data && (
        <ProjectSettings
          project={project.data}
          admin={admin}
          platformOwner={owner}
          actorId={actorId}
          onRefresh={project.refresh}
          onLeave={onLeave}
          onTools={() => setTools(true)}
        />
      )}
      {create && (
        <CreateTask
          projectId={projectId}
          actorId={actorId}
          members={members}
          source={sourceSelection}
          onClose={() => setCreate(false)}
          onCreated={(id, dispatchError) => {
            setCreate(false);
            op.clear();
            setDispatchFailure(dispatchError ? { id, reason: dispatchError } : undefined);
            tasks.refresh();
            onNavigate(id, "tasks");
          }}
        />
      )}
      {collaborationOpen && task && <TaskCollaboration key={task.entry.id} projectId={projectId} task={task.entry} members={members} actorId={actorId}
        onClose={() => setCollaborationOpen(false)} onSaved={() => { setCollaborationOpen(false); tasks.refresh(); }} />}
      {editing && task && (
        <CreateTask
          projectId={projectId}
          actorId={actorId}
          members={members}
          initial={task.entry}
          onClose={() => setEditing(false)}
          onCreated={() => {
            setEditing(false);
            tasks.refresh();
          }}
        />
      )}
      {deploy && task?.runtime && (
        <Deployments
          endpoint={`/api/superagent/projects/${enc(projectId)}/deployments`}
          ticketId={task.runtime.id}
          planVersion={task.runtime.plan?.version}
          stopped={!!task.runtime.ended}
          actorId={actorId}
          owner={owner}
          onClose={() => setDeploy(false)}
        />
      )}
      {revising && task?.runtime?.plan && (
        <SettingsDialog title={`要求修订方案 v${revision.version}`} onClose={() => setRevision(undefined)} busy={op.busy}>
          <form className="modal-form" onSubmit={async event => {
            event.preventDefault();
            const reason = revision.reason.trim();
            if (!reason) return;
            // A saved decision and its explanation have separate receipts.
            if (!revision.decided) {
              const decided = await mutate("approval", { version: revision.version, decision: "reject" }, "");
              if (!decided) return;
              setRevision({ ...revision, decided: true });
            }
            const id = stableId(`revise:${task.entry.id}:${revision.version}`, reason);
            const sent = await op.run(() => sendToAssistant(task.conversationId, id, `要求修订方案 v${revision.version}：${reason}`),
              "已要求修订，并把修改意见交给了助手。");
            conversation.refresh();
            if (sent) setRevision(undefined);
          }}>
            <label>需要改什么
              <textarea autoFocus required rows={5} value={revision.reason} readOnly={revision.decided || op.busy} onChange={event => setRevision({ ...revision, reason: event.target.value })} placeholder="例如：不要改数据库结构，只调整接口的返回格式" />
            </label>
            <div className="product-inline-actions">
              <Button type="button" disabled={op.busy} onClick={() => setRevision(undefined)}>{revision.decided ? "关闭" : "取消"}</Button>
              <Button type="submit" className="button primary" disabled={op.busy || !revision.reason.trim()}>{revision.decided ? "重试发送修改意见" : "提交修改意见"}</Button>
            </div>
            <FeedbackPopover label="修订反馈" items={op.feedback ? [{ id: "revision", ...op.feedback,
              message: (revision.decided ? "已记录修订决定。" : "") + op.feedback.message }] : []} />
          </form>
        </SettingsDialog>
      )}
      {tools && project.data && (
        <SettingsDialog title="项目工具" onClose={() => setTools(false)}>
          <ProjectToolsPanel
            project={project.data}
            owner={owner}
            onClose={() => setTools(false)}
          />
        </SettingsDialog>
      )}
      {stop && task && (
        <SettingsDialog
          title="终止任务"
          onClose={() => setStop(false)}
          busy={op.busy}
        >
          <div className="modal-form">
            <p>
              终止“{task.entry.title}
              ”将撤销本次任务。若只想稍后继续，请使用暂停。已有讨论和过程仍保留。
            </p>
            <div className="product-inline-actions">
              <Button onClick={() => setStop(false)}>保留任务</Button>
              <Button
                className="button danger"
                disabled={op.busy}
                onClick={() =>
                  void mutate(
                    "stop",
                    {},
                    "终止请求已记录，执行停止结果待核对。",
                  ).then((v) => {
                    if (v) setStop(false);
                  })
                }
              >
                确认终止
              </Button>
            </div>
            <FeedbackPopover
              label="终止反馈"
              items={op.feedback ? [{ id: "action", ...op.feedback }] : []}
            />
          </div>
        </SettingsDialog>
      )}
    </section>
    </ProjectWikiLinks>
  );
}

function ParticipantChoices({ members, value, onChange }: { members: string[]; value: string[]; onChange: (value: string[]) => void }) {
  const people = usePeople();
  return <fieldset className="task-participants"><legend>参与人员</legend><div>
    {[...new Set([...members, ...value])].map(id => <label key={id}><input type="checkbox" checked={value.includes(id)}
      onChange={event => onChange(event.target.checked ? [...value, id] : value.filter(member => member !== id))} />
      <span>{people.name(id)}{!members.includes(id) ? "（已退出项目）" : ""}</span></label>)}
  </div></fieldset>;
}

function TaskCollaboration({ projectId, task, members, actorId, onClose, onSaved }: {
  projectId: string; task: Schema["TaskEntry"]; members: string[]; actorId: string; onClose: () => void; onSaved: () => void;
}) {
  const [participants, setParticipants] = useState(task.participants || [task.ownerId || actorId]);
  const [syncToGroup, setSyncToGroup] = useState(!!task.syncToGroup);
  const [version] = useState(task.collaborationVersion || 0);
  const op = useOperation();
  return <SettingsDialog title="参与人员与群同步" onClose={onClose} busy={op.busy}>
    <form className="modal-form" onSubmit={event => {
      event.preventDefault();
      void op.run(() => request(`/api/projects/${enc(projectId)}/tasks/${enc(task.id)}/collaboration`, json("PATCH", { version, participants, syncToGroup })))
        .then(value => { if (value) onSaved(); });
    }}>
      <ParticipantChoices members={members} value={participants} onChange={setParticipants} />
      <label className="task-sync-choice"><input type="checkbox" checked={syncToGroup} onChange={event => setSyncToGroup(event.target.checked)} />同步到项目群</label>
      <div className="product-inline-actions"><Button type="button" onClick={onClose}>取消</Button><Button type="submit" variant="primary" disabled={op.busy}>保存</Button></div>
      <FeedbackPopover label="协作设置反馈" items={op.feedback ? [{ id: "collaboration", ...op.feedback }] : []} />
    </form>
  </SettingsDialog>;
}

function CreateTask({
  projectId,
  actorId,
  members,
  source,
  onClose,
  onCreated,
  initial,
}: {
  projectId: string;
  actorId: string;
  members: string[];
  source?: SelectedTaskMessages;
  onClose: () => void;
  onCreated: (id: string, dispatchError?: string) => void;
  initial?: Schema["TaskEntry"];
}) {
  const [title, setTitle] = useState(initial?.title || source?.preview[0]?.text.slice(0, 80) || ""),
    [goal, setGoal] = useState(initial?.goal || (source ? "根据选中的群消息，明确并完成本任务。" : "")),
    [acceptance, setAcceptance] = useState(initial?.acceptance || ""),
    [constraints, setConstraints] = useState(initial?.constraints || ""),
    [mode, setMode] = useState("discussion");
  const [participants, setParticipants] = useState([actorId]);
  const [syncToGroup, setSyncToGroup] = useState(false);
  const op = useOperation();
  return (
    <SettingsDialog
      title={initial ? "编辑事项资料" : source ? "从群消息创建任务" : "创建任务"}
      onClose={onClose}
      busy={op.busy}
    >
      <form
        className="modal-form"
        onSubmit={(e) => {
          e.preventDefault();
          const body = {
            title,
            goal,
            acceptance,
            constraints,
            ...(initial
              ? { expectedVersion: initial.version, delivery: initial.delivery }
              : { startMode: mode, participants, syncToGroup, ...(source ? { source: source.source } : {}) }),
          };
          const id =
            initial?.id ||
            stableId(`relay:new-task:${projectId}`, JSON.stringify(body));
          void op
            .run(() =>
              request<{ entry: { id: string }; dispatchError?: string }>(
                `/api/projects/${enc(projectId)}/tasks${initial ? `/${enc(initial.id)}` : ""}`,
                json(initial ? "PATCH" : "POST", { ...body, id }),
              ),
            )
            .then((v) => {
              if (v) {
                if (!initial) completeOperation(`relay:new-task:${projectId}`, id);
                onCreated(v.entry.id, v.dispatchError);
              }
            });
        }}
      >
        {source && <details className="task-source-messages"><DisclosureSummary>已选群消息 · {source.preview.length} 条</DisclosureSummary>
          {source.preview.map((message, index) => <blockquote key={index}><small>{message.author} · {dateText(message.createdAt)}</small><MarkdownMessage text={message.text} /></blockquote>)}
        </details>}
        <label>
          标题
          <input
            autoFocus
            required
            value={title}
            onChange={(e) => setTitle(e.target.value)}
          />
        </label>
        <label>
          目标
          <textarea
            required
            value={goal}
            onChange={(e) => setGoal(e.target.value)}
            rows={4}
          />
        </label>
        {!initial && (
          <label>
            开始方式
            <Select
              aria-label="事项开始方式"
              value={mode}
              onValueChange={setMode}
            >
              <option value="discussion">先由成员讨论</option>
              <option value="planning">立即交办，提出方案</option>
            </Select>
          </label>
        )}
        <details className="task-create-options" open={!!initial}>
          <DisclosureSummary>{initial ? "完成条件与约束" : "完成条件、约束、参与人员与群同步"}</DisclosureSummary>
          <div className="product-form-grid">
            <label>完成条件
              <textarea value={acceptance} onChange={(e) => setAcceptance(e.target.value)} />
            </label>
            <label>约束
              <textarea value={constraints} onChange={(e) => setConstraints(e.target.value)} />
            </label>
          </div>
          {!initial && <>
            <ParticipantChoices members={members} value={participants} onChange={setParticipants} />
            <label className="task-sync-choice"><input type="checkbox" checked={syncToGroup} onChange={event => setSyncToGroup(event.target.checked)} />同步到项目群</label>
          </>}
        </details>
        <p>
          {initial
            ? "修改事项资料不会替换已冻结的交办内容或已批准方案；实施变更请在讨论中说明。"
            : "交办后仍需批准任务助手的初始方案，才会开始实施。"}
        </p>
        <div className="product-inline-actions">
          <Button type="button" onClick={onClose}>
            取消
          </Button>
          <Button type="submit" className="button primary" disabled={op.busy}>
            {initial
              ? "保存事项资料"
              : mode === "discussion"
                ? "保存并开始讨论"
                : "创建并交办"}
          </Button>
        </div>
        <FeedbackPopover
          label="创建事项反馈"
          items={op.feedback ? [{ id: "create", ...op.feedback }] : []}
        />
      </form>
    </SettingsDialog>
  );
}
// The top of a task's main column: what it waits for, then the plan, the
// questions and the result. The discussion follows below it.
function TaskWork({ task, children, discussionRequest, onHandled }: {
  task: ProductTask; children: ReactNode; discussionRequest: number; onHandled: () => void;
}) {
  const card = useRef<HTMLElement>(null);
  useEffect(() => {
    if (!discussionRequest) return;
    const target = card.current?.querySelector<HTMLElement>(".task-plan-actions, .product-question");
    if (target) {
      const plan = target.closest("details");
      if (plan) plan.open = true;
      // Focus the region, never the approve button itself.
      target.focus({ preventScroll: true });
      target.scrollIntoView({ block: "center" });
    }
    onHandled();
  }, [discussionRequest]);
  const t = task.runtime;
  const waitingPlan = !!t && !t.ended && !!t.plan && !t.plan.approval && t.planDecision?.decision !== "reject";
  const waitingAnswer = !!t && !t.ended && !!t.questions?.some(q => !q.answer);
  const state = waitingPlan || waitingAnswer ? "needs-you" : t?.ended ? (t.ended.outcome === "completed" ? "done" : "ended") : t ? "working" : "draft";
  const stage = taskStage(task);
  const line = waitingPlan ? "等你批准方案" : waitingAnswer ? "等你回答问题"
    : stage === "调查与规划" ? "任务助手正在调查，准备方案"
    : stage === "进行中" ? "正在按批准的方案实施" : stage;
  return (
    <section ref={card} className="task-work" data-state={state} aria-label="任务进展">
      <p className="task-work-state"><span aria-hidden="true" />{line}</p>
      {children}
    </section>
  );
}

function Question({
  question,
  busy,
  submit,
}: {
  question: string;
  busy: boolean;
  submit: (text: string) => Promise<unknown>;
}) {
  const [text, setText] = useState("");
  return (
    <form
      className="product-question"
      tabIndex={-1}
      aria-label="需要你的回答"
      onSubmit={(e) => {
        e.preventDefault();
        void submit(text).then((v) => {
          if (v) setText("");
        });
      }}
    >
      <strong>需要你的回答</strong>
      <p>{question}</p>
      <textarea
        aria-label="回答任务问题"
        value={text}
        onChange={(e) => setText(e.target.value)}
        required
      />
      <Button disabled={busy || !text.trim()} type="submit">
        提交回答
      </Button>
    </form>
  );
}

function ProjectSessions({
  projectId,
  onTask,
}: {
  projectId: string;
  onTask: (id: string) => void;
}) {
  const resource = useResource<{
      runtime: { sessions: Schema["Session"][] };
      runtimeStatus?: string;
      chats: Conversation[];
    }>(`/api/projects/${enc(projectId)}/sessions`, 5000),
    [selected, setSelected] = useState("");
  return (
    <section className="product-section">
      <div className="product-inline-actions">
        <h3>项目会话</h3>
        <Button onClick={resource.refresh}>刷新会话</Button>
      </div>
      <div className="product-list">
        {resource.data?.runtime.sessions?.map((s) => (
          <article key={s.sessionId}>
            <h4>
              {
                {
                  router: "项目助手",
                  worker: "任务助手",
                  chat: "会话",
                  subagent: "内部子会话",
                }[s.role]
              }
            </h4>
            <code>{s.sessionId}</code>
            <p>{({running:"运行中",turn_completed:"本轮完成",turn_ended:"本轮结束",idle:"空闲",unknown:"状态待核对",unavailable:"暂不可读取"} as Record<string,string>)[s.activity||""] || "状态待核对"}</p>
            <div className="product-inline-actions">
              <Button onClick={() => setSelected(s.sessionId)}>查看过程</Button>
              {s.ticketId && (
                <Button onClick={() => onTask(s.ticketId!)}>回到任务</Button>
              )}
            </div>
          </article>
        ))}
        {resource.data?.chats?.map((c) => (
          <article key={c.id}>
            <h4>{c.title}</h4>
            <AppLink
              href={`?view=superagent&project=@private&workspace=${enc(c.workspaceId || "")}&chat=${enc(c.id)}`}
            >
              回到会话
            </AppLink>
          </article>
        ))}
      </div>
      {selected && (
        <SettingsDialog title="项目会话过程" onClose={() => setSelected("")}>
          <ProcessView endpoint={`/api/sessions/${enc(selected)}/events`} topics={[`project:${projectId}`]} />
        </SettingsDialog>
      )}
      <FeedbackPopover
        label="会话目录反馈"
        items={[
          ...(resource.error
            ? [{ id: "read", message: resource.error, tone: "error" as const }]
            : []),
          ...(resource.data?.runtimeStatus === "unavailable"
            ? [
                {
                  id: "runtime",
                  message:
                    "运行会话暂不可读取，请刷新重试。",
                  tone: "warning" as const,
                },
              ]
            : []),
        ]}
      />
    </section>
  );
}

function ProjectSettings({
  project,
  admin,
  platformOwner,
  actorId,
  onRefresh,
  onLeave,
  onTools,
}: {
  project: ProductProject;
  admin: boolean;
  platformOwner: boolean;
  actorId: string;
  onRefresh: () => void;
  onLeave: () => void;
  onTools: () => void;
}) {
  const people = usePeople();
  const base = `/api/projects/${enc(project.id)}`,
    op = useOperation();
  const nodeDirectory = useResource<{ nodes: ProjectNode[] }>(`${base}/nodes`, 5000);
  const resourceNodes = nodeDirectory.data?.nodes.filter(node => node.primary || node.share?.state === "active") || [];
  const [directory, setDirectory] = useState("");
  const needsDirectory = platformOwner && project.path === "";
  const [name, setName] = useState(project.name),
    [description, setDescription] = useState(project.description || ""),
    [member, setMember] = useState(""),
    [confirmRemove, setConfirmRemove] = useState(false),
    [role, setRole] = useState("member"),
    [leaving, setLeaving] = useState(false);
  const [draftVersion, setDraftVersion] = useState(project.accessVersion || 0);
  const stale = (project.accessVersion || 0) !== draftVersion;
  const [resources, setResources] = useState<Schema["ProjectResource"][]>(
    project.resources || [],
  );
  const all = [
    ...new Set(
      [
        project.ownerId,
        ...(project.admins || []),
        ...(project.members || []),
      ].filter(Boolean) as string[],
    ),
  ];
  const save = async (path: string, body: unknown, method = "PATCH") => {
    const v = await op.run(
      () => request(base + path, json(method, body)),
      "已保存项目设置。",
    );
    if (v) {
      setDraftVersion((v as ProductProject).accessVersion || draftVersion + 1);
      onRefresh();
    }
    return v;
  };
  return (
    <section className="product-section">
      <ProjectNodes key={project.id} projectId={project.id} nodes={nodeDirectory.data?.nodes} error={nodeDirectory.error} onRefresh={nodeDirectory.refresh} />
      <ProjectGroupBinding key={`group:${project.id}`} projectId={project.id} projectName={project.name} platformOwner={platformOwner} />
      <div className="product-settings-grid">
        <form
          className="product-form"
          onSubmit={(e) => {
            e.preventDefault();
            void save("", {
              expectedVersion: draftVersion,
              name,
              description,
              ...(needsDirectory ? { directory: directory.trim() } : {}),
            });
          }}
        >
          <h3>项目资料</h3>
          {needsDirectory && admin && (
            <label>补全工作目录
              <input value={directory} onChange={e => setDirectory(e.target.value)}
                placeholder="填写绝对路径，或留空使用默认目录" disabled={op.busy || stale} />
              <small>这个项目缺少工作目录。保存后即可交办，已有讨论会保留。</small>
            </label>
          )}
          <fieldset disabled={!admin || op.busy || stale}>
            <label>
              名称
              <input
                value={name}
                onChange={(e) => setName(e.target.value)}
                required
              />
            </label>
            <label>
              说明
              <textarea
                value={description}
                onChange={(e) => setDescription(e.target.value)}
              />
            </label>
            {admin && (
              <Button type="submit" className="button primary">
                保存资料
              </Button>
            )}
          </fieldset>
          {!admin && <p>项目所有者和管理员可维护资料。</p>}
        </form>
        <section className="product-form">
          <h3>项目成员</h3>
          {all.map((id) => (
            <div className="product-member" key={id}>
              <span>
                {people.name(id)}
                {id === actorId ? "（你）" : ""}
              </span>
              <small>
                {id === project.ownerId
                  ? "所有者"
                  : project.admins?.includes(id)
                    ? "管理员"
                    : "成员"}
              </small>
            </div>
          ))}
          {admin && (
            <form
              onSubmit={(e) => {
                e.preventDefault();
                void save(
                  `/members/${enc(member)}`,
                  { expectedVersion: project.accessVersion || 0, role },
                  "PATCH",
                ).then((v) => {
                  if (v) { setMember(""); setConfirmRemove(false); }
                });
              }}
            >
              <label>
                成员
                <Select aria-label="选择成员" value={member} onValueChange={setMember}>
                  <option value="">请选择…</option>
                  {[...new Set([...all, ...people.list.filter(person => !person.disabled).map(person => person.id)])].map(id => (
                    <option key={id} value={id}>{people.name(id)}{all.includes(id) ? "（已在项目中）" : ""}</option>
                  ))}
                </Select>
              </label>
              <label>
                成员操作
                <Select
                  aria-label="成员角色"
                  value={role}
                  onValueChange={setRole}
                >
                  <option value="member">添加／设为成员</option>
                  {(project.ownerId === actorId ||
                    (platformOwner && !project.accessVersion)) && (
                    <option value="admin">设为管理员</option>
                  )}
                  {project.ownerId === actorId && (
                    <option value="owner">转交所有权</option>
                  )}
                  <option value="remove">移出项目</option>
                </Select>
              </label>
              <Button type="submit" disabled={op.busy || !member || (role === "remove" && !confirmRemove)}>
                {role === "remove" ? "移出项目" : "保存成员关系"}
              </Button>
              {/* Removing someone ends their access at once, so it takes a second, explicit step. */}
              <label className="product-member-confirm" hidden={role !== "remove"}>
                <input type="checkbox" checked={confirmRemove} onChange={event => setConfirmRemove(event.target.checked)} />
                确认移出 {member ? people.name(member) : "所选成员"}；对方将立即失去此项目的访问权
              </label>
            </form>
          )}
        </section>
      </div>
      <form
        className="product-form"
        onSubmit={(e) => {
          e.preventDefault();
          void save(
            "/resources",
            { expectedVersion: draftVersion, resources },
            "PUT",
          );
        }}
      >
        <h3>项目资源</h3>
        <p>资料引用不会自动搬迁或同步文件。</p>
        <fieldset disabled={!admin || op.busy || stale}>
          {resources.map((r, index) => (
            <div className="product-resource" key={r.id}>
              <label>
                名称
                <input
                  required
                  value={r.name}
                  onChange={(e) =>
                    setResources((v) =>
                      v.map((x, i) =>
                        i === index ? { ...x, name: e.target.value } : x,
                      ),
                    )
                  }
                />
              </label>
              <label>
                类型
                <Select
                  aria-label={`资源 ${index + 1} 类型`}
                  value={r.kind}
                  onValueChange={(kind) =>
                    setResources((v) =>
                      v.map((x, i) =>
                        i === index
                          ? {
                              id: x.id,
                              name: x.name,
                              kind: kind as typeof r.kind,
                              ...(kind === "reference"
                                ? { url: x.url || "" }
                                : {
                                    nodeId: x.nodeId || project.node_id || "local",
                                    path: x.path || "",
                                  }),
                            }
                          : x,
                      ),
                    )
                  }
                >
                  <option value="reference">参考链接</option>
                  <option value="directory">目录</option>
                  <option value="repository">仓库</option>
                </Select>
              </label>
              <label>
                {r.kind === "reference" ? "链接" : "节点上的路径"}
                <input
                  value={r.kind === "reference" ? r.url || "" : r.path || ""}
                  onChange={(e) =>
                    setResources((v) =>
                      v.map((x, i) =>
                        i === index
                          ? {
                              ...x,
                              [r.kind === "reference" ? "url" : "path"]:
                                e.target.value,
                            }
                          : x,
                      ),
                    )
                  }
                />
              </label>
              {r.kind !== "reference" && (
                <label>
                  节点
                  <Select
                    aria-label={`资源 ${index + 1} 节点`}
                    value={r.nodeId || project.node_id || "local"}
                    disabled={!nodeDirectory.data || !!nodeDirectory.error}
                    onValueChange={(nodeId) =>
                      setResources((v) =>
                        v.map((x, i) =>
                          i === index ? { ...x, nodeId } : x,
                        ),
                      )
                    }
                  >
                    {!resourceNodes.some(node => node.id === (r.nodeId || project.node_id || "local")) &&
                      <option value={r.nodeId || project.node_id || "local"} disabled>{r.nodeId || project.node_id || "local"} · 未接入项目</option>}
                    {resourceNodes.map(node => <option key={node.id} value={node.id} disabled={!node.ready}>
                      {node.name}{node.primary ? " · 默认" : ""}{node.ready ? "" : " · 接入未完成"}
                    </option>)}
                  </Select>
                </label>
              )}
              {admin && (
                <Button
                  type="button"
                  onClick={() =>
                    setResources((v) => v.filter((_, i) => i !== index))
                  }
                >
                  移除引用
                </Button>
              )}
            </div>
          ))}
          {admin && (
            <div className="product-inline-actions">
              <Button
                type="button"
                onClick={() =>
                  setResources((v) => [
                    ...v,
                    {
                      id: crypto.randomUUID(),
                      kind: "reference",
                      name: "",
                      url: "",
                    },
                  ])
                }
              >
                添加资源
              </Button>
              <Button type="submit" className="button primary">
                保存资源
              </Button>
            </div>
          )}
        </fieldset>
      </form>
      <div className="product-inline-actions">
        <Button onClick={onTools}>MCP 工具配置</Button>
        <Button
          onClick={() => {
            setName(project.name);
            setDescription(project.description || "");
            setResources(project.resources || []);
            setDraftVersion(project.accessVersion || 0);
          }}
        >
          重载已保存资料
        </Button>
        <Button onClick={() => setLeaving(true)}>退出项目</Button>
      </div>
      {platformOwner && <RuntimeSettings projectId={project.id} />}
      {leaving && (
        <SettingsDialog
          title="退出项目"
          onClose={() => setLeaving(false)}
          busy={op.busy}
        >
          <div className="modal-form">
            <p>
              退出后立即失去项目访问。你共享的节点会等待已接工作及同步收尾后自动撤销，不会中断任务或停止服务。
            </p>
            <div className="product-inline-actions">
              <Button onClick={() => setLeaving(false)}>留在项目</Button>
              <Button
                disabled={op.busy}
                onClick={() =>
                  void op
                    .run(() =>
                      request(
                        `${base}/leave`,
                        json("POST", {
                          expectedVersion: project.accessVersion || 0,
                        }),
                      ),
                    )
                    .then((v) => {
                      if (v) onLeave();
                    })
                }
              >
                确认退出项目
              </Button>
            </div>
            <FeedbackPopover
              label="退出反馈"
              items={op.feedback ? [{ id: "leave", ...op.feedback }] : []}
            />
          </div>
        </SettingsDialog>
      )}
      <FeedbackPopover
        label="项目设置反馈"
        items={[
          ...(op.feedback ? [{ id: "settings", ...op.feedback }] : []),
          ...(stale
            ? [
                {
                  id: "stale",
                  message:
                    "项目资料已由其他操作更新，请重载后再修改；当前草稿保留。",
                  tone: "warning" as const,
                },
              ]
            : []),
        ]}
      />
    </section>
  );
}

type RuntimeModel = { provider: string; model: string; reasoningEffort?: string };
type RuntimeDefaults = {
  routerModel?: RuntimeModel | null;
  workerModel?: RuntimeModel | null;
  github?: { repository: string; cli: string } | null;
};

function RuntimeSettings({ projectId }: { projectId: string }) {
  const base = `/api/superagent/projects/${enc(projectId)}`,
    resource = useResource<{ project: RuntimeDefaults }>(base),
    models = useResource<{
      catalog: {
        groups: {
          id: string;
          name: string;
          models: {
            id: string;
            name: string;
            reasoning?: { efforts: { id: string; name: string }[] };
          }[];
        }[];
      };
    }>("/api/superagent/models");
  // Project events can refresh the snapshot while the owner is editing.
  // Keep only changed settings locally and send only those keys to Relay.
  const [draft, setDraft] = useState<RuntimeDefaults>({});
  const [open, setOpen] = useState(false);
  const { routerModel, workerModel, github } = { ...resource.data?.project, ...draft };
  const setGitHub = (repository: string, cli: string) =>
    setDraft({ ...draft, github: repository || cli ? { repository, cli } : null });
  const op = useOperation();
  const disabled = op.busy || !resource.data?.project || !!resource.error;
  const modelChoice = (key: "routerModel" | "workerModel", label: string, current: RuntimeDefaults[typeof key]) => (
    <ModelChoice
      // A route absent from the catalogue adds its own option. Keep Radix's
      // native form select from emitting an empty change during that update.
      key={`${key}:${JSON.stringify(resource.data?.project?.[key])}`}
      label={label}
      value={current ? `${current.provider}/${current.model}` : ""}
      groups={models.data?.catalog.groups || []}
      onChange={value => setDraft({ ...draft, [key]: value ? {
        provider: value.slice(0, value.indexOf("/")), model: value.slice(value.indexOf("/") + 1),
      } : null })}
      effort={current?.reasoningEffort || ""}
      onEffort={effort => {
        if (current) setDraft({ ...draft, [key]: { ...current, reasoningEffort: effort || undefined } });
      }}
    />
  );
  return (
    <details className="product-form" onToggle={event => setOpen(event.currentTarget.open)}>
      <DisclosureSummary>模型与 GitHub 交付设置</DisclosureSummary>
      <form
        onSubmit={(e) => {
          e.preventDefault();
          if (disabled) return;
          void op
            .run(
              () => request<{ project: RuntimeDefaults }>(base, json("PUT", draft)),
              "已保存项目运行设置。",
            )
            .then((v) => {
              if (v?.project) {
                resource.replace(v);
                setDraft({});
              }
            });
        }}
      >
        <fieldset disabled={disabled}>
          <div className="product-form-grid">
            {modelChoice("routerModel", "项目助手", routerModel)}
            {modelChoice("workerModel", "任务助手", workerModel)}
          </div>
          <label>
            GitHub 仓库
            <input value={github?.repository || ""} onChange={e => setGitHub(e.target.value, github?.cli || "")} placeholder="owner/repository" />
          </label>
          <label>
            执行节点的 GitHub CLI
            <input value={github?.cli || ""} onChange={e => setGitHub(github?.repository || "", e.target.value)} placeholder="/usr/bin/gh" />
          </label>
        </fieldset>
        <div className="product-inline-actions">
          <Button
            type="submit"
            disabled={disabled}
          >
            保存运行设置
          </Button>
          <Button
            type="button"
            disabled={disabled}
            onClick={() =>
              void op.run(
                () => request(base + "/github", json("POST")),
                "已核对 GitHub 配置，请按实际任务目标交付。",
              )
            }
          >
            检查已保存的 GitHub 配置
          </Button>
          <Button type="button" onClick={models.refresh}>
            刷新模型目录
          </Button>
          <Button type="button" disabled={op.busy} onClick={resource.refresh}>
            重新读取运行配置
          </Button>
        </div>
      </form>
      {open && <FeedbackPopover
        label="运行配置反馈"
        items={[
          ...(op.feedback ? [{ id: "save", ...op.feedback }] : []),
          ...(resource.error
            ? [
                {
                  id: "read",
                  message: `运行配置暂不可用，请重新读取。已有设置会保留。${resource.error}`,
                  tone: "error" as const,
                },
              ]
            : []),
          ...(models.error
            ? [{ id: "models", message: models.error, tone: "error" as const }]
            : []),
        ]}
      />}
    </details>
  );
}

// Reads the real state of the branch push or pull request from GitHub. It
// only compares against what the task recorded; nothing is pushed or created.
function GitHubCheck({ base, ticket, pushPending, onChecked }: { base: string; ticket: string; pushPending: boolean; onChecked: () => void }) {
  const [number, setNumber] = useState("");
  const [busy, setBusy] = useState(false);
  const [note, setNote] = useState<{ text: string; error?: boolean }>();
  const check = async (query: string, done: string) => {
    setBusy(true);
    setNote(undefined);
    try {
      await request(`${base.replace("/api/projects/", "/api/superagent/projects/")}/tasks/${enc(ticket)}/github${query}`);
      setNote({ text: done });
      onChecked();
    } catch (error) {
      setNote({ text: errorText(error), error: true });
    } finally {
      setBusy(false);
    }
  };
  return (
    <details className="task-evidence">
      <DisclosureSummary>核对 GitHub 上的实际结果</DisclosureSummary>
      <div className="task-github-check">
        <Button disabled={busy || !pushPending} onClick={() => void check("", "已核对远端分支与推送记录。")}>核对分支推送</Button>
        <label>PR 编号<input inputMode="numeric" value={number} onChange={event => setNumber(event.target.value)} /></label>
        <Button disabled={busy || !/^[1-9][0-9]*$/.test(number)} onClick={() => void check(`?number=${enc(number)}`, "已读取 PR 的实际状态。")}>读取并核对 PR</Button>
      </div>
      <p className={`task-github-note${note?.error ? " is-error" : ""}`} role={note?.error ? "alert" : "status"}>{note?.text || "核对只读取结果，不会重新推送或创建。"}</p>
    </details>
  );
}
