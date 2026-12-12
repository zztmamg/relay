import { SessionImages } from './Attachments';
import { useState } from "react";
import { ChevronRight, Terminal } from "lucide-react";
import { MarkdownMessage } from "./Conversation";
import { Button } from "./ui/Button";
import { MessageActions } from "./ui/MessageActions";
import { DisclosureSummary } from "./ui/DisclosureSummary";
import { Select } from "./ui/Select";
import { SessionModelSelector, type ModelGroup, type ModelRoute } from "./SessionModelSelector";
import "./superagent.css";
type Event = { seq: number; time: number; type: string; truncated?: boolean; data: { model?: {provider:string;model:string}; phase?:string; callId?: string; parentCallId?: string; name?: string; arguments?: unknown;
  content?: { type: string; text?: string; attachment?: {attachmentId:string;name?:string} }[]; isError?: boolean; error?: string; childId?: string; label?: string; mode?: string; reason?: string;
  jobId?: string; status?: string; producerReported?: boolean; detail?: string; compactionId?: string; shadowedItemCount?: number; shadowedTokenCount?: number; turn?: number | null } };
type Fact = { callId: string; success: boolean; exitCode?: number | null; kind?: string; cwd?: string };
type ChildSession = { id: string; label?: string; mode: string; activity: string };
type Session = { sessionId: string; parentSessionId?: string; events: Event[]; facts: Fact[]; nextAfter?: number; hasMore?: boolean; latestSequence?: number;
  running?: boolean;
  projections?: Record<string, any>;
  children?: ChildSession[];
  model?: { lastUsed: ModelRoute | null; next: ModelRoute | null } };
type EventPage = { text: string; next_offset: number | null };
const textOf = (event?: Event) => event?.data.content?.map(block => block.text || "").join("\n") || "";
function argsOf(value: unknown): Record<string, unknown> {
  try { const parsed = typeof value === "string" ? JSON.parse(value) : value; return parsed && typeof parsed === "object" ? parsed : {}; } catch { return {}; }
}

export function ModelChoice({ label, value, onChange, groups, effort, onEffort, emptyLabel = "使用运行时默认模型" }: { label: string; value: string; onChange: (value: string) => void; groups: ModelGroup[]; effort: string; onEffort: (value: string) => void; emptyLabel?: string }) {
  const choices = groups.flatMap(group => group.models.map(model => ({ id: `${group.id}/${model.id}`, label: `${group.name} / ${model.name}` })));
  const selected = groups.flatMap(group => group.models.map(model => ({ ...model, route: `${group.id}/${model.id}` }))).find(model => model.route === value);
  const efforts = selected?.reasoning?.efforts || [];
  return <><label>{label}<Select aria-label={label} value={value} onValueChange={onChange}>
    <option value="">{emptyLabel}</option>
    {value && !choices.some(choice => choice.id === value) && <option value={value}>{value}（当前配置）</option>}
    {choices.map(choice => <option key={choice.id} value={choice.id}>{choice.label}</option>)}
  </Select></label><label>{label}思考强度<Select aria-label={`${label}思考强度`} value={effort} onValueChange={onEffort} disabled={!efforts.length && !effort}>
    <option value="">使用模型默认值</option>
    {effort && !efforts.some(item => item.id === effort) && <option value={effort}>{effort}（当前配置）</option>}
    {efforts.map(item => <option key={item.id} value={item.id}>{item.name}</option>)}
  </Select></label></>;
}

export function SessionModelPicker({ session, endpoint, compact = false }: { session: Session; endpoint: string; compact?: boolean }) {
  return <SessionModelSelector session={session} endpoint={endpoint} compact={compact} />;
}

export function SessionTranscript({ session, onChild, loadEvent, onError, onTask, onArchive, personal = false, showChildren = true }: { session: Session; onChild: (id: string) => void;
  showChildren?: boolean;
  personal?: boolean;
  onArchive?: (event: Event) => void;
  onTask?: (project: string, task: string) => void;
  loadEvent?: (seq: number, offset: number) => Promise<EventPage>; onError?: (message: string) => void }) {
  const results = new Map(session.events.filter(event => event.type === "tool/result" || event.type === "tool/ptc-dispatch").map(event => [event.data.callId, event]));
  const jobs = new Map(session.events.filter(event => event.type === "job/registered" || event.type === "job/settled").map(event => [event.data.callId, event]));
  const childStates: Record<string, string> = { running: "运行中", turn_completed: "本轮完成", turn_ended: "本轮中断或失败", idle: "当前空闲", unknown: "执行状态待确认", unavailable: "状态不可读取" };
  const archiveAction = (event: Event) => onArchive && <MessageActions onSaveToWiki={() => onArchive(event)} />;
  return <div className="sa-transcript" aria-label={personal ? "个人对话记录" : "公开执行过程"}>
    {showChildren && !!session.children?.length && <section className="sa-children" aria-label="子 Agent 分工与状态"><h4>子 Agent</h4>{session.children.map(child =>
      <Button key={child.id} className="sa-child" onClick={() => onChild(child.id)} disabled={child.mode === "external"}>
        <span>子 Agent · {child.label || child.id}</span><span className="sa-child-status">{childStates[child.activity] || "状态待确认"}</span>
      </Button>)}</section>}
    {session.events.map(event => {
      if (event.type === "assistant/message") return (textOf(event)||event.data.content?.some(b=>b.type==="image")) && <div className="sa-message" key={event.seq}>{personal && <div className="sa-message-author">Relay</div>}<MarkdownMessage text={textOf(event)}/><SessionImages sessionId={session.sessionId} content={event.data.content}/><FullEvent event={event} load={loadEvent} onError={onError}/>{archiveAction(event)}</div>;
      if (event.type === "user/message") {
        const value = argsOf(textOf(event));
        if (value.kind === "project_fact" && onTask && typeof value.projectId === "string" && typeof value.ticketId === "string") {
          const report = argsOf(value.report);
          return <article className="sa-report" key={event.seq}><strong>{String(value.title)}</strong>
            {typeof report.summary === "string" && <MarkdownMessage text={report.summary}/>}
            <p>{value.ended ? "任务已结束" : value.approved ? "方案已批准" : value.planVersion ? "等待方案批准" : "项目处理中"}</p>
            <Button onClick={() => onTask(value.projectId as string, value.ticketId as string)}>查看项目任务</Button></article>;
        }
        if (value.kind === "human_input" && typeof value.text === "string") return <div key={event.seq} className="sa-message sa-human">{personal && <div className="sa-message-author">你</div>}<MarkdownMessage text={value.text}/>{archiveAction(event)}</div>;
        return <details key={event.seq} className="sa-source"><DisclosureSummary>输入与来源</DisclosureSummary><pre>{textOf(event)}</pre><FullEvent event={event} load={loadEvent} onError={onError}/></details>;
      }
      if (event.type === "subagent/catalog") return !showChildren || session.children ? null : <Button key={event.seq} className="sa-child" onClick={() => onChild(event.data.childId!)}><span>子 Agent · {event.data.label || event.data.childId} · 状态待确认</span><ChevronRight size={14} aria-hidden="true"/></Button>;
      if (event.type === "turn/end" && event.data.reason !== "completed") return <p key={event.seq} className="sa-turn-state">本轮结束：{event.data.reason === "aborted" ? "已中断" : event.data.reason}{event.data.error && ` · ${event.data.error}`}</p>;
      if (event.type !== "tool/call" && event.type !== "tool/ptc-dispatch-start") return null;
      const args = argsOf(event.data.arguments);
      const result = results.get(event.data.callId);
      const job = jobs.get(event.data.callId);
      const fact = session.facts.find(item => item.callId === event.data.callId);
      const object = String(args.command || args.file_path || args.path || args.pattern || args.query || args.resource || args.description || "");
      const jobStatus = job?.type === "job/settled" ? !job.data.producerReported ? "后台结果待确认"
        : job.data.status === "completed" ? "后台已结束" : job.data.status === "killed" ? "后台中断" : "后台失败" : job ? "后台运行" : undefined;
      const status = jobStatus || (!result ? "等待结果" : result.data.isError ? "失败" : fact?.exitCode != null ? `退出 ${fact.exitCode}` : fact?.kind === "promoted" || fact?.kind === "background" ? "后台运行" : "已返回");
      const failed = result?.data.isError || (job?.type === "job/settled" && (job.data.status !== "completed" || !job.data.producerReported)) ||
        (fact && !fact.success && fact.kind !== "promoted" && fact.kind !== "background");
      return <article key={event.seq} className="sa-action" data-failed={failed || undefined} data-nested={!!event.data.parentCallId || undefined}>
        <div className="sa-action-heading"><Terminal size={14}/><strong>{event.data.name}</strong><span title={status}>{status}</span></div>
        {typeof args.description === "string" && <p>{args.description}</p>}{object && <code className="sa-action-object">{object}</code>}
        {fact?.cwd && <small>{fact.cwd}</small>}
        <details open={!!result?.data.isError}><DisclosureSummary>参数与结果</DisclosureSummary><pre>{JSON.stringify(args, null, 2)}</pre><pre>{result ? textOf(result) || result.data.error || "工具未返回正文" : "尚未收到结果"}</pre>
          {job && <pre className="sa-job-result">{JSON.stringify(job.data, null, 2)}</pre>}
          <FullEvent event={event} load={loadEvent} onError={onError}/>{result && <FullEvent event={result} load={loadEvent} onError={onError}/>} {job && <FullEvent event={job} load={loadEvent} onError={onError}/>}</details>
      </article>;
    })}
  </div>;
}

function FullEvent({ event, load, onError }: { event: Event; load?: (seq: number, offset: number) => Promise<EventPage>; onError?: (message: string) => void }) {
  const [text, setText] = useState("");
  const [offset, setOffset] = useState<number | null>(0);
  const [busy, setBusy] = useState(false);
  if (!event.truncated || !load) return null;
  async function read() {
    if (busy || offset === null || !load) return;
    setBusy(true);
    try { const page = await load(event.seq, offset); setText(value => value + page.text); setOffset(page.next_offset); }
    catch (error) { onError?.(error instanceof Error ? error.message : "完整记录读取失败"); }
    finally { setBusy(false); }
  }
  return <div>{offset !== null && <Button aria-busy={busy} aria-disabled={busy} onClick={() => void read()}>{text ? "继续读取公开记录" : "读取完整公开记录"}</Button>}{text && <pre>{text}</pre>}</div>;
}
