import { SessionImages } from './Attachments'
import { useEffect, useState } from 'react'
import {
  ChevronRight,
  Loader2,
  Check,
  AlertCircle,
  Search,
  Terminal,
  Users,
  Wrench,
} from 'lucide-react'
import { MarkdownMessage } from './Conversation'
import type { Session } from './live-conversation'
import { Button } from './ui/Button'
import './agent-activity.css'
import { request } from './api'

type Event = Session['events'][number]
export const toolArgs = (value: unknown): Record<string, any> => {
  try {
    return typeof value === 'string' ? JSON.parse(value) : value || {}
  } catch {
    return {}
  }
}
const text = (event?: Event) =>
  event?.data.content?.map((b) => b.text || '').join('\n') || ''

export function toolActivitySummary(event: Event) {
  const input = toolArgs(event.data.arguments)
  const name = event.data.name || '工具'
  const readLike = /read|view|open|stat|list|inspect|info/.test(name)
  const searchLike = /grep|glob|search|find|fetch/.test(name)
  const reading = readLike || searchLike
  const shell = /bash|shell/.test(name)
  const team = /subagent|send_message|list_agents|interrupt_agent/.test(name)
  const label = reading
    ? '检索与阅读'
    : shell
      ? '运行命令'
      : team
        ? '团队协作'
        : '调用工具'
  const activeVerb = shell
    ? '正在运行命令'
    : searchLike
      ? '正在检索'
      : readLike
        ? '正在读取'
        : `正在调用 ${name}`
  const summary = String(
    input.command ||
      input.file_path ||
      input.path ||
      input.pattern ||
      input.query ||
      input.resource ||
      input.description ||
      input.task ||
      input.prompt ||
      input.message ||
      input.target ||
      input.ticket_id ||
      '',
  )
  return {
    name,
    input,
    reading,
    shell,
    team,
    label,
    summary,
    activeText: summary ? `${activeVerb} · ${summary}` : activeVerb,
  }
}

export function ToolActivity({
  event,
  session,
}: {
  event: Event
  session: Session
}) {
  const [open, setOpen] = useState(false)
  const [complete, setComplete] = useState<Event>(),
    [completeResult, setCompleteResult] = useState<Event>(),
    [error, setError] = useState('')
  const storedResult = session.events.find(
    (e) =>
      (e.type === 'tool/result' || e.type === 'tool/ptc-dispatch') &&
      e.data.callId === event.data.callId,
  )
  useEffect(() => {
    if (!open) return
    const controller = new AbortController()
    const read = async (item: Event) => {
      let offset: number | null = 0,
        raw = ''
      while (offset !== null) {
        const page: { text: string; next_offset: number | null } =
          await request(
            `/api/sessions/${encodeURIComponent(session.sessionId)}/events/${item.seq}?offset=${offset}&limit=20000`,
            { signal: controller.signal },
          )
        raw += page.text
        offset = page.next_offset
      }
      return JSON.parse(raw) as Event
    }
    void Promise.all([
      event.truncated ? read(event).then(setComplete) : undefined,
      storedResult?.truncated
        ? read(storedResult).then(setCompleteResult)
        : undefined,
    ]).catch(() => {
      if (!controller.signal.aborted)
        setError('完整记录暂不可读取，可关闭后重试。')
    })
    return () => controller.abort()
  }, [open, event.seq, storedResult?.seq, session.sessionId])
  const info = toolActivitySummary(complete || event)
  const { name, input, reading, shell, team, label, summary } = info
  const result = completeResult || storedResult
  const ended =
    !result &&
    session.events.some((e) => e.seq > event.seq && e.type === 'turn/end')
  const failed = !!result?.data.isError
  const Icon = reading ? Search : shell ? Terminal : team ? Users : Wrench
  return (
    <div
      className="agent-tool"
      id={`session-event-${event.seq}`}
      data-failed={failed || undefined}
    >
      <button
        className="agent-tool-summary"
        onClick={() => setOpen(!open)}
        aria-expanded={open}
      >
        <Icon size={14} />
        <strong>{label}</strong>
        <span className="agent-tool-name">{name}</span>
        <code title={summary}>{summary}</code>
        {result ? (
          failed ? (
            <AlertCircle size={13} />
          ) : (
            <Check size={13} />
          )
        ) : ended ? (
          <span>本轮已结束</span>
        ) : (
          <Loader2 size={13} className="spin" />
        )}
        <ChevronRight size={13} className={open ? 'rotated' : ''} />
      </button>
      {open && (
        <div className="agent-tool-details">
          <strong>参数</strong>
          <pre>{JSON.stringify(input, null, 2)}</pre>
          <strong>
            {result ? '结果' : ended ? '本轮结束，未收到结果' : '等待结果'}
          </strong>
          <pre>{text(result) || result?.data.error || ''}</pre>
          <SessionImages
            sessionId={session.sessionId}
            content={result?.data.content}
          />
          {error && <span role="status">{error}</span>}
        </div>
      )}
    </div>
  )
}

export function TeamPanel({
  session,
  onChild,
}: {
  session: Session
  onChild: (id: string) => void
}) {
  const [open, setOpen] = useState(false),
    children = session.children || []
  if (!children.length) return null
  const activeCount = children.filter((child) => child.activity === 'running').length
  const buttonLabel = activeCount
    ? `队友 · ${activeCount} 位在工作`
    : `队友 · ${children.length}`
  const exchanges = session.events
    .filter(
      (event) =>
        ['tool/call', 'tool/ptc-dispatch-start'].includes(event.type) &&
        /send_message|subagent/.test(event.data.name || ''),
    )
    .slice(-12)
  return (
    <div className="agent-team">
      <Button
        variant="ghost"
        onClick={() => setOpen(!open)}
        aria-expanded={open}
        aria-label={buttonLabel}
      >
        <Users size={16} />
        <span className="agent-team-label">{buttonLabel}</span>
        <span className="agent-team-count" aria-hidden="true">
          {activeCount || children.length}
        </span>
        <ChevronRight size={14} />
      </Button>
      {open && (
        <div
          className="agent-team-panel"
          onKeyDown={(event) => {
            if (event.key === 'Escape') setOpen(false)
          }}
          role="region"
          aria-label="协作团队"
        >
          <Button variant="ghost" onClick={() => setOpen(false)}>
            关闭
          </Button>
          <div className="agent-team-owner">
            <strong>当前助手</strong>
            <span>{session.running ? '工作中' : '空闲'}</span>
          </div>
          {!children.length && (
            <p>
              当前由这个助手独立处理。创建子 Agent 后，分工和进展会显示在这里。
            </p>
          )}
          {children.map((child) => (
            <div className="agent-team-member" key={child.id}>
              <div>
                <strong>{child.label || '子 Agent'}</strong>
                <span>
                  {
                    (
                      {
                        running: '工作中',
                        turn_completed: '本轮完成',
                        turn_ended: '已中断或失败',
                        idle: '空闲',
                        unknown: '待确认',
                        unavailable: '暂不可读',
                      } as Record<string, string>
                    )[child.activity]
                  }
                </span>
              </div>
              {(child as any).task && (
                <MarkdownMessage text={(child as any).task} />
              )}{' '}
              {(child as any).parentId && (
                <small>
                  由 {(child as any).parentLabel || '当前助手'} 分派
                </small>
              )}
              {(child as any).latestAction && (
                <code>{(child as any).latestAction}</code>
              )}
              {(child as any).result && (
                <details>
                  <summary>最近回复与结果</summary>
                  <MarkdownMessage text={(child as any).result} />
                </details>
              )}
              <Button
                variant="ghost"
                disabled={child.mode === 'external'}
                onClick={() => onChild(child.id)}
              >
                查看成员对话与工具
              </Button>
            </div>
          ))}
          {!!exchanges.length && (
            <details>
              <summary>最近协作消息 · {exchanges.length}</summary>
              {exchanges.map((event) => (
                <ToolActivity key={event.seq} event={event} session={session} />
              ))}
            </details>
          )}
        </div>
      )}
    </div>
  )
}
