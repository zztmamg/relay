import { z } from 'zod'
import type { Store } from '../vendor/superagent/src/app/store.ts'
import { tool, type Tool } from '../vendor/superagent/src/app/tools/tool.ts'
import { Id, RelayError } from './contracts.ts'
import { NodeShareSnapshot } from './node-admission.ts'
import type { Planning } from './planning.ts'
import type { Platform } from './platform.ts'

// Resolve the human who contributed this input, even on a ticket that has
// several participants. No tool argument can supply or override an actor.
export function accessOrigin(store: Store, ticketId: string, requested?: string) {
  const ticket = store.tickets.get(ticketId)
  if (!ticket || ticket.ended) throw new RelayError(409, 'task_ended', '该任务已结束，不能再请求权限。')
  const ids = new Set([ticket.origin.triggerId, ...ticket.origin.triggerIds])
  for (const input of ticket.inputs) {
    if (input.kind === 'trigger' && input.human && !input.context) ids.add(input.triggerId)
  }
  const people = [...ids].flatMap(id => {
    const trigger = store.triggers.get(id)
    if (trigger?.source !== 'relay' || !trigger.human || !trigger.actor.id || trigger.meta.planDecision) return []
    return [{ triggerId: id, requesterId: trigger.actor.id }]
  })
  const origin = requested ? people.find(t => t.triggerId === requested)
    : new Set(people.map(t => t.requesterId)).size === 1 ? people[0] : undefined
  if (!origin) throw new RelayError(409, 'source_required', '请从当前任务中指定导致这项申请的原始用户输入 triggerId。不能代其他项目或无关讨论申请。')
  return origin
}

export function nodeAccessTools(platform: Platform | undefined, projectId: string, ticketId: string, store: Store, planning: Planning): Tool[] {
  if (!platform) return []
  return [
    tool({
      name: 'relay_node_access',
      description: '先核对已授权的项目资料和 Wiki。无参数时列出可申请的项目节点。确需使用时，用节点 ID、原因和相关用户输入起草限时完整访问申请。只交给交办人本人，不通知群或管理员。请勿在原因中写入私人资料。申请和批准都不表示已连接，也不能代替任务或发布审批。',
      schema: z.object({
        nodeId: Id.optional(), reason: z.string().trim().min(1).max(300).optional(),
        triggerId: Id.optional(), minutes: z.number().int().min(1).max(30).default(15),
      }).strict(),
      execute: async ({ nodeId, reason, minutes, triggerId }, signal) => {
        const snapshot = NodeShareSnapshot.parse(await platform.request('/v1/access', signal))
        const nodes = (snapshot.nodeShares ?? []).filter(v => v.projectId === projectId && v.state === 'active' && v.requireApproval)
        if (!nodeId && !reason) return { nodes: nodes.map(v => v.nodeId) }
        if (!nodeId || !reason || !nodes.some(v => v.nodeId === nodeId))
          throw new RelayError(400, 'invalid_node_request', '请选择可申请的项目节点并说明理由。')
        const origin = accessOrigin(store, ticketId, triggerId)
        return platform.request('/v1/node-access/draft', signal, {
          projectId, ticketId, ...origin, nodeId, minutes, reason,
          planVersion: planning.get(ticketId)?.version ?? 0,
        })
      },
    }),
  ]
}
