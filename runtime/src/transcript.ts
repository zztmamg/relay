import type { SessionEvent } from '@deepseek-ai/dsh-session'
import type { ContentBlock } from '@deepseek-ai/dsh-llm'
import '@deepseek-ai/dsh-subagent'
import '@deepseek-ai/dsh-jobs'
import '@deepseek-ai/dsh-llm-retry'
import { textPage } from '../vendor/superagent/src/app/cards.ts'
import { RelayError } from './contracts.ts'

export function publicContent(content: readonly ContentBlock[]) {
  return content.flatMap(block => {
    if (block.type === 'text') return [{ type: 'text', text: block.text }]
    if (block.type === 'file') return [{ type: 'file', attachment: block.attachment } as any]
    if (block.type === 'image') return [{ type: 'image', attachment: block.attachment } as any]
    return []
  })
}

// A Worker may prepare a private request for one person. The shared
// transcript must not expose the draft's reason or its source trigger.
function publicToolArgs(call: { name: string; arguments: unknown }) {
  return call.name === 'relay_node_access' ? '{}' : call.arguments
}

// The UI never receives request headers, reasoning streams or hidden history.
// Full public text remains readable through the upstream resource pager.
export function publicEvents(events: readonly SessionEvent[]) {
  return events.flatMap(event => {
    const base = { seq: event.seq, time: event.time, type: event.type }
    switch (event.type) {
      case 'user/message': return [{ ...base, data: { role: 'user', content: publicContent(event.data.content) } }]
      case 'assistant/message': return [{ ...base, data: { role: 'assistant', phase: event.data.message.content.some(block=>block.type==='tool-call') ? 'progress' : 'answer', content: publicContent(event.data.message.content), model: event.data.message.source?.kind==='model'?{provider:event.data.message.source.provider,model:event.data.message.source.model}:undefined, interrupted: event.data.interrupted,
        ...(event.data.usage ? { usage: event.data.usage } : {}) } }]
      case 'tool/call': return [{ ...base, data: { callId: event.data.callId, name: event.data.name, arguments: publicToolArgs(event.data) } }]
      case 'tool/result': return [{ ...base, data: { callId: event.data.message.toolCallId, content: publicContent(event.data.message.content), isError: event.data.message.isError, error: event.data.error?.reason } }]
      case 'tool/ptc-dispatch-start': return [{ ...base, data: { callId: event.data.subCallId, parentCallId: event.data.parentCallId,
        rootCallId: event.data.rootCallId, name: event.data.name, arguments: publicToolArgs(event.data) } }]
      case 'tool/ptc-dispatch': return [{ ...base, data: { callId: event.data.subCallId, parentCallId: event.data.parentCallId,
        rootCallId: event.data.rootCallId, name: event.data.name, arguments: publicToolArgs(event.data),
        content: publicContent(event.data.content), isError: event.data.isError, error: event.data.error?.reason } }]
      case 'subagent/catalog': return [{ ...base, data: { childId: event.data.childId, label: event.data.label, mode: event.data.mode } }]
      case 'job/registered': return [{ ...base, data: { jobId: event.data.jobId, owner: event.data.owner, name: event.data.kind, label: event.data.label,
        callId: event.data.toolCall?.callId, rootCallId: event.data.toolCall?.rootCallId, startedAt: event.data.startedAt } }]
      case 'job/settled': return [{ ...base, data: { jobId: event.data.jobId, owner: event.data.owner, name: event.data.kind, label: event.data.label,
        callId: event.data.toolCall?.callId, rootCallId: event.data.toolCall?.rootCallId, startedAt: event.data.startedAt,
        finishedAt: event.data.finishedAt, status: event.data.status, cause: event.data.cause, producerReported: event.data.producerReported, detail: event.data.detail } }]
      case 'turn/end': return [{ ...base, data: { reason: event.data.reason.kind,
        ...(event.data.reason.kind === 'error' ? { error: event.data.reason.error.message } : {}) } }]
      case 'turn/start': return [{ ...base, data: {} }]
      // Log-only marker at the restored/inherited cut. A compaction opened
      // before this event belongs to a lifecycle that cannot still be open.
      case 'session/end-seed': return [{ ...base, data: {} }]
      case 'llm/retry': return [{ ...base, data: { status:'retrying', retry:event.data.retry, delayMs:event.data.delayMs, provider:event.data.provider } }]
      case 'llm/retry-started': return [{ ...base, data: {status:'retry-started',retry:event.data.retry} }]
      default: return compactionEvent(base, event)
    }
  })
}

// Compaction is a durable lifecycle, not a boolean: `start` opens it,
// `summary` carries what was replaced, and `end.error` distinguishes a failed
// attempt from a completed one. Keep the ids and error so the web view can say
// "整理完成" only when it actually completed.
type PublicEvent = { seq: number; time: number; type: string; data: Record<string, any> }
function compactionEvent(base: { seq: number; time: number; type: string }, event: SessionEvent): PublicEvent[] {
  const type = String(event.type)
  if (!type.startsWith('compaction/')) return []
  const data = ((event as unknown as { data?: Record<string, any> }).data) ?? {}
  switch (type) {
    case 'compaction/start':
      return [{ ...base, data: { status: 'started', compactionId: data.compactionId, turn: data.turn } }]
    case 'compaction/summary':
      return [{ ...base, data: { status: 'summarizing', compactionId: data.compactionId,
        shadowedItemCount: Array.isArray(data.shadowedSeqs) ? data.shadowedSeqs.length : undefined,
        shadowedTokenCount: data.shadowedTokenCount } }]
    case 'compaction/end':
      return [{ ...base, data: { status: data.error ? 'failed' : 'completed', compactionId: data.compactionId,
        ...(data.error ? { error: String(data.error) } : {}) } }]
    case 'compaction/prune':
      return [{ ...base, data: { status: 'pruned', shadowedItemCount: Array.isArray(data.shadowedSeqs) ? data.shadowedSeqs.length : undefined,
        shadowedTokenCount: data.shadowedTokenCount } }]
    default:
      return []
  }
}

// Bound the transport projection only; the original event stays in DSH's log.
export function publicEventPage(events: readonly SessionEvent[], after = -1, limit = 100) {
  const visible = publicEvents(events.filter(event => event.seq > after))
  const bounded = visible.slice(0, limit).map(event => {
    const encoded = JSON.stringify(event.data)
    if (encoded.length <= 16_000) return { ...event, truncated: false }
    const data = event.data as Record<string, unknown>
    return { ...event, truncated: true, data: { ...data,
      ...(data.arguments !== undefined ? { arguments: typeof data.arguments === 'string' ? data.arguments.slice(0, 4_000) : JSON.stringify(data.arguments).slice(0, 4_000) } : {}),
      ...(data.content !== undefined ? { content: [{ type: 'text', text: JSON.stringify(data.content).slice(0, 8_000) + '\n[显示已截断，可读取完整公开记录]' }] } : {}),
      ...(typeof data.error === 'string' ? { error: data.error.slice(0, 8_000) } : {}),
      ...(typeof data.label === 'string' ? { label: data.label.slice(0, 8_000) } : {}),
      ...(typeof data.detail === 'string' ? { detail: data.detail.slice(0, 8_000) } : {}),
    } }
  })
  const page: typeof bounded = []
  let bytes = 0
  for (const event of bounded) {
    const size = Buffer.byteLength(JSON.stringify(event))
    if (page.length && bytes + size > 512_000) break
    page.push(event); bytes += size
  }
  const more = visible.length > page.length
  return { events: page, hasMore: more, nextAfter: more ? page.at(-1)!.seq : events.at(-1)?.seq ?? after }
}

export function publicEventText(events: readonly SessionEvent[], seq: number, offset: number, limit: number) {
  const event = publicEvents(events.filter(event => event.seq === seq))[0]
  if (!event) throw new RelayError(404, 'event_not_found', '公开记录不存在。')
  return textPage(`event/${seq}`, JSON.stringify(event, null, 2), offset, limit)
}
