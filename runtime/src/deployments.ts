import { z } from 'zod'
import type { Engine } from '../vendor/superagent/src/core/engine.ts'
import { Effects, Later } from '../vendor/superagent/src/app/effects.ts'
import type { Store } from '../vendor/superagent/src/app/store.ts'
import { record } from '../vendor/superagent/src/kv.ts'
import { tool, type Tool } from '../vendor/superagent/src/app/tools/tool.ts'
import { RelayError } from './contracts.ts'
import type { Plan, Planning } from './planning.ts'
import type { Platform } from './platform.ts'

declare module '../vendor/superagent/src/app/effects.ts' {
  interface EffectPayloads { relay_deployment: { ticketId: string; deploymentId: string } }
}

const ResourceSchema = z.object({ id: z.string(), project_id: z.string(), node_id: z.string(), name: z.string(), environment: z.string(), revision: z.number(), enabled: z.boolean() }).passthrough()
export const DeploymentSchema = z.object({
  id: z.string(), status: z.string(), error: z.string().optional(),
  manifest: z.object({ id: z.string(), project_id: z.string(), resource_id: z.string(), node_id: z.string(), ticket_id: z.string(), plan_version: z.number(), migration_to: z.number().optional() }).passthrough(),
  approval: z.object({ id: z.string(), decision: z.string(), revoked_at: z.string().optional(), expires_at: z.string() }).passthrough().optional(),
  receipt: z.object({ id: z.string(), resource_id: z.string(), state: z.string(), phase: z.string(), current_release: z.string().optional(), migration_dirty: z.boolean(), migration_version: z.number(),
    service: z.object({ active: z.boolean(), health: z.string(), observed_at: z.string() }).passthrough() }).passthrough().optional(),
  operations: z.array(z.object({ id: z.string(), operation: z.string(), state: z.string() }).passthrough()).optional(),
}).passthrough()
export type Deployment = z.infer<typeof DeploymentSchema>
const ListSchema = z.object({ resources: z.array(ResourceSchema), deployments: z.array(DeploymentSchema) })
const key = (ticket: string, deployment: string) => record<Deployment>(`relay:deployment:${ticket}:${deployment}`)

export function deploymentKinds(value: Deployment, version: number): ('deployment' | 'migration')[] {
  const receipt = value.receipt
  if (value.id !== value.manifest.id || value.manifest.plan_version !== version || !receipt || receipt.id !== value.id || receipt.resource_id !== value.manifest.resource_id || receipt.migration_dirty || ['running', 'unknown', 'failed'].includes(value.status)) return []
  const kinds: ('deployment' | 'migration')[] = []
  if (receipt.state === 'succeeded' && receipt.current_release === value.id && receipt.service.active && receipt.service.health === 'healthy') kinds.push('deployment')
  if ((value.manifest.migration_to ?? 0) > 0 && receipt.migration_version === value.manifest.migration_to && ['migrated', 'switched', 'succeeded'].includes(receipt.state)) kinds.push('migration')
  return kinds
}

// Use the original durable Effects retry/backoff and Engine.note delivery. This
// watches a previously requested resource action; it never starts a new task or
// retries a publish/migration. The Go product remains the resource authority.
export class Deployments {
  constructor(private readonly platform: Platform | undefined, private readonly projectId: string,
    private readonly store: Store, private readonly effects: Effects, private readonly engine: Engine, private readonly planning: Planning) {
    effects.handle('relay_deployment', async ({ ticketId, deploymentId }) => {
      if (!platform) throw new Later('Platform is not connected')
      const ticket = store.tickets.get(ticketId)
      if (!ticket || ticket.ended) return
      const result = await this.list(ticketId)
      const value = result.deployments.find(value => value.id === deploymentId)
      if (!value) throw new Later('Deployment receipt is not available')
      this.checkScope(ticketId, value)
      const previous = store.get(key(ticketId, deploymentId))
      const signature = (value: Deployment | undefined) => JSON.stringify(value && { status: value.status, approval: value.approval, operation: value.operations?.at(-1), error: value.error })
      store.atomic(() => {
        store.set(key(ticketId, deploymentId), value)
        if (signature(value) !== signature(previous)) {
          engine.note(ticketId, `Relay 发布资源状态：${JSON.stringify({ deploymentId, resourceId: value.manifest.resource_id,
            planVersion: value.manifest.plan_version, status: value.status, approval: value.approval?.decision,
            revoked: !!value.approval?.revoked_at, error: value.error })}。用 relay_deployment_read 读取当前候选和实际回执；记录受理不等于发布完成。`)
        }
      })
      if (['succeeded', 'rolled_back', 'rejected'].includes(value.status) || value.approval?.revoked_at) return
      // Wait for the actual resource result or human approval. Nothing is
      // executed by this observer and transient platform outages remain queued.
      throw new Later('Waiting for a resource result or concrete approval')
    }, { limit: () => 4, retry: [2000, 60_000], quiet: true })
  }
  private base(ticketId: string) { return `/v1/deployments/${encodeURIComponent(this.projectId)}/${encodeURIComponent(ticketId)}` }
  private async list(ticketId: string, signal?: AbortSignal) {
    if (!this.platform) throw new RelayError(503, 'platform_unavailable', '平台发布能力未连接。')
    const result = ListSchema.parse(await this.platform.request(this.base(ticketId), signal))
    for (const value of result.deployments) this.checkScope(ticketId, value)
    return result
  }
  private checkScope(ticketId: string, value: Deployment) {
    if (value.manifest.project_id !== this.projectId || value.manifest.ticket_id !== ticketId) throw new RelayError(403, 'deployment_scope', '发布结果不属于此任务。')
  }
  private async read(ticketId: string, id: string, signal: AbortSignal) {
    if (!this.platform) throw new RelayError(503, 'platform_unavailable', '平台发布能力未连接。')
    const value = DeploymentSchema.parse(await this.platform.request(`${this.base(ticketId)}?${new URLSearchParams({ id })}`, signal))
    this.checkScope(ticketId, value)
    if (value.id !== id) throw new RelayError(409, 'deployment_binding', '节点返回了其他候选。')
    this.store.set(key(ticketId, id), value)
    return value
  }
  async verifyCompletion(ticketId: string, plan: Plan, deliveries: { deploymentId: string; resourceId: string; kind: 'deployment' | 'migration' }[], signal: AbortSignal) {
    const current = new Map<string, Deployment>()
    for (const target of deliveries) {
      const value = current.get(target.deploymentId) ?? await this.read(ticketId, target.deploymentId, signal)
      current.set(value.id, value)
      if (value.manifest.resource_id !== target.resourceId || !deploymentKinds(value, plan.version).includes(target.kind)) {
        throw new RelayError(409, 'delivery_evidence_required', '节点当前状态不再满足引用的交付结果，请核对后继续。')
      }
    }
    if (this.planning.get(ticketId)?.version !== plan.version || this.planning.guard(ticketId, 'orchestrator_report', { state: 'ready' })) {
      throw new RelayError(409, 'delivery_scope', '核对期间任务或批准方案已变化，不能沿旧版本完成。')
    }
  }
  watch(ticketId: string, deploymentId: string) { this.effects.enqueue('relay_deployment', `${ticketId}:${deploymentId}`, { ticketId, deploymentId }) }
  tools(ticketId: string): Tool[] {
    if (!this.platform) return []
    return [
      tool({ name: 'relay_deployment_list', description: '读取本项目已登记发布资源及本任务候选，不产生发布、迁移或批准。发布/迁移目标需写入方案 deliveryTargets。', schema: z.object({}).strict(),
        execute: (_args, signal) => this.list(ticketId, signal) }),
      tool({ name: 'relay_deployment_stage', description: '从本任务实际目录固化一个候选并等待具体版本批准；不执行发布或迁移。相同候选 ID 保留原快照。',
        schema: z.object({ id: z.string().regex(/^[A-Za-z0-9_-]{1,128}$/), resourceId: z.string().min(1), pipelineVersion: z.string().min(1), migrationDirectory: z.string().optional(), worktreePath: z.string().optional().describe('代码任务中相对执行目录的实际 Git 工作树，例如 worktree；不能跨出任务目录。') }).strict(),
        execute: async (args, signal) => {
          const plan = this.planning.get(ticketId)
          if (!plan?.approval || !plan.deliveryTargets?.some(target => target.resourceId === args.resourceId)) throw new RelayError(409, 'delivery_scope', '当前获批方案需声明此发布资源及交付终点。')
          const value = DeploymentSchema.parse(await this.platform!.request(this.base(ticketId), signal, { operation: 'stage', id: args.id,
            resource_id: args.resourceId, plan_version: plan.version, pipeline_version: args.pipelineVersion, migration_directory: args.migrationDirectory, worktree_path: args.worktreePath }))
          this.checkScope(ticketId, value)
          this.watch(ticketId, value.id)
          return { deployment: value, accepted: true }
        } }),
      tool({ name: 'relay_deployment_action', description: '请求已批准候选的迁移、切换、健康核对或获准回滚；返回受理和真实状态。unknown 必须先 reconcile，不重复执行未知动作。此工具不能批准候选。',
        schema: z.object({ id: z.string().min(1), operation: z.enum(['migrate', 'switch', 'health', 'rollback', 'reconcile']) }).strict(),
        execute: async (args, signal) => {
          const value = DeploymentSchema.parse(await this.platform!.request(this.base(ticketId), signal, args))
          this.checkScope(ticketId, value)
          this.watch(ticketId, value.id)
          return { deployment: value, accepted: true }
        } }),
      tool({ name: 'relay_deployment_read', description: '读取此候选的具体版本、人工决定与节点事实；只有服务或迁移达到约定终点的实际回执可支持完成报告。',
        schema: z.object({ id: z.string().min(1) }).strict(), execute: async ({ id }, signal) => {
          return { deployment: await this.read(ticketId, id, signal) }
        } }),
    ]
  }
}
