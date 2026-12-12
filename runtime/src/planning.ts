import { z } from 'zod'
import type { Store } from '../vendor/superagent/src/app/store.ts'
import type { Key } from '../vendor/superagent/src/kv.ts'
import { RelayError, type Actor } from './contracts.ts'
import type { CodeBase } from './code.ts'

export const PlanSchema = z.object({
  goal: z.string().trim().min(1), scope: z.string().trim().min(1),
  acceptance: z.array(z.string().trim().min(1)).min(1),
  steps: z.array(z.string().trim().min(1)).min(1),
  completionTarget: z.string().trim().min(1),
  pullRequestTarget: z.object({ repository: z.string().regex(/^[A-Za-z0-9_.-]+\/[A-Za-z0-9_.-]+$/),
    stage: z.enum(['created', 'merged']), baseBranch: z.string().trim().min(1),
  }).strict().optional().describe('PR 交付声明仓库、目标分支及创建或合并终点；未配置 GitHub 的普通任务省略。'),
  deliveryTargets: z.array(z.object({ resourceId: z.string().min(1), kind: z.enum(['deployment', 'migration']) }).strict()).max(10).optional()
    .describe('发布或迁移交付须声明具体已开放资源；资源动作仍需要另行批准具体候选，普通报告任务省略。'),
}).strict()
export type Plan = z.infer<typeof PlanSchema> & { version: number; createdAt: string; codeBase?: CodeBase; approval?: { actorId: string; at: string } }
const planKey = (ticketId: string) => `relay:plan:${ticketId}` as Key<Plan>

// Stable schemas/tool inventory; the guard re-reads the effective version at
// execution time so queued calls and descendants cannot retain old authority.
const INVESTIGATION = new Set(['read', 'read_image', 'glob', 'grep', 'web_search', 'web_fetch', 'skill',
  'orchestrator_read', 'orchestrator_ack', 'orchestrator_trigger_handback', 'orchestrator_thread_unrelated',
  'orchestrator_thread_follow', 'relay_plan', 'relay_progress', 'relay_read', 'relay_evidence', 'relay_attachment_read','relay_nodes','relay_node_read',
  'subagent', 'list_subagent_models', 'send_message', 'list_agents', 'interrupt_agent', 'todo_write',
  'relay_node_access', 'relay_wiki_info', 'relay_wiki_search', 'relay_wiki_read', 'relay_discussion_read', 'relay_deployment_list', 'relay_deployment_read', 'relay_project_tools', 'relay_github_read'])

export class Planning {
  constructor(private readonly store: Store) {}
  get(ticketId: string): Plan | undefined { return this.store.get(planKey(ticketId)) }
  propose(ticketId: string, input: z.infer<typeof PlanSchema>, codeBase?: CodeBase): Plan {
    return this.store.atomic(() => {
      const plan: Plan = { ...input, version: (this.get(ticketId)?.version ?? 0) + 1, createdAt: new Date().toISOString(),
        ...(codeBase ? { codeBase } : {}) }
      this.store.set(planKey(ticketId), plan)
      return plan
    })
  }
  // Called only by the authenticated human command bridge; never registered as
  // a model tool. Go remains the authority for actor/project admission.
  approve(ticketId: string, version: number, actor: Actor): Plan {
    return this.store.atomic(() => {
      const plan = this.get(ticketId)
      if (!plan || plan.version !== version) throw new RelayError(409, 'stale_plan', '方案版本已变化，请查看当前方案。')
      if (plan.approval) return plan
      const approved = { ...plan, approval: { actorId: actor.id, at: new Date().toISOString() } }
      this.store.set(planKey(ticketId), approved)
      return approved
    })
  }
  guard(ticketId: string, tool: string, args?: unknown): string | undefined {
    const ticket = this.store.tickets.get(ticketId)
    if (!ticket || ticket.ended) return '任务已结束；不能沿已结束任务的工具权限执行。'
    if (this.get(ticketId)?.approval) return undefined
    if (tool === 'relay_continue') return undefined
    return this.investigationGuard(tool, args)
  }
  investigationGuard(tool: string, args?: unknown): string | undefined {
    if (tool === 'orchestrator_report' && args && typeof args === 'object' && 'state' in args && args.state !== 'ready') return undefined
    if (INVESTIGATION.has(tool)) return undefined
    return '初始方案尚未获得人工批准。仅允许读取、检索、只读查询及同权限分析子 Agent；Shell、脚本、写入、测试、安装和实验须等批准。'
  }
}
