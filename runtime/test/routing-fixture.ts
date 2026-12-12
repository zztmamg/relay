import type { GenerateOptions } from '@deepseek-ai/dsh-llm'

type Call = { id: string; name: string; arguments: object }
// Deterministic model decisions for the real upstream routing/resource tools.
export function routingFixture(options: GenerateOptions): { call?: Call } | undefined {
  const history = JSON.stringify(options.messages)
  const users = options.messages.filter(message => message.role === 'user').flatMap(message => message.content).flatMap(block => {
    if (block.type !== 'text') return []
    try { return [JSON.parse(block.text)] } catch { return [] }
  })
  const result = (callId: string): any => {
    for (const message of options.messages) {
      if (message.role !== 'tool' || message.toolCallId !== callId) continue
      for (const block of message.content) {
        if (block.type === 'text') { try { return JSON.parse(block.text) } catch { /* other content */ } }
      }
    }
  }
  if (options.model === 'router-test') {
    const candidates = users.filter(value => value.kind === 'candidate')
    if (!candidates.at(-1)?.text?.startsWith('ROUTE_')) return
    const pending = candidates.filter(value => value.text?.startsWith('ROUTE_') && !history.includes(`route-decide-${value.trigger_id}`))
    const release = candidates.some(value => value.text === 'ROUTE_RELEASE')
    const candidate = (release && pending.find(value => value.text === 'ROUTE_HOLD')) || pending.at(-1)
    if (!candidate || candidate.text === 'ROUTE_HOLD' && !release) return {}
    const id = candidate.trigger_id
    if (history.includes(`route-decide-${id}`)) return {}
    if (candidate.text.startsWith('ROUTE_PROBE') && !result(`route-read-${id}`)) {
      return { call: { id: `route-read-${id}`, name: 'orchestrator_read', arguments: { resource: `trigger/${id}`, offset: 0, limit: 4000 } } }
    }
    const attach = candidate.text.match(/^ROUTE_ATTACH ([a-z0-9]+)/)
    const decision = attach ? { kind: 'attach', trigger_id: id, ticket_id: attach[1] }
      : ['ROUTE_CONTEXT_SEED', 'ROUTE_HOLD', 'ROUTE_RELEASE', 'ROUTE_IGNORE'].includes(candidate.text) ? { kind: 'ignore', trigger_id: id, reason: '只记录上下文讨论' }
      : { kind: 'accept', trigger_id: id, title: candidate.text.split(' ')[0], worktree_name: 'route-probe', acknowledgement: '读取来源并调查这项请求，提交方案。' }
    return { call: { id: `route-decide-${id}`, name: 'orchestrator_route', arguments: { decisions: [decision] } } }
  }
  const assignment = users.find(value => value.ticket_id && value.trigger?.text?.startsWith('ROUTE_'))
  if (!assignment) return
  const probe = assignment.trigger.text.startsWith('ROUTE_PROBE')
  if (probe) {
    let offset = 0
    for (;;) {
      const page = result(`probe-read-${offset}`)
      if (!page) return { call: { id: `probe-read-${offset}`, name: 'orchestrator_read', arguments: { resource: `trigger/${assignment.trigger.trigger_id}`, offset, limit: 512 } } }
      if (page.next_offset === null) break
      if (typeof page.next_offset !== 'number' || page.next_offset <= offset) throw new Error('Invalid resource continuation')
      offset = page.next_offset
    }
    const foreign = assignment.trigger.text.match(/DENY_TICKET ([a-z0-9]+)/)?.[1]
    if (foreign && !history.includes('probe-denied')) return { call: { id: 'probe-denied', name: 'orchestrator_read', arguments: { resource: `ticket/${foreign}` } } }
    if (!history.includes('probe-follow')) return { call: { id: 'probe-follow', name: 'orchestrator_thread_follow', arguments: { thread: 'relay:context-thread', reason: '读取相关讨论的事实，不接管其任务' } } }
    const outside = users.find(value => value.text === 'ROUTE_OTHER' && value.trigger_id)
    if (outside && !history.includes(`handback-${outside.trigger_id}`)) return { call: { id: `handback-${outside.trigger_id}`, name: 'orchestrator_trigger_handback', arguments: { trigger_id: outside.trigger_id, reason: '独立新目标，交给项目 Router 重新接单' } } }
  }
  if (!history.includes('probe-plan')) return { call: { id: 'probe-plan', name: 'relay_plan', arguments: {
    goal: probe ? '核对全部来源和相关讨论' : assignment.trigger.text,
    scope: '调查范围', acceptance: ['交付有来源的调查结论'], steps: ['等待批准后整理结论'], completionTarget: '有来源的调查结论',
  } } }
  return {}
}
