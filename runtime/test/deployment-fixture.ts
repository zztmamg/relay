import type { GenerateOptions } from '@deepseek-ai/dsh-llm'

// Deterministic model choices; every action/result still runs through the real
// DSH tool guard, Go product, signed SSH helper and service manager.
type Call = { id: string; name: string; arguments: object }
export function deploymentFixture(options: GenerateOptions): { call?: Call } | undefined {
  const history = JSON.stringify(options.messages)
  if (options.model !== 'worker-test' || !history.includes('RELEASE_TASK')) return undefined
  const has = (id: string) => options.messages.some(message => message.role === 'tool' && message.toolCallId === id)
  const call = (id: string, name: string, args: object): { call: Call } => ({ call: { id, name, arguments: args } })
  const migration = history.includes('RELEASE_MIGRATION')
  const source = history.match(/RELEASE_CODE (\/[A-Za-z0-9_./-]+)/)?.[1]
  const stage = { id: 'release-one', resourceId: 'web', pipelineVersion: 'pipeline-one', ...(migration ? { migrationDirectory: 'migrations' } : {}), ...(source ? { worktreePath: 'worktree' } : {}) }
  if (!has('release-denied')) return call('release-denied', 'relay_deployment_stage', stage)
  if (!has('release-resources')) return call('release-resources', 'relay_deployment_list', {})
  if (!has('release-plan')) return call('release-plan', 'relay_plan', {
    goal: 'Publish the isolated service', scope: 'Only the registered validation resource', acceptance: ['The approved candidate serves the expected content'],
    steps: ['Prepare candidate', 'Wait for concrete candidate approval', 'Switch and verify service'], completionTarget: 'Healthy registered service',
    deliveryTargets: [{ resourceId: 'web', kind: 'deployment' }, ...(migration ? [{ resourceId: 'web', kind: 'migration' }] : [])],
  })
  if (!history.includes('Relay 平台已记录人工批准')) return {}
  const template = history.match(/RELEASE_TASK (\/[A-Za-z0-9_./-]+\.json)/)?.[1]
  if (!has('release-files')) return call('release-files', 'bash', { description: 'Prepare the approved artifact under the development identity', command: (source ? `git -C '${source}' worktree add --detach "$PWD/worktree" HEAD && cd worktree && ` : '') + "test \"$(id -u)\" = 65534 && printf 'relay-release-check product\n' > index.html && test -s index.html" + (template ? ` && cp '${template}' compose.json` : '') + (migration ? " && mkdir migrations && printf 'CREATE TABLE delivered (id integer); INSERT INTO delivered VALUES (1);\n' > migrations/1_create.up.sql" : '') + (source ? " && git add . && git -c user.name=RelayTest -c user.email=test@example.invalid commit -m 'Approved delivery'" : '') })
  if (!has('release-stage')) return call('release-stage', 'relay_deployment_stage', stage)
  // The Go fixture checks switch rejection before it approves the candidate.
  // A model-side attempt here would race that approval and test a different state.
  if (!has('release-false-ready')) return call('release-false-ready', 'orchestrator_report', { state: 'ready', summary: 'File success cannot prove a deployment', evidence: [{ criterion: 0, callIds: ['release-files'], explanation: 'Only the candidate file exists' }] })
  const notes = history.split('Relay 发布资源状态').length - 1
  const readId = `release-read-${notes}`
  if (!has(readId)) return call(readId, 'relay_deployment_read', { id: stage.id })
  const result = options.messages.find(message => message.role === 'tool' && message.toolCallId === readId)
  const block = result?.content.find(block => block.type === 'text')
  let status: string | undefined
  try { status = block?.type === 'text' ? JSON.parse(block.text).deployment?.status : undefined } catch { /* a rejected read remains rejected */ }
  if (migration && status === 'approved' && !has('release-migrate')) return call('release-migrate', 'relay_deployment_action', { id: stage.id, operation: 'migrate' })
  if ((status === 'approved' && !migration || status === 'migrated') && !has('release-switch')) return call('release-switch', 'relay_deployment_action', { id: stage.id, operation: 'switch' })
  if ((status === 'switched' || status === 'succeeded') && !has('release-health')) return call('release-health', 'relay_deployment_action', { id: stage.id, operation: 'health' })
  if (status === 'succeeded' && has('release-health') && !has('release-ready')) return call('release-ready', 'orchestrator_report', {
    state: 'ready', summary: 'Approved candidate is served by the registered service', evidence: [{ criterion: 0, callIds: [readId], explanation: 'Actual node reports the current release and healthy service' }],
  })
  return {}
}
