import * as Popover from '@radix-ui/react-popover'
import { useEffect, useRef, useState } from 'react'
import { AlertTriangle, Loader2, RefreshCw, X } from 'lucide-react'
import { Button } from './ui/Button'
import { activeCompaction } from './compaction'
import { toolActivitySummary } from './AgentActivity'
import type { Session } from './live-conversation'
import type { EndedReason, StreamLink, StreamState } from './useSessionStream'

type Event = Session['events'][number]

const STALE_MS = 20_000

export function findLast<T>(
  items: readonly T[],
  predicate: (item: T) => boolean,
): T | undefined {
  for (let i = items.length - 1; i >= 0; i -= 1) {
    if (predicate(items[i])) return items[i]
  }
  return undefined
}

function formatTime(ms: number) {
  return new Date(ms).toLocaleTimeString('zh-CN', {
    hour: '2-digit',
    minute: '2-digit',
    hour12: false,
  })
}

function findLatestOpenTurnStart(events: Event[]) {
  const lastEndSeq =
    findLast(events, (event) => event.type === 'turn/end')?.seq ?? -1
  const lastSeedSeq =
    findLast(events, (event) => event.type === 'session/end-seed')?.seq ?? -1
  const boundary = Math.max(lastEndSeq, lastSeedSeq)
  return findLast(
    events,
    (event) => event.type === 'turn/start' && event.seq > boundary,
  )
}

function findLatestOpenTool(events: Event[]) {
  const turnStartSeq = findLatestOpenTurnStart(events)?.seq ?? -1
  const lastEndSeq =
    findLast(events, (event) => event.type === 'turn/end')?.seq ?? -1
  const boundary = Math.max(turnStartSeq - 1, lastEndSeq)
  const settled = new Set(
    events
      .filter(
        (event) =>
          event.seq > boundary &&
          (event.type === 'tool/result' || event.type === 'tool/ptc-dispatch'),
      )
      .map((event) => event.data.callId),
  )
  return findLast(
    events,
    (event) =>
      event.seq > boundary &&
      (event.type === 'tool/call' || event.type === 'tool/ptc-dispatch-start') &&
      event.data.name !== 'orchestrator_reply' &&
      !settled.has(event.data.callId),
  )
}

export function LiveTail({
  running = false,
  stopping = false,
  events = [],
  live,
  children = [],
  link,
  endedReason,
  offline,
  lastFrameAt,
  resumedAt,
  hasActiveWork,
  onRefresh,
}: {
  running?: boolean
  stopping?: boolean
  events?: Event[]
  live?: StreamState['live']
  children?: Session['children']
  link: StreamLink
  endedReason?: EndedReason
  offline: boolean
  lastFrameAt?: number
  resumedAt?: number
  hasActiveWork: boolean
  onRefresh: () => void
}) {
  const [now, setNow] = useState(() => Date.now())
  const mountedAtRef = useRef(Date.now())
  const disconnectedSinceRef = useRef<number | undefined>(undefined)
  const [dismissedDisconnectAt, setDismissedDisconnectAt] = useState<
    number | undefined
  >(undefined)
  const [announcement, setAnnouncement] = useState('')
  const previousPhaseRef = useRef<string>('')

  const activeTurnStart = running ? findLatestOpenTurnStart(events) : undefined
  const activeTurnMs = activeTurnStart
    ? activeTurnStart.time < 1e12
      ? activeTurnStart.time * 1000
      : activeTurnStart.time
    : undefined

  useEffect(() => {
    if (link === 'retrying' && hasActiveWork) {
      disconnectedSinceRef.current ??= Date.now()
    } else if (link === 'live') {
      disconnectedSinceRef.current = undefined
      setDismissedDisconnectAt(undefined)
    }
  }, [link, hasActiveWork])

  useEffect(() => {
    if (!running && !(link === 'retrying' && hasActiveWork)) return
    setNow(Date.now())
    const stepMs = link === 'retrying' ? 5_000 : 15_000
    const timer = setInterval(() => setNow(Date.now()), stepMs)
    return () => clearInterval(timer)
  }, [running, link, hasActiveWork])

  const workingChildren = children.filter(
    (child) => child.activity === 'running',
  ).length

  const disconnectStart = disconnectedSinceRef.current
  const sinceMount = now - mountedAtRef.current
  const sinceResume = resumedAt ? now - resumedAt : Infinity
  const sinceFrame = lastFrameAt ? now - lastFrameAt : Infinity
  const sinceDisconnect = disconnectStart ? now - disconnectStart : 0

  const staleNotice =
    link === 'retrying' &&
    !offline &&
    hasActiveWork &&
    sinceMount >= STALE_MS &&
    sinceResume >= STALE_MS &&
    sinceFrame >= STALE_MS &&
    sinceDisconnect >= STALE_MS &&
    dismissedDisconnectAt !== disconnectStart

  const offlineNotice = link !== 'ended' && offline && hasActiveWork
  const endedNotice = link === 'ended'

  const progressAnchor = lastFrameAt ?? mountedAtRef.current
  const hhmm = formatTime(progressAnchor)

  let activityText = ''
  if (running || stopping) {
    const compaction = activeCompaction(events)
    const retryBoundary = activeTurnStart?.seq ?? -1
    const lastRetrySignal = findLast(
      events,
      (event) =>
        event.seq > retryBoundary &&
        ['llm/retry', 'llm/retry-started', 'assistant/message'].includes(
          event.type,
        ),
    )
    const openTool = findLatestOpenTool(events)
    const streamingText = live?.content?.some(
      (block) => block.type === 'text' && block.text,
    )

    if (stopping) {
      activityText = '正在停止，等当前命令收尾…'
    } else if (compaction) {
      activityText = '正在整理上下文'
    } else if (
      lastRetrySignal &&
      (lastRetrySignal.type === 'llm/retry' ||
        lastRetrySignal.type === 'llm/retry-started')
    ) {
      const n = (lastRetrySignal.data as { retry?: number }).retry
      activityText = n
        ? `模型请求失败，正在自动重试（第 ${n} 次）`
        : '模型请求失败，正在自动重试'
    } else if (openTool) {
      activityText = toolActivitySummary(openTool).activeText
    } else if (streamingText) {
      activityText = '正在写回答'
    } else if (workingChildren > 0) {
      activityText = `${workingChildren} 位队友在工作`
    } else {
      activityText = '正在思考'
    }

    if (
      workingChildren > 0 &&
      !activityText.includes('位队友在工作')
    ) {
      activityText = `${activityText} · ${workingChildren} 位队友在工作`
    }

    if (activeTurnMs && now - activeTurnMs >= 60_000) {
      const minutes = Math.floor((now - activeTurnMs) / 60_000)
      activityText = `${activityText} · ${minutes} 分钟`
    }
  } else if (workingChildren > 0) {
    activityText = `${workingChildren} 位队友在工作`
  }

  useEffect(() => {
    const lastEnd = findLast(events, (e) => e.type === 'turn/end')
    const currentPhase = endedNotice || offlineNotice || staleNotice
      ? 'interrupted'
      : running
        ? 'running'
        : lastEnd?.data?.reason === 'aborted'
          ? `aborted:${lastEnd.seq}`
          : lastEnd?.data?.reason === 'error'
            ? `error:${lastEnd.seq}`
            : previousPhaseRef.current === 'running'
              ? 'completed'
              : 'idle'
    if (previousPhaseRef.current && currentPhase !== previousPhaseRef.current) {
      if (currentPhase === 'running') setAnnouncement('开始工作')
      else if (currentPhase === 'completed') setAnnouncement('已完成')
      else if (currentPhase.startsWith('aborted:')) setAnnouncement('已停止')
      else if (currentPhase.startsWith('error:'))
        setAnnouncement('这一轮没有完成')
      else if (currentPhase === 'interrupted') setAnnouncement('实时更新已中断')
    }
    previousPhaseRef.current = currentPhase
  }, [running, endedNotice, offlineNotice, staleNotice, events])

  const showWarning = endedNotice || offlineNotice || staleNotice
  const showActivity = !showWarning && Boolean(activityText)

  const warningText = endedNotice
    ? endedReason === 'unauthorized'
      ? '登录状态已失效，无法继续接收更新'
      : '无法读取这段对话的更新'
    : offlineNotice
      ? `网络已断开 · 显示的是 ${hhmm} 的进度`
      : `实时更新中断 · 显示的是 ${hhmm} 的进度`

  const warningDetail = endedNotice
    ? endedReason === 'unauthorized'
      ? '登录状态已失效，请重新登录后读取这段对话。'
      : '你可能已失去访问权限，或对话已被删除。'
    : '页面暂时收不到这段对话的实时更新。页面断开不会停止助手的工作，恢复后会自动补齐中间的进展。'

  return (
    <>
      <div className="sr-only" aria-live="polite" aria-atomic="true">
        {announcement}
      </div>
      <div className="agent-live-tail" aria-live="off">
        {showWarning ? (
          <div className="agent-live-tail-row is-warning">
            <Popover.Root>
              <Popover.Trigger asChild>
                <Button
                  type="button"
                  variant="plain"
                  className="agent-live-tail-summary"
                  title={warningText}
                >
                  <AlertTriangle size={14} aria-hidden="true" />
                  <span>{warningText}</span>
                </Button>
              </Popover.Trigger>
              <Popover.Portal>
                <Popover.Content
                  className="conversation-popover agent-live-tail-popover"
                  side="top"
                  align="start"
                  sideOffset={8}
                  collisionPadding={12}
                >
                  {warningDetail}
                </Popover.Content>
              </Popover.Portal>
            </Popover.Root>
            <div className="agent-live-tail-actions">
              {!endedNotice && (
                <Button
                  type="button"
                  variant="ghost"
                  className="agent-live-tail-btn"
                  onClick={onRefresh}
                >
                  <RefreshCw size={12} aria-hidden="true" />
                  刷新
                </Button>
              )}
              {staleNotice && (
                <Button
                  type="button"
                  variant="plain"
                  className="agent-live-tail-close"
                  aria-label="关闭此提示"
                  title="关闭此提示"
                  onClick={() => setDismissedDisconnectAt(disconnectStart)}
                >
                  <X size={13} aria-hidden="true" />
                </Button>
              )}
            </div>
          </div>
        ) : showActivity ? (
          <div className="agent-live-tail-row">
            <Loader2 size={13} className="spin" aria-hidden="true" />
            <span className="agent-live-tail-text" title={activityText}>
              {activityText}
            </span>
          </div>
        ) : null}
      </div>
    </>
  )
}
