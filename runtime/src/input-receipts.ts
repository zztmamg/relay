import type { Store } from '../vendor/superagent/src/app/store.ts'
import { threadKey, type Ticket } from '../vendor/superagent/src/core/model.ts'

export type InputReceipt = { id: string; text?:string; state: 'withdrawn' | 'waiting_worker' | 'queued' | 'delivered' | 'processed' | 'failed' | 'unknown'; ticketId?: string; reason?: string; decision?: 'ignore' | 'stop' | 'unavailable' | 'filtered' }

// The original accept Decision owns the primary Ticket. A later related Ticket
// may cite the same trigger; list order must never silently change the target.
export function primaryTicket(store: Store, triggerId: string): Ticket | undefined {
  const trigger = store.triggers.get(triggerId)
  const decision = trigger?.threads.flatMap(ref=>store.decisions.byThread(threadKey(ref)))
    .filter(decision=>decision.ticketId&&decision.triggerIds.includes(triggerId))
    .sort((a,b)=>a.at.localeCompare(b.at))[0]
  if (decision?.ticketId) return store.tickets.get(decision.ticketId)
  return store.tickets.list().reverse().find(ticket => ticket.origin.triggerId === triggerId || ticket.origin.triggerIds.includes(triggerId))
}

export function inputReceipt(store: Store, id: string): InputReceipt {
  const trigger = store.triggers.get(id)
  if (!trigger) return { id, state: 'unknown', reason: '原输入尚无运行时回执' }
  const disposition = store.triggers.disposition(id)
  const decision = disposition?.decisionId ? store.decisions.get(disposition.decisionId) : undefined
  const target = typeof trigger.meta.targetTicket === 'string' ? store.tickets.get(trigger.meta.targetTicket) : primaryTicket(store, id)
  if (target) {
    const input = target.inputs.find(input => input.kind === 'trigger' && input.triggerId === id)
    const result = { id, ticketId: target.id }
    if (input?.kind === 'trigger') {
      const read = input.readAt ?? (input.readAt === undefined ? input.deliveredAt : undefined)
      const assignment = target.assignments.find(assignment => assignment.id === input.deliveredTo)
      if (read && assignment?.idleAt && assignment.idleAt >= read) return { ...result, state: 'processed' }
      if (read) return { ...result, state: 'delivered' }
    }
    if (target.ended?.by === 'human') return { ...result, state: 'failed', reason: '原任务已明确终止，讨论保留；新请求须重新交办' }
    return { ...result, state: 'queued' }
  }
  if (disposition?.filtered) return { id, state: 'failed', decision: 'filtered', reason: '本条消息未进入 AI 处理；消息已保留。' }
  if (decision && ['ignore', 'stop', 'unavailable'].includes(decision.kind)) {
    const kind = decision.kind as 'ignore' | 'stop' | 'unavailable'
    const reasons = { ignore: '项目助手未将本条消息建立为任务；消息已保留。', stop: '本条请求已停止，未创建任务；消息已保留。', unavailable: '项目助手暂不可用，未创建任务；消息已保留。' }
    // Keep the terminal admission result for pending task comments. The UI can
    // distinguish an ignored group request from an actual processing failure.
    return { id, state: 'failed', decision: kind, reason: reasons[kind] }
  }
  return { id, state: 'waiting_worker' }
}
