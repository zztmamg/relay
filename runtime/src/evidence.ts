import type { ToolExecution, ToolExecutionResult } from '@deepseek-ai/dsh-tools'
import { z } from 'zod'
import { record } from '../vendor/superagent/src/kv.ts'
import type { Store } from '../vendor/superagent/src/app/store.ts'
import type { Plan } from './planning.ts'
import { RelayError } from './contracts.ts'
import { DeploymentSchema, deploymentKinds } from './deployments.ts'

export const EvidenceSchema = z.array(z.object({
  criterion: z.number().int().min(0).describe('已批准方案 acceptance 中的条目索引，从 0 开始'),
  callIds: z.array(z.string().min(1)).min(1).describe('relay_evidence 返回的实际调用 ID；调查来源或失败复现也可作为依据'),
  explanation: z.string().trim().min(1).describe('这些实际结果如何支持该验收条目，以及适用限制'),
}).strict())

export type ToolFact = {
  sessionId: string; callId: string; name: string; at: string; planVersion?: number;
  success: boolean; exitCode?: number | null; signal?: string | null; kind?: string; cwd?: string;
  delivery?: { deploymentId: string; resourceId: string; nodeId: string; kinds: ('deployment' | 'migration')[] }
}
const prefix = (ticketId: string) => `relay:tool-fact:${ticketId}:`

// Observe the upstream canonical result before it is reduced to model-facing
// text. stdout containing an exit marker cannot forge a process outcome here.
export function recordToolFact(store: Store, ticketId: string, plan: Plan | undefined,
  exec: Readonly<ToolExecution>, result: Readonly<ToolExecutionResult>): void {
  if (!exec.agent) return
  const value = !result.isError && result.value && typeof result.value === 'object' && !Array.isArray(result.value) ? result.value : {}
  const shell = exec.name === 'bash' || exec.name === 'pwsh'
  const sandbox = value.sandbox && typeof value.sandbox === 'object' && !Array.isArray(value.sandbox) ? value.sandbox : {}
  const parsed = exec.name === 'relay_deployment_read' ? DeploymentSchema.safeParse(value.deployment) : undefined
  const deployment = parsed?.success ? parsed.data : undefined
  const kinds = deployment && deployment.manifest.ticket_id === ticketId && plan ? deploymentKinds(deployment, plan.version) : []
  const fact: ToolFact = { sessionId: exec.agent.id, callId: exec.callId, name: exec.name, at: new Date().toISOString(),
    ...(plan?.approval ? { planVersion: plan.version } : {}),
    success: !result.isError && (exec.name !== 'relay_project_tool' || value.status === 'completed' && !value.is_error) &&
      (exec.name !== 'relay_deployment_read' || kinds.length > 0) && (!shell || value.kind === 'foreground' && value.exitCode === 0 &&
      !value.signal && !value.timedOut && !value.aborted && !value.stopped && !sandbox.denied && !sandbox.runnerFailed),
    ...(typeof value.exitCode === 'number' || value.exitCode === null ? { exitCode: value.exitCode } : {}),
    ...(typeof value.signal === 'string' || value.signal === null ? { signal: value.signal } : {}),
    ...(typeof value.kind === 'string' ? { kind: value.kind } : {}),
    ...(typeof value.cwd === 'string' ? { cwd: value.cwd } : {}),
    ...(deployment && kinds.length ? { delivery: { deploymentId: deployment.id, resourceId: deployment.manifest.resource_id, nodeId: deployment.manifest.node_id, kinds } } : {}),
  }
  store.set(record<ToolFact>(`${prefix(ticketId)}${exec.agent.id}:${exec.callId}`), fact)
}

export function toolFacts(store: Store, ticketId: string): ToolFact[] {
  return store.keys(prefix(ticketId)).flatMap(key => store.get(record<ToolFact>(key)) ?? []).sort((a, b) => a.at.localeCompare(b.at))
}

export function validateEvidence(store: Store, ticketId: string, plan: Plan | undefined, raw: unknown) {
  if (!plan?.approval) throw new RelayError(409, 'approval_required', '完成前需要有效的方案批准。')
  const parsed = EvidenceSchema.safeParse(raw ?? [])
  if (!parsed.success) throw new RelayError(409, 'invalid_evidence', '工具引用格式无效；也可在报告中引用实际来源或产物。')
  const evidence = parsed.data
  const facts = toolFacts(store, ticketId)
  if (evidence.some(item => item.criterion >= plan.acceptance.length || item.callIds.some(id => !facts.some(fact => fact.callId === id)))) {
    throw new RelayError(409, 'invalid_evidence', '所引用的验收条目或实际调用不存在。')
  }
  const deliveries: { deploymentId: string; resourceId: string; kind: 'deployment' | 'migration' }[] = []
  for (const target of plan.deliveryTargets ?? []) {
    const fact = facts.findLast(fact => fact.success && fact.planVersion === plan.version && fact.delivery?.resourceId === target.resourceId && fact.delivery.kinds.includes(target.kind))
    if (!fact?.delivery) {
      throw new RelayError(409, 'delivery_evidence_required', `交付目标 ${target.resourceId} 需要当前方案下对应服务或迁移的实际节点结果；文件或 Shell 成功不能替代。`)
    }
    deliveries.push({ ...target, deploymentId: fact.delivery.deploymentId })
  }
  return { planVersion: plan.version, goal: plan.goal, completionTarget: plan.completionTarget,
    acceptance: plan.acceptance, evidence, deliveries, at: new Date().toISOString() }
}
