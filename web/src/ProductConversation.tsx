import { FullReply } from './FullReply';
import { SuperagentFiles, useFilePanel } from './SuperagentFiles';
import { usePendingInputs, performQueueAction, EditPendingDialog, type PendingInput } from './SessionQueue';
import { SessionImages, Attachments, PendingAttachments, uploadFiles, type Attachment } from './Attachments';
import { ToolActivity, TeamPanel, toolArgs } from './AgentActivity';
import { compactionReceipts } from './compaction';
import { LiveTail } from './LiveTail';
import { useSessionStream } from './useSessionStream';
import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type ComponentProps,
  type ReactNode,
} from "react";
import * as Popover from "@radix-ui/react-popover";
import { AlertTriangle, ArrowUp, Bot, ChevronRight, Info, MessageSquare, MoreHorizontal, RefreshCw, Reply, SendHorizontal, SlidersHorizontal, Sparkles, Users, X, Loader2, FolderOpen, Paperclip } from "lucide-react";
import { request } from "./api";
import { GroupAccessRequests } from "./NodeAccess";
import { useLiveResource } from "./LiveUpdates";
import { latestTurn, loadDiscussion, loadSession, type Discussion, type Session } from "./live-conversation";
import { MarkdownMessage, useSessionDraft } from "./Conversation";
import { SessionModelPicker, SessionTranscript } from "./Superagent";
import { SettingsDialog } from "./Connections";
import { Button } from "./ui/Button";
import { DisclosureSummary } from "./ui/DisclosureSummary";
import { Select } from "./ui/Select";
import { FeedbackPopover } from "./ui/FeedbackPopover";
import { usePeople } from "./people";
import { MessageActions } from "./ui/MessageActions";
import "./personal-workspace.css";
import "./group-chat.css";
import { MentionTextarea } from "./MentionTextarea";
import { readMentions } from "./mentions";
import { GroupMessage } from "./GroupMessage";
import {
  completeOperation,
  dateText,
  deliveryIssue,
  enc,
  errorText,
  json,
  stableId,
  useOperation,
  type Conversation,
  type Message,
  type Schema,
} from "./product";

type Input = Schema["MessageInput"];
type SessionEvent = Session["events"][number];
export type SelectedTaskMessages = {
  source: { conversationId: string; messageIds: string[]; replyIds: string[] };
  preview: { author: string; text: string; createdAt: string }[];
};
// The project assistant read the message and created no task; it may have
// answered it directly. Not a failure, and nothing for the person to do.
const declined = (message: Message) => !message.error && message.effect === "router" && message.runtimeDelivery?.decision === "ignore";
const effects: Record<string, string> = {
  discussion_only: "仅保存讨论",
  worker: "发送给任务助手",
  router: "交给项目助手",
  assistant: "发送给个人助手",
  chat: "发送到会话",
};

function useSessionEvents(endpoint?: string, topics: string[] = []) {
  const resource = useLiveResource<Session>(endpoint, (signal, previous) => loadSession(endpoint!, signal, previous), true, topics);
  const [streamEnabled, setStreamEnabled] = useState(false);
  useEffect(() => {
    setStreamEnabled(false);
  }, [resource.data?.sessionId]);
  useEffect(() => {
    const d = resource.data;
    if (
      d?.sessionId &&
      (d.events.length > 0 ||
        d.running ||
        (d.latestSequence !== undefined && d.latestSequence >= 0))
    ) {
      setStreamEnabled(true);
    }
  }, [resource.data?.sessionId, resource.data?.events.length, resource.data?.running, resource.data?.latestSequence]);
  const stream = useSessionStream(streamEnabled ? resource.data?.sessionId : undefined);
  const ended = stream.link === "ended";
  const events = useMemo(() => [
    ...new Map([...(resource.data?.events || []), ...stream.events].map(event => [event.seq, event])).values(),
  ].sort((a, b) => a.seq - b.seq), [resource.data?.events, stream.events]);
  const turn = latestTurn(events);
  // A stale connection never closes a turn. Keep the stop action and HTTP
  // fallback until we receive a matching end, including during reconnects.
  const live = stream.link === "live";
  const reportedRunning = live ? stream.running ?? resource.data?.running : resource.data?.running || stream.running;
  const running = turn ? turn.type === "turn/start" : reportedRunning;
  const data = resource.data && !ended ? { ...resource.data,
    events,
    children: live ? stream.children ?? resource.data.children : resource.data.children,
    running,
    model: live ? stream.projections?.modelSelection ?? resource.data.model : resource.data.model,
    projections: live ? stream.projections ?? resource.data.projections : resource.data.projections,
  } : undefined;
  return { ...resource, data, stream: live && running ? stream : { ...stream, live: undefined }, activateStream: () => setStreamEnabled(true) };
}

export function ProcessView({
  endpoint,
  onError,
  onTask,
  onArchive,
  topics = [],
  showTeam = false,
}: {
  endpoint: string;
  onError?: (text: string) => void;
  onTask?: (project: string, task: string) => void;
  onArchive?: ComponentProps<typeof SessionTranscript>["onArchive"];
  topics?: string[];
  showTeam?: boolean;
}) {
  const { data: session, error, refresh, stream } = useSessionEvents(endpoint, topics);
  const [child, setChild] = useState("");
  return (
    <section className="product-process">
      <div className="product-inline-actions">
        <span>执行过程</span>
        {showTeam && session && <TeamPanel session={session} onChild={setChild} />}
        <Button className="button secondary small" onClick={refresh}>
          <RefreshCw size={14} />
          刷新过程
        </Button>
      </div>
      {session ? (
        <SessionTranscript
          session={session}
          showChildren={false}
          onChild={setChild}
          onTask={onTask}
          onError={onError}
          onArchive={onArchive}
          loadEvent={(seq, offset) =>
            request(
              `${endpoint}${endpoint.endsWith("/events") ? "" : "/events"}/${seq}?offset=${offset}`,
            )
          }
        />
      ) : (
        <div className="product-empty">
          <MessageSquare size={25} />
          <p>
            {error
              ? "过程暂不可读取，已保存的讨论仍可查看。"
              : "正在读取会话过程…"}
          </p>
        </div>
      )}
      {stream.live&&<div className="agent-stream"><MarkdownMessage text={stream.live.content.map(b=>b.text||"\n").join("")}/></div>}
      <FeedbackPopover
        label="过程反馈"
        items={error ? [{ id: "process", message: error, tone: "error" }] : []}
      />
      {child && (
        <SettingsDialog title="子会话过程" onClose={() => setChild("")}>
          <ProcessView
            endpoint={`/api/sessions/${enc(child)}/events`}
            topics={topics}
            onError={onError}
          />
        </SettingsDialog>
      )}
    </section>
  );
}

export function ProductConversation({
  conversation,
  actorId,
  members = [],
  allowAI = true,
  onTask,
  onRefresh,
  archiveProjects = [],
  canChangeModel = false,
  hasExecution = false,
  onCreateTask,
  groupName,
  lead,
  onAskAssistant,
  sendBlocked,
  discussionRequest,
}: {
  conversation: Conversation;
  actorId: string;
  members?: string[];
  allowAI?: boolean;
  onTask?: (project: string, task: string) => void;
  onRefresh?: () => void;
  archiveProjects?: { id: string; name: string }[];
  canChangeModel?: boolean;
  hasExecution?: boolean;
  onCreateTask?: (selection: SelectedTaskMessages) => void;
  groupName?: string;
  /** Shown above the discussion, e.g. what a task waits for and its result. */
  lead?: ReactNode;
  /** Group only: hand chosen messages to the project assistant. */
  onAskAssistant?: (text: string) => Promise<boolean>;
  sendBlocked?: string;
  discussionRequest?: number;
}) {
  const people = usePeople();
  const base = `/api/conversations/${enc(conversation.id)}`;
  const personal =
    conversation.kind === "assistant" || conversation.kind === "chat";
  const group = conversation.kind === "project_group";
  // The project's shared conversation with its project assistant: every
  // message goes to it, and every project member sees the same conversation.
  const projectAssistant = conversation.kind === "project_assistant";
  const [selecting, setSelecting] = useState(false);
  const [selectedMessages, setSelectedMessages] = useState<Set<string>>(new Set());
  const selectionBar = useRef<HTMLDivElement>(null), selectionOrigin = useRef(""), wasSelecting = useRef(false);
  useEffect(() => {
    if (selecting) selectionBar.current?.querySelector<HTMLButtonElement>("button")?.focus();
    else if (wasSelecting.current) {
      const message = document.getElementById(selectionOrigin.current);
      const buttons = message?.querySelectorAll<HTMLButtonElement>('[data-action="select"], .group-message-more');
      Array.from(buttons || []).find(button => button.getClientRects().length)?.focus({ preventScroll: true });
    }
    wasSelecting.current = selecting;
  }, [selecting]);
  function selectMessage(key: string, elementId: string) {
    selectionOrigin.current = elementId;
    setSelectedMessages(new Set([key]));
    setSelecting(true);
  }
  const toggleMessage = (key: string) => setSelectedMessages(previous => {
    const next = new Set(previous);
    if (next.has(key)) next.delete(key); else if (next.size < 100) next.add(key);
    return next;
  });
  const filePanel = useFilePanel();
  const filesId = useId();
  const [forkBusy,setForkBusy]=useState(false);
  const forkAt=async(seq:number,redo=false)=>{
    if(redo && sendBlocked)return;
    setForkBusy(true);
    await op.run(async()=>{
      const id=crypto.randomUUID();
      const fork=await request<Conversation>(`${base}/session/fork`,json('POST',{id,atSeq:seq}));
      if(redo)await request(`/api/conversations/${enc(id)}/messages`,json('POST',{id:crypto.randomUUID(),text:'请重新回答上一条用户请求。保留已有事实，重新检查你的结论；如果是已执行的操作，先核对结果，不重复执行。',delivery:'auto'}));
      const url=new URL(location.href);url.searchParams.set('view','personal');url.searchParams.set('section','chat');url.searchParams.set('chat',id);location.assign(url.toString());return fork;
    });
    setForkBusy(false);
  };
  const [teamChild,setTeamChild] = useState<string>();
  const [tab, setTab] = useState<"discussion" | "process">("discussion");
  const timelineRef = useRef<HTMLDivElement>(null),
    followingLatest = useRef(true);
  useLayoutEffect(() => {
    if (!discussionRequest) return;
    followingLatest.current = false;
    setTab("discussion");
  }, [discussionRequest]);
  const [showLatest, setShowLatest] = useState(false);
  const topics = conversation.projectId ? [`project:${conversation.projectId}`] : [];
  const discussion = useLiveResource<Discussion>(`${base}/messages`, (signal, previous) => loadDiscussion(base, signal, previous), true, topics);
  const error = discussion.error;
  const messages = (discussion.data?.messages || []).map(message=>message.runtimeDelivery?.text?{...message,text:message.runtimeDelivery.text}:message), replies = discussion.data?.replies || [], repliesStatus = discussion.data?.repliesStatus || "";
  const [attachments,setAttachments] = useState<Attachment[]>([]);
  const attachmentPicker=useRef<HTMLInputElement>(null);
  const [messageMode,setMessageMode]=useState<"queue"|"steer">("steer");
  const [draft, setDraft] = useSessionDraft(
    `relay:product-draft:${actorId}:${conversation.id}`,
  );
  const [delivery, setDelivery] = useState<Input["delivery"]>(
    allowAI && !group ? "auto" : "discussion_only",
  );
  const [reply, setReply] = useState<{
    id?: string;
    event?: { sessionId: string; sequence: number };
    label: string;
    quote?: string;
  }>();
  const memberKey = members.join("\0");
  const mentioned = useMemo(() => personal ? { ids: [] as string[], all: false } : readMentions(draft, members), [draft, memberKey, personal]);
  const [archive, setArchive] = useState<{ seq: number; text: string }>(),
    [archiveProject, setArchiveProject] = useState("");
  const [preview, setPreview] = useState<Schema["MessagePreview"]>(),
    [previewError, setPreviewError] = useState("");
  const op = useOperation();
  const [renaming, setRenaming] = useState(false);
  const [titleDraft, setTitleDraft] = useState("");
  const composerFormId = useId();
  const sessionExpected = Boolean(
    conversation.sessionId || projectAssistant || conversation.kind === "task" && hasExecution,
  );
  const session = useSessionEvents(
    sessionExpected ? `${base}/session` : undefined,
    topics,
  );
  const { activateStream } = session;
  const processModel = tab === "process" && (personal || canChangeModel) ? session.data : undefined;
  const hasMenuActions = group || projectAssistant || conversation.kind === "chat" || !!processModel;
  const [stopping, setStopping] = useState(false);
  const [editingPending, setEditingPending] = useState<PendingInput>();
  const [loadingHint, setLoadingHint] = useState(false);
  const [clockNow, setClockNow] = useState(() => Date.now());
  // The project router also works on other threads. Only delivered replies
  // belong to this discussion. Its raw events remain in the project process.
  const sessionEvents = projectAssistant ? [] : session.data?.events || [];
  const liveAnswer = projectAssistant ? undefined : session.stream.live;
  const replyCheckpoint = useMemo(() => {
    if (!projectAssistant || !session.data) return;
    // A reply can reach the channel before the router finishes its other work.
    const results = new Map<string, number>();
    const events = session.data.events;
    for (let i = events.length - 1; i >= 0; i--) {
      const { type, data, seq } = events[i];
      if (type === "turn/end") return seq;
      if (!data.callId) continue;
      if (type === "tool/result") results.set(data.callId, seq);
      if (type === "tool/call" && data.name === "orchestrator_reply" && results.has(data.callId)) return results.get(data.callId);
    }
  }, [projectAssistant, session.data?.events]);
  useEffect(() => {
    if (replyCheckpoint !== undefined && !error) discussion.refresh();
  }, [replyCheckpoint, discussion.refresh, error]);
  const messageIdSet = useMemo(() => new Set(messages.map((m) => m.id)), [messages]);
  const pendingQueue = usePendingInputs(session.data?.projections?.inbox, messageIdSet);

  const sessionFacts = useMemo(() => {
    const consumedByRequestId = new Map<string, SessionEvent>();
    const humanInputs: { event: SessionEvent; human: string; channel?: string }[] = [];
    const resultsByCall = new Map<string, SessionEvent>();
    const spawnByChild = new Map<string, { call: SessionEvent; result?: SessionEvent }>();
    const hiddenToolSeqs = new Set<number>();

    for (const event of sessionEvents) {
      if ((event.type === "tool/result" || event.type === "tool/ptc-dispatch") && event.data.callId) {
        resultsByCall.set(event.data.callId, event);
      }
    }
    for (const event of sessionEvents) {
      if ((event.type === "tool/call" || event.type === "tool/ptc-dispatch-start") && event.data.callId) {
        const res = resultsByCall.get(event.data.callId);
        const text = res?.data.content?.map((b) => b.text || "").join("\n") || "";
        const match = /^started subagent ([^\s]+)/.exec(text.trim());
        if (match?.[1]) {
          spawnByChild.set(match[1], { call: event, result: res });
        }
      }
      if (event.type === "user/message") {
        try {
          const parsed = JSON.parse(event.data.content?.map((b) => b.text || "").join("\n") || "");
          if (parsed.kind === "human_input" && typeof parsed.request_id === "string") {
            consumedByRequestId.set(parsed.request_id, event);
            if (personal && typeof parsed.text === "string" && !messageIdSet.has(parsed.request_id)) {
              humanInputs.push({
                event,
                human: parsed.text,
                channel: parsed.channel === "im" ? "dingtalk" : undefined,
              });
            }
          }
        } catch { /* ignore non-json */ }
      }
    }

    const teammateCards = !group
      ? sessionEvents
          .filter((event) => event.type === "subagent/catalog" && event.data.childId)
          .map((event) => {
            const spawn = spawnByChild.get(event.data.childId!);
            if (spawn) hiddenToolSeqs.add(spawn.call.seq);
            return { event, spawn };
          })
      : [];

    const turnMarkers = !group
      ? sessionEvents.filter(
          (event) =>
            event.type === "turn/end" &&
            (event.data.reason === "aborted" || event.data.reason === "error"),
        )
      : [];

    return {
      consumedByRequestId,
      humanInputs,
      teammateCards,
      hiddenToolSeqs,
      turnMarkers,
    };
  }, [sessionEvents, personal, group, messageIdSet]);

  useEffect(() => {
    if (!session.data?.running) setStopping(false);
  }, [session.data?.running]);

  const recentPendingExists = useMemo(() => {
    if (group) return false;
    const now = Date.now();
    return messages.some(
      (m) =>
        m.effect !== "discussion_only" &&
        m.deliveryState === "accepted" &&
        !sessionFacts.consumedByRequestId.has(m.id) &&
        now - Date.parse(m.createdAt) < 4000,
    );
  }, [group, messages, sessionFacts.consumedByRequestId]);

  useEffect(() => {
    if (!recentPendingExists) return;
    setClockNow(Date.now());
    const timer = setInterval(() => setClockNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, [recentPendingExists]);

  const initialLoading =
    (!discussion.data && !discussion.error && discussion.loading) ||
    (sessionExpected && !session.data && !session.error && session.loading);

  useEffect(() => {
    if (!initialLoading) {
      setLoadingHint(false);
      return;
    }
    const timer = setTimeout(() => setLoadingHint(true), 400);
    return () => clearTimeout(timer);
  }, [initialLoading]);

  const input = useCallback((override?: Input["delivery"]): Input => {
    const content = {
      text: reply?.quote ? `${reply.quote}\n\n${draft.trim()}` : draft.trim() || (attachments.length ? "请查看附件。" : ""),
      attachments:attachments.map(item=>item.id),mode:messageMode,
      delivery: group ? ("discussion_only" as const) : projectAssistant ? ("ai" as const) : allowAI ? override || delivery : ("discussion_only" as const),
      ...(reply?.id ? { replyTo: reply.id } : {}),
      ...(reply?.event ? { replyEvent: reply.event } : {}),
      ...(mentioned.all ? { mentionAll: true } : {}),
      ...(mentioned.ids.length ? { mentions: mentioned.ids } : {}),
    };
    return {
      id: stableId(
        `relay:message-operation:${actorId}:${conversation.id}`,
        JSON.stringify(content),
      ),
      ...content,
    };
  }, [draft, delivery, allowAI, group, projectAssistant, reply, mentioned, actorId, conversation.id, attachments, messageMode]);
  useEffect(() => {
    setPreview(undefined);
    setPreviewError("");
    if (conversation.kind !== "task" || !draft.trim()) return;
    const controller = new AbortController();
    const timer = setTimeout(
      () =>
        void request<Schema["MessagePreview"]>(`${base}/messages/preview`, {
          ...json("POST", input()),
          signal: controller.signal,
        })
          .then((value) => {
            if (!controller.signal.aborted) setPreview(value);
          })
          .catch((e) => {
            if (!controller.signal.aborted) setPreviewError(errorText(e));
          }),
      300,
    );
    return () => {
      clearTimeout(timer);
      controller.abort();
    };
  }, [base, input, draft, group, projectAssistant]);
  async function send(existing?: Message) {
    if (sendBlocked) return;
    if (!existing && !draft.trim() && !attachments.length) return;
    const payload: Input = existing
      ? {
          id: existing.id,
          text: existing.text,attachments:existing.attachments,mode:existing.mode,
          delivery: existing.delivery,
          replyTo: existing.replyTo,
          replyEvent:
            existing.replyEvent?.sessionId &&
            existing.replyEvent.sequence !== undefined
              ? {
                  sessionId: existing.replyEvent.sessionId,
                  sequence: existing.replyEvent.sequence,
                }
              : undefined,
          mentions: existing.mentions,
          mentionAll: existing.mentionAll,
        }
      : input();
    const value = await op.run(async () => {
      try {
        return await request<Message>(`${base}/messages`, json("POST", payload));
      } catch (err) {
        throw new Error(`${existing ? "原消息已保存，重试结果待确认" : "发送结果待确认，内容还在输入框里"}。${errorText(err)}`);
      }
    }); // No success notice: the message itself appears in the conversation.
    if (value) {
      const issue = deliveryIssue(value);
      if (issue) op.report(issue);
      else activateStream();
      // Even a negative delivery receipt refers to a saved message. Retry
      // that row with its ID and attachments, leaving any newer draft alone.
      if (discussion.data || !issue) {
        completeOperation(`relay:message-operation:${actorId}:${conversation.id}`,payload.id);
        if (!existing) {
          setDraft("");setAttachments([]);
          setDelivery(group ? "discussion_only" : "auto");
          setMessageMode("steer");
          setReply(undefined);
        }
      }
      if (discussion.data) discussion.replace({ ...discussion.data,
        messages: [...new Map([...discussion.data.messages, value].map(message => [message.id, message])).values()] });
      discussion.refresh();
      session.refresh();
      onRefresh?.();
    }
  }
  async function retryFailedTurn(turnSeq: number) {
    if (sendBlocked) return;
    const payload: Input = {
      id: stableId(
        `relay:turn-retry:${actorId}:${conversation.id}`,
        String(turnSeq),
      ),
      text: "上一轮因为错误中断了，请从中断的地方继续；已经完成的操作先核对结果，不要重复执行。",
      delivery: projectAssistant || conversation.kind === "task" ? "ai" : "auto",
      mode: "steer",
    };
    const value = await op.run(() =>
      request<Message>(`${base}/messages`, json("POST", payload)),
    );
    if (value) {
      const issue = deliveryIssue(value);
      if (issue) op.report(issue);
      else activateStream();
      if (discussion.data)
        discussion.replace({
          ...discussion.data,
          messages: [
            ...new Map(
              [...discussion.data.messages, value].map((m) => [m.id, m]),
            ).values(),
          ],
        });
      discussion.refresh();
      session.refresh();
      onRefresh?.();
    }
  }
  async function mutateQueue(
    item: PendingInput["item"],
    action: "remove" | "steer" | "edit",
    text?: string,
  ) {
    const done = await op.run(async () => {
      await performQueueAction(`${base}/session/queue`, item, action, text);
      return true;
    });
    if (done) {
      setEditingPending(undefined);
      discussion.refresh();
      session.refresh();
    }
  }
  const assistant = sessionEvents.filter(
    (e) =>
      e.type === "assistant/message" && e.data.content?.some((b) => b.text || b.type==="image"),
  );
  const projectFacts = sessionEvents.flatMap((event) => {
    if (event.type !== "user/message") return [];
    try {
      const fact = JSON.parse(
        event.data.content?.map((b) => b.text || "").join("\n") || "",
      );
      return fact.kind === "project_fact" &&
        typeof fact.projectId === "string" &&
        typeof fact.ticketId === "string"
        ? [{ event, fact }]
        : [];
    } catch {
      return [];
    }
  });
  const tools = !group
    ? sessionEvents.filter(
        (e) =>
          ["tool/call", "tool/ptc-dispatch-start"].includes(e.type) &&
          e.data.name !== "orchestrator_reply" &&
          !sessionFacts.hiddenToolSeqs.has(e.seq),
      )
    : [];
  const compactionRows = !group && session.data ? compactionReceipts(sessionEvents) : [];

  type TimelineRow =
    | { key: string; time: number; seq?: number; tool: SessionEvent }
    | { key: string; time: number; seq?: number; compaction: ReturnType<typeof compactionReceipts>[number] }
    | { key: string; time: number; seq?: number; teammate: (typeof sessionFacts.teammateCards)[number] }
    | { key: string; time: number; seq?: number; turnMarker: SessionEvent }
    | { key: string; time: number; seq?: number; task: NonNullable<Discussion["taskUpdates"]>[number] }
    | { key: string; time: number; seq?: number; message: Message }
    | { key: string; time: number; seq?: number; pendingOrphan: PendingInput }
    | { key: string; time: number; seq?: number; event: SessionEvent }
    | { key: string; time: number; seq?: number; human: string; channel?: string }
    | { key: string; time: number; seq?: number; fact: Record<string, any> }
    | { key: string; time: number; seq?: number; reply: Discussion["replies"][number] };

  const consumedAndEventMax = Math.max(
    0,
    ...sessionEvents.map((e) => (e.time < 1e12 ? e.time * 1000 : e.time)),
    ...replies.map((r) => Date.parse(r.createdAt) || 0),
  );
  const answered = new Set(replies.map(r => r.inputId).filter(Boolean));

  const timeline: TimelineRow[] = [
    ...tools.map((event) => ({ key: `tool-${event.seq}`, seq: event.seq, time: event.time < 1e12 ? event.time * 1000 : event.time, tool: event })),
    ...sessionFacts.teammateCards.map((teammate) => ({
      key: `teammate-${teammate.event.seq}`,
      seq: teammate.event.seq,
      time: teammate.event.time < 1e12 ? teammate.event.time * 1000 : teammate.event.time,
      teammate,
    })),
    ...compactionRows.map((receipt) => ({ key: `compaction-${receipt.id}`, time: receipt.time < 1e12 ? receipt.time * 1000 : receipt.time, compaction: receipt })),
    ...sessionFacts.turnMarkers.map((event) => ({
      key: `turn-end-${event.seq}`,
      seq: event.seq,
      time: event.time < 1e12 ? event.time * 1000 : event.time,
      turnMarker: event,
    })),
    ...(discussion.data?.taskUpdates || []).map((task) => ({ key: `task-${task.id}`, time: Date.parse(task.createdAt), task })),
    ...messages.map((m, idx) => {
      const consumed = !group ? sessionFacts.consumedByRequestId.get(m.id) : undefined;
      const withdrawn = !group && m.runtimeDelivery?.state === "withdrawn";
      const unread =
        !group &&
        !consumed &&
        !withdrawn &&
        !answered.has(m.inputId) &&
        m.effect !== "discussion_only" &&
        (pendingQueue.byRequestId.has(m.id) ||
          m.deliveryState === "pending" ||
          m.deliveryState === "failed" ||
          m.runtimeDelivery?.state === "queued" ||
          !m.runtimeDelivery?.state);
      const time = consumed
        ? (consumed.time < 1e12 ? consumed.time * 1000 : consumed.time)
        : unread
          ? Math.max(consumedAndEventMax, Date.parse(m.createdAt) || 0) + 1 + (m.sequence || idx)
          : Date.parse(m.createdAt);
      return {
        key: `m-${m.id}`,
        ...(consumed ? { seq: consumed.seq } : {}),
        time,
        message: m,
      };
    }),
    ...(personal
      ? pendingQueue.orphanItems.map((entry, idx) => ({
          key: `pending-orphan-${entry.requestId}`,
          time: consumedAndEventMax + 100_000 + idx,
          pendingOrphan: entry,
        }))
      : []),
    ...assistant.map((e) => ({
      key: `a-${e.seq}`,
      seq: e.seq,
      time: e.time < 1e12 ? e.time * 1000 : e.time,
      event: e,
    })),
    ...sessionFacts.humanInputs.map(({ event, human, channel }) => ({
      key: `h-${event.seq}`,
      seq: event.seq,
      time: event.time < 1e12 ? event.time * 1000 : event.time,
      human,
      channel,
    })),
    // One card per task. Placed where the task first appeared in this
    // conversation; its state is the runtime's current one, not the state in
    // the last notification the assistant happened to receive.
    ...[...projectFacts.reduce((tasks, { event, fact }) => {
      const id = `${fact.projectId}:${fact.ticketId}`, first = tasks.get(id)?.first ?? event;
      return tasks.set(id, { first, fact });
    }, new Map<string, { first: (typeof projectFacts)[number]["event"]; fact: (typeof projectFacts)[number]["fact"] }>()).values()].map(({ first, fact }) => {
      const current = ((session.data as { projectFacts?: { projectId: string; ticketId: string }[] } | undefined)?.projectFacts || [])
        .find(item => item.projectId === fact.projectId && item.ticketId === fact.ticketId);
      return {
        key: `fact-${fact.projectId}-${fact.ticketId}`,
        seq: first.seq,
        time: first.time < 1e12 ? first.time * 1000 : first.time,
        fact: { ...fact, ...(current || {}) },
      };
    }),
    ...replies.map((reply) => ({
      key: `reply-${reply.id}`,
      time: Date.parse(reply.createdAt),
      reply,
    })),
  ].sort((a, b) => {
    if (a.time !== b.time) return a.time - b.time;
    if ("seq" in a && "seq" in b && a.seq !== undefined && b.seq !== undefined) return a.seq - b.seq;
    return 0;
  });

  const hasUnreadPending =
    !group &&
    (pendingQueue.items.length > 0 ||
      messages.some(
        (m) =>
          m.effect !== "discussion_only" &&
          m.deliveryState === "accepted" &&
          !answered.has(m.inputId) &&
          !sessionFacts.consumedByRequestId.has(m.id) &&
          !["processed", "withdrawn", "failed"].includes(
            m.runtimeDelivery?.state || "",
          ),
      ));
  const lastRow = timeline.at(-1);
  const lastRowIsUserUnanswered = Boolean(
    lastRow &&
      (("message" in lastRow &&
        lastRow.message.effect !== "discussion_only" &&
        lastRow.message.deliveryState === "accepted" &&
        !answered.has(lastRow.message.inputId) &&
        !["processed", "failed", "withdrawn"].includes(lastRow.message.runtimeDelivery?.state || "")) ||
        "human" in lastRow ||
        "pendingOrphan" in lastRow),
  );
  const waitingForReply = hasUnreadPending || lastRowIsUserUnanswered;
  const conversationRunning = session.data?.running && (!projectAssistant || waitingForReply);
  const hasActiveWork = Boolean(conversationRunning || stopping || waitingForReply);

  useEffect(() => {
    if (
      !sessionExpected ||
      group ||
      session.stream.link === "live" ||
      session.stream.link === "ended" ||
      session.stream.offline ||
      (session.error && !session.data) ||
      (discussion.error && !discussion.data) ||
      !hasActiveWork
    )
      return;
    const timer = setInterval(() => {
      discussion.refresh();
      session.refresh();
    }, 5000);
    return () => clearInterval(timer);
  }, [
    sessionExpected,
    group,
    session.stream.link,
    session.stream.offline,
    Boolean(session.error && !session.data),
    Boolean(discussion.error && !discussion.data),
    hasActiveWork,
    discussion.refresh,
    session.refresh,
  ]);
  const chosenText = () => timeline.flatMap(row => !selectedMessages.has(row.key) ? []
    : "message" in row ? [`> ${people.name(row.message.actorId)}：${row.message.text.split("\n").join("\n> ")}`]
    : "reply" in row ? [`> 项目助手：${row.reply.text.split("\n").join("\n> ")}`] : []).join("\n>\n");
  const askAssistant = async (text: string) => {
    if (!onAskAssistant || !text) return;
    if (await onAskAssistant(text)) { setSelecting(false); setSelectedMessages(new Set()); }
  };
  const createFromMessages = () => {
    const source = { conversationId: conversation.id, messageIds: [] as string[], replyIds: [] as string[] };
    const preview: SelectedTaskMessages["preview"] = [];
    for (const row of timeline) {
      if (!selectedMessages.has(row.key)) continue;
      if ("message" in row) {
        source.messageIds.push(row.message.id);
        preview.push({ author: row.message.actorId, text: row.message.text, createdAt: row.message.createdAt });
      } else if ("reply" in row) {
        source.replyIds.push(row.reply.id);
        preview.push({ author: "项目助手", text: row.reply.text, createdAt: row.reply.createdAt });
      }
    }
    if (preview.length) onCreateTask?.({ source, preview });
  };
  useEffect(()=>{
    const locate=()=>{let target:{conversationId:string;sequence:number}|undefined;try{target=JSON.parse(sessionStorage.getItem('relay:history-target')||'null')}catch{return}
      if(target?.conversationId!==conversation.id)return;
      const row=document.getElementById(`session-event-${target.sequence}`);
      if (row) {
        followingLatest.current = false;
        row.scrollIntoView({ block: "center" });
        row.classList.add("history-target");
        void Promise.allSettled(row.getAnimations().map(animation => animation.finished))
          .then(() => row.classList.remove("history-target"));
        sessionStorage.removeItem("relay:history-target");
      }
    };locate();window.addEventListener('relay-history-target',locate);return()=>window.removeEventListener('relay-history-target',locate);
  },[conversation.id,session.data?.events.length]);
  useLayoutEffect(() => {
    const el = timelineRef.current;
    // With nothing below it yet, the task's work card is what to read; keep
    // it in view instead of jumping past it to an empty bottom.
    if (lead && !messages.length && !replies.length) return;
    if (el && followingLatest.current) el.scrollTop = el.scrollHeight;
  }, [messages.length, sessionEvents.length, liveAnswer, replies.length, discussion.data?.taskUpdates, tab, lead]);
  return (
    <>
    <section
      className="product-conversation conversation-workspace"
      aria-label={personal ? "个人会话" : group ? "项目群聊" : projectAssistant ? "项目助手会话" : "任务评论区"}
      data-personal={personal}
      data-group={group}
      data-selecting={selecting}
      data-replying={!!reply}
    >
      {group && selecting && <div ref={selectionBar} className="group-selection-bar" role="toolbar" aria-label="选择群消息">
        <Button variant="icon" aria-label="取消多选" onClick={() => { setSelecting(false); setSelectedMessages(new Set()); }}><X size={17} /></Button>
        <span className="group-selection-count" role="status">已选 {selectedMessages.size}/100</span>
        {onAskAssistant && <Button disabled={!selectedMessages.size} onClick={() => void askAssistant(chosenText())}><Bot size={15} />交给项目助手</Button>}
        <Button variant="primary" disabled={!selectedMessages.size} onClick={createFromMessages}>创建任务</Button>
      </div>}
      <nav className="product-tabs conversation-heading" aria-label="会话内容" inert={selecting}>
        {personal && <div className="conversation-identity"><span className="conversation-avatar">{conversation.kind === "assistant" ? <Sparkles size={17} /> : <MessageSquare size={17} />}</span><h2>{conversation.title || "个人助手"}</h2></div>}
        {group && <div className="group-identity"><span className="group-header-avatar" aria-hidden="true"><Users size={21} /></span><h2>{groupName || conversation.title || "项目群"}</h2></div>}
        {projectAssistant && <div className="conversation-identity"><span className="conversation-avatar"><Bot size={17} /></span><h2>项目助手</h2><span className="conversation-shared-note">项目成员共用这段对话</span></div>}
        {!group && !projectAssistant && <div className="conversation-tab-group">
        <Button
          aria-pressed={tab === "discussion"}
          onClick={() => setTab("discussion")}
        >
          {personal ? "对话" : group ? "群聊" : "共同评论"}
        </Button>
        {(personal || hasExecution) && (
          <Button
            aria-pressed={tab === "process"}
            onClick={() => setTab("process")}
          >
            过程与工具
          </Button>
        )}
        </div>}
        <div className="conversation-heading-actions">
        {personal&&session.data&&<Button variant="ghost" className="conversation-files" aria-label="文件与产物" aria-expanded={filePanel.open} aria-controls={filePanel.mounted ? filesId : undefined} onClick={filePanel.toggle}><FolderOpen size={16}/><span>文件与产物</span></Button>}
        {!group && !projectAssistant && session.data && <TeamPanel session={session.data} onChild={id=>setTeamChild(id)}/>}
        {projectAssistant && tab === "process" && <Button variant="ghost" onClick={() => setTab("discussion")}>返回对话</Button>}
        {group && conversation.projectId && <GroupAccessRequests projectId={conversation.projectId} />}
        {group && <Popover.Root><Popover.Trigger asChild><Button variant="ghost" className="group-members-button" aria-label={`查看 ${members.length} 位群成员`}><Users size={16} /><span>{members.length} 位成员</span></Button></Popover.Trigger>
          <Popover.Portal><Popover.Content className="conversation-popover group-member-list" side="bottom" align="end" sideOffset={8} collisionPadding={12} aria-label="群成员">
            <strong>群成员</strong>{members.map(id => <div key={id}><span className="mention-avatar" aria-hidden="true">{Array.from(people.name(id))[0]?.toUpperCase()}</span><span>{people.name(id)}{id === actorId ? "（我）" : ""}</span></div>)}
          </Popover.Content></Popover.Portal>
        </Popover.Root>}
        {hasMenuActions && <Popover.Root>
          <Popover.Trigger asChild><Button variant="icon" aria-label="会话更多操作" title="会话更多操作"><MoreHorizontal size={17} /></Button></Popover.Trigger>
          <Popover.Portal>
            <Popover.Content className="conversation-popover conversation-actions-menu" aria-label="会话操作" align="end" sideOffset={6} collisionPadding={12}>
        {projectAssistant && tab === "discussion" && <Popover.Close asChild>
          <Button variant="ghost" onClick={() => setTab("process")}>查看项目助手全部处理记录</Button>
        </Popover.Close>}
        {conversation.kind === "chat" && (
          <>
            <Button onClick={() => { setTitleDraft(conversation.title); setRenaming(true); }}>重命名</Button>
            <Button
              onClick={() =>
                void op.run(
                  () => request(`/api/chats/${enc(conversation.id)}`, json("PATCH", { expectedVersion: conversation.version, archived: !conversation.archivedAt })),
                  conversation.archivedAt ? "已从归档中恢复。" : "已归档。会话历史保留，可在侧栏“已归档”里找回。",
                ).then(done => { if (done) onRefresh?.(); })
              }
            >
              {conversation.archivedAt ? "从归档中恢复" : "归档"}
            </Button>
          </>
        )}
        {!personal && conversation.kind !== "task" && (
          <>
            <Button
              onClick={() =>
                void op.run(
                  () =>
                    request(`${base}/follow`, json("PUT", { following: true })),
                  group ? "已接收群消息提醒。" : "已关注此讨论。",
                )
              }
            >
              {group ? "接收群消息提醒" : "关注讨论"}
            </Button>
            <Button
              onClick={() =>
                void op.run(
                  () =>
                    request(
                      `${base}/follow`,
                      json("PUT", { following: false }),
                    ),
                  group ? "已暂停群消息提醒。" : "已取消关注。",
                )
              }
            >
              {group ? "暂停群消息提醒" : "取消关注"}
            </Button>
          </>
        )}
        {processModel && (
          <SessionModelPicker
            session={processModel}
            endpoint={`${base}/session/model`}
            compact
          />
        )}
            </Popover.Content>
          </Popover.Portal>
        </Popover.Root>}
        </div>
      </nav>
      {teamChild&&<SettingsDialog title="成员对话与工具" onClose={()=>setTeamChild(undefined)}><ProcessView showTeam endpoint={`/api/sessions/${enc(teamChild)}/events`} onError={op.report}/></SettingsDialog>}
      {tab === "process" ? (
        <ProcessView
          endpoint={`${base}/session`}
          topics={topics}
          showTeam={projectAssistant}
          onError={op.report}
          onTask={onTask}
          onArchive={
            personal
              ? (event) =>
                  setArchive({
                    seq: event.seq,
                    text:
                      event.data.content?.map((b) => b.text || "").join("\n") ||
                      "",
                  })
              : undefined
          }
        />
      ) : (
        <>
          <div
            className="product-timeline"
            ref={timelineRef}
            aria-live="off"
            onScroll={() => {
              const el = timelineRef.current;
              if (el) {
                followingLatest.current =
                  el.scrollHeight - el.scrollTop - el.clientHeight < 48;
                setShowLatest(!followingLatest.current);
              }
            }}
          >
            <div className="conversation-reading-column">
            {lead}
            {!timeline.length && !lead && initialLoading && loadingHint && (
              <div className="product-empty">
                <Sparkles size={26} />
                <p>正在读取对话…</p>
              </div>
            )}
            {!timeline.length && !lead && !initialLoading && !discussion.error && (!sessionExpected || Boolean(session.data) || Boolean(session.error)) && (
              <div className="product-empty">
                <Sparkles size={26} />
                <h3>{personal ? "从一个问题开始" : group ? "开始群聊" : projectAssistant ? "问项目助手" : "把背景和目标留在这里"}</h3>
                <p>
                  {personal
                    ? "有什么需要一起处理的？"
                    : group ? "和项目成员聊一聊。" : projectAssistant ? "问项目进展、任务做了什么、东西在哪；要做事时它会建任务。项目成员都能看到这里的对话。" : "讨论、提问，或交给 AI 处理。"}
                </p>
              </div>
            )}
            {timeline.map((row, index) => {
              const previous = timeline[index - 1];
              const separated = group && (!previous || row.time - previous.time > 5 * 60_000 || new Date(row.time).toDateString() !== new Date(previous.time).toDateString());
              const dateLabel = Number.isFinite(row.time) ? new Date(row.time).toLocaleString("zh-CN", { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit" }) : "";
              if ("compaction" in row) return <p key={row.key} className="agent-inline-state" title={row.compaction.error}>{row.compaction.status==="failed"?"上下文整理失败":"上下文整理完成"}</p>;
              if ("tool" in row) return session.data ? <ToolActivity key={row.key} event={row.tool} session={session.data}/> : null;
              if ("teammate" in row) {
                const { event, spawn } = row.teammate;
                const childId = event.data.childId!;
                const liveChild = session.data?.children?.find((c) => c.id === childId) as (NonNullable<Session["children"]>[number] & { task?: string; latestAction?: string; result?: string }) | undefined;
                const active = liveChild?.activity === "running";
                const statusLabel = liveChild?.activity === "running"
                  ? "工作中"
                  : liveChild?.activity === "turn_completed"
                    ? "已完成"
                    : liveChild?.activity === "turn_ended"
                      ? "已中断或失败"
                      : "待确认";
                const spawnArgs = spawn ? toolArgs(spawn.call.data.arguments) : {};
                const taskDesc = liveChild?.task || String(spawnArgs.description || spawnArgs.task || spawnArgs.prompt || "");
                const cardSummary = liveChild?.activity === "turn_completed" && liveChild?.result
                  ? `已完成：${liveChild.result.slice(0, 100)}`
                  : liveChild?.activity === "running" && liveChild?.latestAction
                    ? liveChild.latestAction
                    : taskDesc;
                const spawnResultText = spawn?.result?.data.content?.map((b) => b.text || "").join("\n") || "";
                return (
                  <article key={row.key} className="agent-team-card" data-active={active || undefined}>
                    <div className="agent-team-card-info">
                      <div className="agent-team-card-head">
                        <Users size={13} aria-hidden="true" />
                        <strong>队友「{event.data.label || liveChild?.label || childId}」</strong>
                        <span className="agent-team-card-status">{statusLabel}</span>
                      </div>
                      {cardSummary && <p className="agent-team-card-summary" title={cardSummary}>{cardSummary}</p>}
                      {spawn && (
                        <details>
                          <DisclosureSummary>分派参数与记录</DisclosureSummary>
                          <pre>{JSON.stringify(spawnArgs, null, 2)}</pre>
                          {spawnResultText && <pre>{spawnResultText}</pre>}
                        </details>
                      )}
                    </div>
                    <div className="agent-team-card-actions">
                      <Button
                        type="button"
                        variant="ghost"
                        disabled={event.data.mode === "external"}
                        onClick={() => setTeamChild(childId)}
                      >
                        查看 <ChevronRight size={13} aria-hidden="true" />
                      </Button>
                    </div>
                  </article>
                );
              }
              if ("turnMarker" in row) {
                const reason = row.turnMarker.data.reason;
                if (reason === "aborted") {
                  return (
                    <div key={row.key} className="agent-turn-marker">
                      <span className="agent-turn-marker-rule" aria-hidden="true" />
                      <span className="agent-turn-marker-text">已停止这一轮</span>
                      <span className="agent-turn-marker-rule" aria-hidden="true" />
                    </div>
                  );
                }
                const rawErr = row.turnMarker.data.error || "模型请求失败";
                const firstLine = rawErr.split("\n")[0]?.trim() || rawErr;
                return (
                  <div key={row.key} className="agent-turn-marker is-error">
                    <AlertTriangle size={13} aria-hidden="true" />
                    <span className="agent-turn-marker-text" title={firstLine}>
                      这一轮没有完成：{firstLine}
                    </span>
                    <Popover.Root>
                      <Popover.Trigger asChild>
                        <Button type="button" variant="ghost" className="agent-turn-marker-btn">
                          详情
                        </Button>
                      </Popover.Trigger>
                      <Popover.Portal>
                        <Popover.Content className="conversation-popover agent-turn-marker-detail" side="top" align="start" sideOffset={6} collisionPadding={12}>
                          {rawErr}
                        </Popover.Content>
                      </Popover.Portal>
                    </Popover.Root>
                    {allowAI && (
                      <Button
                        type="button"
                        variant="ghost"
                        className="agent-turn-marker-btn"
                        disabled={op.busy || !!sendBlocked}
                        title={sendBlocked}
                        onClick={() => void retryFailedTurn(row.turnMarker.seq)}
                      >
                        重试
                      </Button>
                    )}
                  </div>
                );
              }
              if ("pendingOrphan" in row) {
                const entry = row.pendingOrphan;
                const pausedInInbox = !session.data?.running;
                const statusText = pausedInInbox
                  ? "已停止 · 下次发送时一起处理"
                  : entry.kind === "next-step"
                    ? "助手下一步会读到"
                    : "排队中 · 这轮结束后处理";
                return (
                  <article className="product-message" data-own data-queued="true" data-pending-footer="true" key={row.key}>
                    <header>
                      <strong>你</strong>
                      {entry.channel === "im" && <span className="message-source-tag">来自钉钉</span>}
                    </header>
                    <div className="conversation-message-body"><MarkdownMessage text={entry.text} /></div>
                    <footer>
                      <span className="product-footer-status">{statusText}</span>
                      {(pausedInInbox || entry.kind === "next-turn") && (
                        <Button type="button" variant="ghost" disabled={op.busy} onClick={() => setEditingPending(entry)}>编辑</Button>
                      )}
                      <Button type="button" variant="ghost" aria-label="撤回这条待读消息" disabled={op.busy} onClick={() => void mutateQueue(entry.item, "remove")}>撤回</Button>
                      {!pausedInInbox && entry.kind === "next-turn" && (
                        <Button type="button" variant="ghost" disabled={op.busy} onClick={() => void mutateQueue(entry.item, "steer")}>现在插入</Button>
                      )}
                    </footer>
                  </article>
                );
              }
              const current = group && "message" in row ? (
                <GroupMessage key={row.key} id={`message-${row.message.id}`} author={row.message.actorId}
                  text={row.message.text} time={row.time} own={row.message.actorId === actorId}
                  compact={!separated && !!previous && "message" in previous && previous.message.actorId === row.message.actorId}
                  attachments={row.message.attachments}
                  mentions={[...(row.message.mentions || []), ...(row.message.mentionAll ? ["全体成员", "all"] : [])]}
                  reply={row.message.replyTo ? (() => { const original = messages.find(message => message.id === row.message.replyTo); return { author: original?.actorId || "引用消息", text: original?.text.slice(0, 120) || "原消息暂不可读取" }; })() : undefined}
                  selecting={selecting} selected={selectedMessages.has(row.key)} selectionLabel={`选择 ${people.name(row.message.actorId)} 的第 ${row.message.sequence} 条消息`}
                  selectionDisabled={!selectedMessages.has(row.key) && selectedMessages.size >= 100} onToggle={() => toggleMessage(row.key)}
                  onSelect={() => selectMessage(row.key, `message-${row.message.id}`)}
                  onReply={() => setReply({ id: row.message.id, label: `${people.name(row.message.actorId)}：${row.message.text.slice(0, 80)}` })}
                  onAsk={onAskAssistant ? () => void askAssistant(`> ${people.name(row.message.actorId)}：${row.message.text.split("\n").join("\n> ")}`) : undefined}
                  error={row.message.error || (!declined(row.message) && ["failed", "unknown", "unavailable"].includes(row.message.runtimeDelivery?.state || "") ? row.message.runtimeDelivery?.reason : undefined)}
                  onRetry={row.message.actorId === actorId && ["failed", "pending"].includes(row.message.deliveryState) ? () => void send(row.message) : undefined}
                  onFeedback={op.report} />
              ) : group && "reply" in row ? (
                <GroupMessage key={row.key} id={`reply-${row.reply.id}`} author="项目助手" text={row.reply.text} time={row.time} ai
                  compact={!separated && !!previous && "reply" in previous} selecting={selecting} selected={selectedMessages.has(row.key)}
                  selectionLabel={`选择项目助手的消息 ${row.reply.id}`} selectionDisabled={!selectedMessages.has(row.key) && selectedMessages.size >= 100}
                  onToggle={() => toggleMessage(row.key)} onSelect={() => selectMessage(row.key, `reply-${row.reply.id}`)}
                  onReply={() => setReply({ label: `项目助手：${row.reply.text.slice(0, 80)}`, quote: `> 回复 项目助手：\n${row.reply.text.split("\n").map(line => `> ${line}`).join("\n")}` })}
                  onAsk={onAskAssistant ? () => void askAssistant(`> 项目助手：${row.reply.text.split("\n").join("\n> ")}`) : undefined}
                  onTask={row.reply.ticketId && onTask ? () => onTask(conversation.projectId!, row.reply.ticketId!) : undefined} onFeedback={op.report} />
              ) : "message" in row ? (() => {
                const m = row.message;
                const isOwn = m.actorId === actorId;
                const isWithdrawn = !group && m.runtimeDelivery?.state === "withdrawn";
                const isConsumed = !group && sessionFacts.consumedByRequestId.has(m.id);
                const pendingEntry = personal && !isWithdrawn && !isConsumed ? pendingQueue.byRequestId.get(m.id) : undefined;
                const sendFailed = ["failed", "pending"].includes(m.deliveryState);
                const ageMs = clockNow - (Date.parse(m.createdAt) || clockNow);
                const runtimeState = m.runtimeDelivery?.state;
                const pausedInInbox = Boolean(pendingEntry && !session.data?.running);

                let pendingLabel = "";
                if (pendingEntry) {
                  pendingLabel = pausedInInbox
                    ? "已停止 · 下次发送时一起处理"
                    : pendingEntry.kind === "next-step"
                      ? "助手下一步会读到"
                      : "排队中 · 这轮结束后处理";
                } else if (m.deliveryState === "accepted" && !isConsumed && !answered.has(m.inputId) &&
                  (runtimeState === "unknown" || runtimeState === "unavailable")) {
                  pendingLabel = "已保存，处理状态待确认";
                } else if (
                  !isWithdrawn &&
                  !isConsumed &&
                  !answered.has(m.inputId) &&
                  m.effect !== "discussion_only" &&
                  m.deliveryState === "accepted" &&
                  (!runtimeState || runtimeState === "queued" || runtimeState === "waiting_worker")
                ) {
                  if (personal) {
                    if (!pendingQueue.known) pendingLabel = "等待助手读取";
                    else if (ageMs >= 3000) pendingLabel = "正在交给助手…";
                  } else if ((projectAssistant || conversation.kind === "task") && ageMs >= 3000) {
                    pendingLabel = projectAssistant ? "等待项目助手读取" : "等待任务助手读取";
                  }
                }

                const hasPendingFooter = Boolean(sendFailed || pendingEntry || pendingLabel || m.error || (!declined(m) && runtimeState === "failed"));
                const imSource = m.source === "im" || m.source === "dingtalk";

                if (isWithdrawn) {
                  return (
                    <article className="product-message" key={row.key} id={`message-${m.id}`} data-own={isOwn}>
                      <header>
                        <strong>{isOwn ? "你" : people.name(m.actorId)}</strong>
                        <time>{dateText(m.createdAt)}</time>
                        {imSource && <span className="message-source-tag">来自钉钉</span>}
                      </header>
                      <p className="message-withdrawn">你撤回了一条消息，助手没有读到。</p>
                      <footer />
                    </article>
                  );
                }

                return (
                  <article
                    className="product-message"
                    key={row.key}
                    id={`message-${m.id}`}
                    data-own={isOwn}
                    data-queued={Boolean(pendingEntry || (pendingLabel && !isConsumed)) || undefined}
                    data-pending-footer={hasPendingFooter || undefined}
                  >
                    {group && selecting && <input className="group-message-check" type="checkbox" aria-label={`选择 ${people.name(m.actorId)} 的第 ${m.sequence} 条消息`} checked={selectedMessages.has(row.key)} disabled={!selectedMessages.has(row.key) && selectedMessages.size >= 100} onChange={() => toggleMessage(row.key)} />}
                    <header>
                      <strong>
                        {isOwn ? "你" : people.name(m.actorId)}
                      </strong>
                      <time>{dateText(m.createdAt)}</time>
                      {imSource && <span className="message-source-tag">来自钉钉</span>}
                      {!group && !personal && m.effect === "discussion_only" && (
                        <span>仅讨论</span>
                      )}
                      {declined(m) && <span>已处理</span>}
                    </header>
                    {m.replyTo && (
                      <small>回复消息 · {m.replyTo}</small>
                    )}
                    <div className="conversation-message-body"><MarkdownMessage text={m.text} mentions={[...(m.mentions || []), ...(m.mentionAll ? ["全体成员", "all"] : [])]} /></div>
                    {!!m.attachments?.length && <Attachments ids={m.attachments} />}
                    <footer>
                      <Button
                        aria-label={`回复 ${people.name(m.actorId)} 的消息`}
                        onClick={() =>
                          setReply({
                            id: m.id,
                            label: m.text.slice(0, 80),
                          })
                        }
                      >
                        <Reply size={13} />
                        回复
                      </Button>
                      {sendFailed && (
                        <>
                          <span className="product-footer-status is-error">{m.deliveryState === "failed" ? "已保存，未送达助手" : "已保存，送达待确认"}</span>
                          {isOwn && <Button disabled={op.busy || !!sendBlocked} title={sendBlocked} onClick={() => void send(m)}>
                            重试
                          </Button>}
                        </>
                      )}
                      {pendingLabel && (
                        <span className="product-footer-status">{pendingLabel}</span>
                      )}
                      {pendingEntry && (pausedInInbox || pendingEntry.kind === "next-turn") && (
                        <Button type="button" variant="ghost" disabled={op.busy} onClick={() => setEditingPending(pendingEntry)}>
                          编辑
                        </Button>
                      )}
                      {pendingEntry && (
                        <Button
                          type="button"
                          variant="ghost"
                          aria-label="撤回这条待读消息"
                          disabled={op.busy}
                          onClick={() => void mutateQueue(pendingEntry.item, "remove")}
                        >
                          撤回
                        </Button>
                      )}
                      {pendingEntry && !pausedInInbox && pendingEntry.kind === "next-turn" && (
                        <Button
                          type="button"
                          variant="ghost"
                          disabled={op.busy}
                          onClick={() => void mutateQueue(pendingEntry.item, "steer")}
                        >
                          现在插入
                        </Button>
                      )}
                      {(m.error ||
                        (!declined(m) && runtimeState === "failed" && m.runtimeDelivery?.reason)) && (
                        <details>
                          <DisclosureSummary>失败原因</DisclosureSummary>
                          <p>
                            {m.error || m.runtimeDelivery?.reason}
                          </p>
                        </details>
                      )}
                    </footer>
                  </article>
                );
              })() : "task" in row ? (
                <article key={row.key} className="product-message group-task-card" aria-label={`同步任务：${row.task.title}`}>
                  <header><strong>任务</strong><time>{dateText(row.task.createdAt)}</time><span>{row.task.status}</span></header>
                  <h3>{row.task.title}</h3>
                  {row.task.summary && <div className="group-task-summary"><MarkdownMessage text={row.task.summary} /></div>}
                  <Button onClick={() => onTask?.(conversation.projectId!, row.task.id)}>查看任务</Button>
                </article>
              ) : "fact" in row ? (() => {
                const f = row.fact;
                const waiting = !f.ended && f.planVersion && !f.approved;
                const asking = !f.ended && Array.isArray(f.questions) && f.questions.some((q: { answer?: unknown }) => !q.answer);
                const state = waiting ? "等你批准方案" : asking ? "等你回答问题"
                  : f.ended ? (f.ended.by === "human" ? "已终止" : f.ended.outcome === "completed" ? "已完成" : "已结束")
                  : f.approved ? "正在实施" : "正在准备方案";
                return (
                  <article key={row.key} className="task-chat-card" data-needs-you={!!(waiting || asking)} aria-label={`任务：${String(f.title || "")}`}>
                    <div>
                      <span className="task-chat-card-state">{state}</span>
                      <strong>{String(f.title || "项目任务")}</strong>
                    </div>
                    {onTask && (
                      <Button className={waiting || asking ? "button primary small" : "button secondary small"} onClick={() => onTask(f.projectId, f.ticketId)}>
                        {waiting ? "去批准" : asking ? "去回答" : "打开任务"}
                      </Button>
                    )}
                  </article>
                );
              })() : "human" in row ? (
                <article className="product-message" data-own key={row.key}>
                  <header>
                    <strong>你</strong>
                    <time>{dateText(row.time)}</time>
                    {row.channel === "dingtalk" && <span className="message-source-tag">来自钉钉</span>}
                  </header>
                  <div className="conversation-message-body"><MarkdownMessage text={row.human} /></div>
                </article>
              ) : "reply" in row ? (
                <article key={row.key} className="product-message product-ai">
                  {group && selecting && <input className="group-message-check" type="checkbox" aria-label={`选择项目助手的消息 ${row.reply.id}`} checked={selectedMessages.has(row.key)} disabled={!selectedMessages.has(row.key) && selectedMessages.size >= 100} onChange={() => toggleMessage(row.key)} />}
                  <header>
                    <strong>项目助手</strong>
                    <time>{dateText(row.time)}</time>
                  </header>
                  <MarkdownMessage text={row.reply.text} />
                  {row.reply.ticketId && onTask && (
                    <Button
                      onClick={() =>
                        onTask(conversation.projectId!, row.reply.ticketId!)
                      }
                    >
                      查看关联任务
                    </Button>
                  )}
                </article>
              ) : (
                <article className="product-message product-ai" id={`session-event-${row.event.seq}`} key={row.key}>
                  <header>
                    <strong>{personal ? "Relay" : projectAssistant ? "项目助手" : "任务助手"}</strong>{row.event.data.model&&<small className="answer-model" title={row.event.data.model.provider}>{row.event.data.model.model}</small>}
                    <time>{dateText(row.time)}</time>
                    {personal && archiveProjects.length > 0 && <MessageActions onSaveToWiki={() => setArchive({
                      seq: row.event.seq,
                      text: row.event.data.content?.map(block => block.text || "").join("\n") || "",
                    })} />}
                  </header>
                  <FullReply text={row.event.data.content?.map(b=>b.text||'').join('\n')||''} truncated={row.event.truncated} endpoint={`${base}/session`} sequence={row.event.seq}/>
                  <SessionImages sessionId={session.data!.sessionId} content={row.event.data.content}/>{personal&&<div className="message-answer-actions"><Button variant="ghost" disabled={forkBusy || session.data?.running} onClick={()=>void forkAt(row.event.seq)}>从这里分支</Button><Button variant="ghost" title={sendBlocked} disabled={forkBusy || session.data?.running || !!sendBlocked} onClick={()=>void forkAt(row.event.seq,true)}>用当前选择的模型重答</Button></div>}
                  {allowAI && conversation.kind === "task" && (
                    <Button
                      onClick={() =>
                        setReply({
                          event: {
                            sessionId: session.data!.sessionId,
                            sequence: row.event.seq,
                          },
                          label: "回复任务助手的这条消息",
                        })
                      }
                    >
                      <Reply size={13} />
                      回复这条回答
                    </Button>
                  )}
                </article>
              );
              return group ? <div key={row.key} className="group-timeline-entry">{separated && dateLabel && <div className="group-time-divider"><time>{dateLabel}</time></div>}{current}</div> : current;
            })}
            {!group&&liveAnswer&&<div className="agent-stream"><MarkdownMessage text={liveAnswer.content.map(b=>b.text||'').join('\n')}/></div>}
            </div>
          </div>
          {!group && sessionExpected && (
            <LiveTail
              running={conversationRunning}
              stopping={stopping}
              events={sessionEvents}
              live={liveAnswer}
              children={projectAssistant ? [] : session.data?.children}
              link={session.stream.link}
              endedReason={session.stream.endedReason}
              offline={session.stream.offline}
              lastFrameAt={session.stream.lastFrameAt}
              resumedAt={session.stream.resumedAt}
              hasActiveWork={hasActiveWork}
              onRefresh={() => {
                discussion.refresh();
                session.refresh();
              }}
            />
          )}
          {showLatest && (
            <Button
              className="product-jump-latest"
              onClick={() => {
                const el = timelineRef.current;
                if (el) {
                  followingLatest.current = true;
                  el.scrollTop = el.scrollHeight;
                  setShowLatest(false);
                }
              }}
            >
              回到最新消息
            </Button>
          )}
          <div className="product-composer" onPaste={event=>{if(event.clipboardData.files.length){event.preventDefault();void uploadFiles(event.clipboardData.files,items=>setAttachments(old=>[...old,...items]),op.report,10-attachments.length)}}}>
            <PendingAttachments items={attachments} onRemove={id=>setAttachments(old=>old.filter(item=>item.id!==id))}/>
            <input ref={attachmentPicker} type="file" multiple hidden onChange={e=>{if(e.target.files)void uploadFiles(e.target.files,items=>setAttachments(old=>[...old,...items]),op.report,10-attachments.length);e.target.value=''}}/>
            {reply && <div className="product-reply-slot">
                <>
                  <span>回复：{reply.label}</span>
                  <Button
                    type="button"
                    aria-label="取消回复"
                    onClick={() => setReply(undefined)}
                  >
                    <X size={13} />
                  </Button>
                </>
            </div>}
            <form id={composerFormId} onSubmit={(e) => { e.preventDefault(); void send(); }}>
            <MentionTextarea
              readOnly={op.busy}
              placeholder={
                personal
                  ? sendBlocked || "说说你想完成什么…"
                  : group ? "发送消息，输入 @ 提及成员" : projectAssistant ? "问项目助手，或请它安排一件事…" : "补充背景、提出问题或说明下一步…"
              }
              value={draft}
              onChange={setDraft}
              members={personal ? [] : members}
              enterToSend={group || projectAssistant}
              onSend={() => void send()}
            />
            </form>
            <div className="product-composer-tools">
              {conversation.kind === "task" && (
                <>
                  <Popover.Root>
                    <Popover.Trigger asChild><Button type="button" variant="icon" aria-label="消息处理选项" title="消息处理选项"><SlidersHorizontal size={16} /></Button></Popover.Trigger>
                    <Popover.Portal><Popover.Content className="conversation-popover conversation-send-options" aria-label="消息处理选项" side="top" align="start" sideOffset={10} collisionPadding={12}>
                  <label className="task-ai-choice"><input type="checkbox" checked={allowAI && (delivery === "ai" || delivery === "auto" && preview?.effect === "worker")} disabled={!allowAI || delivery === "auto" && !preview} onChange={event => setDelivery(event.target.checked ? "ai" : "discussion_only")} />本条交给任务助手处理</label>
                    </Popover.Content></Popover.Portal>
                  </Popover.Root>
                </>
              )}
              {session.data && (personal || canChangeModel) && <SessionModelPicker session={session.data} endpoint={`${base}/session/model`} compact />}
              {(group || projectAssistant) && <span className="group-send-hint">Enter 发送 · Shift+Enter 换行</span>}
              <Button type="button" variant="icon" aria-label="上传本地附件或截图" title="上传本地附件或截图；节点文件可直接填写 节点名:/路径" onClick={()=>attachmentPicker.current?.click()}><Paperclip size={16}/></Button>
              {personal&&<select
                aria-label="生效时机"
                value={messageMode}
                disabled={!session.data?.running}
                style={{visibility:session.data?.running?"visible":"hidden",pointerEvents:session.data?.running?"auto":"none"}}
                onChange={e=>setMessageMode(e.target.value as "queue"|"steer")}
              >
                <option value="steer">下一步读到</option>
                <option value="queue">这轮结束后</option>
              </select>}
              <div className="conversation-composer-spacer" />
              {/* Always in the toolbar's fixed row, so appearing and disappearing moves nothing. */}
              {personal && <span className="conversation-running" style={{visibility:session.data?.running?"visible":"hidden"}} role="status">
                <Loader2 className="spin" size={14} aria-hidden="true" />
                <Button
                  type="button"
                  variant="ghost"
                  disabled={op.busy || stopping}
                  onClick={() => {
                    setStopping(true);
                    void op
                      .run(() => request(`${base}/session/interrupt`, json("POST", {})))
                      .then(() => session.refresh());
                  }}
                >
                  {stopping ? "停止中…" : "停止"}
                </Button>
              </span>}
              {conversation.kind === "task" && <Popover.Root>
                <Popover.Trigger asChild>
                  <Button type="button" variant="ghost" className="product-preview" disabled={!draft.trim()} aria-label="查看发送预览" title={previewError || "发送预览"}>
                    <Info size={13} /><span>{preview ? preview.effect === "discussion_only" ? "仅讨论" : "发送给 AI" : draft.trim() ? "确认中" : "发送预览"}</span>
                  </Button>
                </Popover.Trigger>
                <Popover.Portal><Popover.Content className="conversation-popover conversation-preview-detail" aria-label="发送预览" side="top" align="end" sideOffset={10} collisionPadding={12}>
                  {preview ? `${effects[preview.effect]} · ${preview.reason}` : previewError || (draft.trim() ? "正在生成预览…" : "暂无预览")}
                </Popover.Content></Popover.Portal>
              </Popover.Root>}
              <Button
                className={group ? "product-send" : "button primary product-send"}
                type="submit"
                form={composerFormId}
                disabled={op.busy || !!sendBlocked || !draft.trim() && !attachments.length}
                aria-label={op.busy ? "发送中" : "发送"}
                title={sendBlocked || (op.busy ? "发送中" : "发送")}
              >
                {group ? <SendHorizontal size={19} /> : <ArrowUp size={16} />}
              </Button>
            </div>
          </div>
        </>
      )}
      {editingPending && (
        <EditPendingDialog
          entry={editingPending}
          busy={op.busy}
          onClose={() => setEditingPending(undefined)}
          onSave={(text) => mutateQueue(editingPending.item, "edit", text)}
        />
      )}
      <FeedbackPopover
        label="会话反馈"
        className="product-feedback"
        items={[
          ...(op.feedback ? [{ id: "action", ...op.feedback }] : []),
          ...(error
            ? [{ id: "read", message: error, tone: "error" as const }]
            : []),
          ...(previewError
            ? [{ id: "preview", message: previewError, tone: "error" as const }]
            : []),
          ...(repliesStatus === "unavailable"
            ? [{ id: "router", message: "项目助手的回复暂不可读取，已保存讨论不受影响。", tone: "warning" as const }]
            : []),
          ...(session.error
            ? [
                {
                  id: "session",
                  message: !session.data && discussion.data
                    ? "助手的回复暂时读不到，你的消息都在。"
                    : `AI 过程暂不可读取：${session.error}`,
                  tone: "warning" as const,
                },
              ]
            : []),
        ]}
      />
      {renaming && (
        <SettingsDialog title="重命名会话" onClose={() => setRenaming(false)} busy={op.busy}>
          <form className="modal-form" onSubmit={event => {
            event.preventDefault();
            const title = titleDraft.trim();
            if (!title) return;
            void op.run(() => request(`/api/chats/${enc(conversation.id)}`, json("PATCH", { expectedVersion: conversation.version, title })), "已重命名。")
              .then(done => { if (done) { setRenaming(false); onRefresh?.(); } });
          }}>
            <label>名称<input autoFocus maxLength={500} value={titleDraft} onChange={event => setTitleDraft(event.target.value)} /></label>
            <div className="product-inline-actions">
              <Button type="button" onClick={() => setRenaming(false)}>取消</Button>
              <Button type="submit" className="button primary" disabled={op.busy || !titleDraft.trim()}>保存</Button>
            </div>
          </form>
        </SettingsDialog>
      )}
      {archive && (
        <SettingsDialog
          title="保存到项目 Wiki"
          onClose={() => setArchive(undefined)}
          busy={op.busy}
        >
          <form
            className="modal-form"
            onSubmit={(e) => {
              e.preventDefault();
              void op
                .run(
                  () =>
                    request(
                      `/api/projects/${enc(archiveProject)}/wiki/notes`,
                      json("POST", {
                        conversationId: conversation.id,
                        seq: archive.seq,
                      }),
                    ),
                  "已保存到项目 Wiki 的“待整理的笔记”。",
                )
                .then((v) => {
                  if (v) setArchive(undefined);
                });
            }}
          >
            <p>
              项目成员可查看保存的消息。
            </p>
            <label>
              目标项目
              <Select
                aria-label="保存目标项目"
                value={archiveProject}
                onValueChange={setArchiveProject}
              >
                <option value="">选择项目</option>
                {archiveProjects.map((p) => (
                  <option key={p.id} value={p.id}>
                    {p.name}
                  </option>
                ))}
              </Select>
            </label>
            <details open>
              <DisclosureSummary>所选消息预览</DisclosureSummary>
              <MarkdownMessage text={archive.text} />
            </details>
            <div className="product-inline-actions">
              <Button type="button" onClick={() => setArchive(undefined)}>
                取消
              </Button>
              <Button type="submit" disabled={op.busy || !archiveProject}>
                保存到 Wiki
              </Button>
            </div>
            <FeedbackPopover
              label="保存反馈"
              items={op.feedback ? [{ id: "archive", ...op.feedback }] : []}
            />
          </form>
        </SettingsDialog>
      )}
    </section>
    {filePanel.mounted && <SuperagentFiles id={filesId} endpoint={`${base}/session/files`} panelState={filePanel} />}
    </>
  );
}
