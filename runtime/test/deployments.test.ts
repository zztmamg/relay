import test from 'node:test'
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { join } from 'node:path'
import { tmpdir } from 'node:os'
import type { ToolExecution, ToolExecutionResult } from '@deepseek-ai/dsh-tools'
import { Store } from '../vendor/superagent/src/app/store.ts'
import { Effects } from '../vendor/superagent/src/app/effects.ts'
import { HealthBoard } from '../vendor/superagent/src/infra/health.ts'
import { Engine, type Candidate } from '../vendor/superagent/src/core/index.ts'
import { Planning } from '../src/planning.ts'
import { Deployments, type Deployment } from '../src/deployments.ts'
import { recordToolFact, validateEvidence } from '../src/evidence.ts'
import type { Platform } from '../src/platform.ts'

function harness(store: Store) {
  let pending: Candidate | undefined
  const engine = new Engine({ repo: store, scope: { scope: () => ({ listened: true, observed: false }) },
    policy: () => ({ version: 'v1', paused: false, evalTimeoutMs: 60_000, revalidate: () => true, admitsInferred: () => false,
      gate: () => ({ admissible: true, strength: 'explicit', basis: { via: 'listed' } }) }),
    assessor: { request: value => { pending = value }, release: () => {} },
    executor: { start: () => {}, deliver: () => {}, stop: () => {} },
    outbox: { send: () => {}, status: () => 'pending', withdraw: () => {} } })
  if (!store.tickets.list().length) {
    engine.receive({ id: 'input', source: 'web', threads: [{ source: 'web', id: 'thread' }], actor: { source: 'web', id: 'owner' },
      human: true, at: new Date().toISOString(), text: 'Deploy the registered service', channel: { source: 'web', thread: 'thread', address: {} }, meta: {} })
    engine.evaluateDue()
    assert.ok(pending)
    engine.decide(pending.triggers[0]!.id, { kind: 'accept', evalId: pending.evalId, title: 'Deploy', scope: 'web service', reason: 'explicit request', acknowledgement: 'Accepted' })
  }
  return { engine, ticket: store.tickets.list()[0]! }
}

test('deployment evidence requires current bound node facts; completion rechecks the node', async () => {
  const directory = mkdtempSync(join(tmpdir(), 'relay-delivery-evidence-'))
  const store = new Store(join(directory, 'state.sqlite'))
  try {
    const { engine, ticket } = harness(store)
    const planning = new Planning(store)
    planning.propose(ticket.id, { goal: 'Deploy', scope: 'web', acceptance: ['Service and schema verified'], steps: ['Publish'], completionTarget: 'healthy service',
      deliveryTargets: [{ resourceId: 'web', kind: 'deployment' }, { resourceId: 'web', kind: 'migration' }] })
    const plan = planning.approve(ticket.id, 1, { id: 'owner', role: 'owner' })
    const good: Deployment = { id: 'release', status: 'succeeded', manifest: { id: 'release', project_id: 'alpha', ticket_id: ticket.id, resource_id: 'web', node_id: 'remote', plan_version: 1, migration_to: 3 },
      receipt: { id: 'release', resource_id: 'web', state: 'succeeded', phase: 'health', current_release: 'release', migration_dirty: false, migration_version: 3,
        service: { active: true, health: 'healthy', observed_at: new Date().toISOString() } } }
    const fact = (id: string, value: unknown, name = 'relay_deployment_read') => recordToolFact(store, ticket.id, plan,
      { agent: { id: 'worker' }, callId: id, name, arguments: { id: 'release' } } as unknown as ToolExecution,
      { value, isError: false } as ToolExecutionResult)
    const evidence = (callId: string) => [{ criterion: 0, callIds: [callId], explanation: 'Actual result' }]
    fact('file', { content: 'healthy' }, 'read')
    assert.throws(() => validateEvidence(store, ticket.id, plan, evidence('file')), /实际节点结果/)
    const invalid: Record<string, (d: Deployment) => void> = {
      wrongVersion: d => { d.manifest.plan_version = 2 }, dirty: d => { d.receipt!.migration_dirty = true },
      otherRelease: d => { d.receipt!.current_release = 'other' }, otherReceipt: d => { d.receipt!.id = 'other' },
      otherResource: d => { d.receipt!.resource_id = 'other' }, unknown: d => { d.status = 'unknown' },
    }
    for (const [name, modify] of Object.entries(invalid)) {
      const value = structuredClone(good); modify(value)
      fact(name, { deployment: value })
      assert.throws(() => validateEvidence(store, ticket.id, plan, evidence(name)))
    }
    fact('node', { deployment: good })
    const verified = validateEvidence(store, ticket.id, plan, evidence('node'))
    assert.equal(verified.deliveries.length, 2)
    let actual = good
    let reads = 0
    const platform = { request: async (_path: string, _signal: AbortSignal, body?: unknown) => { assert.equal(body, undefined); reads++; return actual } } as unknown as Platform
    const effects = new Effects(store, new HealthBoard())
    const deployments = new Deployments(platform, 'alpha', store, effects, engine, planning)
    await deployments.verifyCompletion(ticket.id, plan, verified.deliveries, AbortSignal.timeout(1000))
    assert.equal(reads, 1, 'one read verifies both targets for the same candidate')
    actual = { ...good, status: 'unknown' }
    await assert.rejects(deployments.verifyCompletion(ticket.id, plan, verified.deliveries, AbortSignal.timeout(1000)), /当前状态/)
    actual = good
    planning.propose(ticket.id, { ...plan, goal: 'Changed goal' })
    await assert.rejects(deployments.verifyCompletion(ticket.id, plan, verified.deliveries, AbortSignal.timeout(1000)), /已变化/)
    await effects.drain()
  } finally { store.close(); rmSync(directory, { recursive: true, force: true }) }
})

test('original Effects persists approval observation and uses Engine.note without replaying actions', async () => {
  const directory = mkdtempSync(join(tmpdir(), 'relay-deployment-effects-'))
  const path = join(directory, 'state.sqlite')
  let store = new Store(path), clock = Date.now()
  let effects = new Effects(store, new HealthBoard(), () => clock)
  try {
    let { engine, ticket } = harness(store)
    const value: Deployment = { id: 'release', status: 'awaiting_approval', manifest: { id: 'release', project_id: 'alpha', ticket_id: ticket.id, resource_id: 'web', node_id: 'remote', plan_version: 1 } }
    let calls = 0
    const platform = { request: async (_path: string, _signal?: AbortSignal, body?: unknown) => {
      assert.equal(body, undefined, 'observer must never post a resource action'); calls++
      return { resources: [], deployments: [value] }
    } } as unknown as Platform
    let deployments = new Deployments(platform, 'alpha', store, effects, engine, new Planning(store))
    deployments.watch(ticket.id, value.id); effects.start(); await effects.idle()
    const count = store.tickets.get(ticket.id)!.inputs.length
    clock += 2100; await effects.idle()
    assert.equal(store.tickets.get(ticket.id)!.inputs.length, count, 'unchanged receipt does not duplicate input')
    await effects.drain(); store.close()
    store = new Store(path); ({ engine, ticket } = harness(store))
    effects = new Effects(store, new HealthBoard(), () => clock)
    deployments = new Deployments(platform, 'alpha', store, effects, engine, new Planning(store))
    value.status = 'approved'; value.approval = { id: 'approval', decision: 'approve', expires_at: new Date(clock + 60_000).toISOString() }
    clock += 2100; effects.start(); await effects.idle()
    assert.equal(store.tickets.get(ticket.id)!.inputs.length, count + 1)
    assert.equal(store.tickets.get(ticket.id)!.inputs.at(-1)!.kind, 'note')
    assert.ok(effects.pending('relay_deployment'))
    value.status = 'succeeded'; clock += 2100; await effects.idle()
    assert.equal(effects.pending('relay_deployment'), false)
    assert.equal(calls, 4)
  } finally { await effects.drain(); store.close(); rmSync(directory, { recursive: true, force: true }) }
})
