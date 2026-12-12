import test from 'node:test'
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { join } from 'node:path'
import { Store } from '../vendor/superagent/src/app/store.ts'
import { Engine } from '../vendor/superagent/src/core/index.ts'
import { record } from '../vendor/superagent/src/kv.ts'
import { ProjectRuntime } from '../src/project.ts'

test('human stop actor shares the original transaction and survives retries, rollback and restart', () => {
  const dir = mkdtempSync('/tmp/relay-stop-actor-'), path = join(dir, 'state.sqlite')
  let store = new Store(path)
  const engine = new Engine({ repo: store, scope: { scope: () => ({ listened: true, observed: false }) },
    policy: () => ({ version: 'explicit', paused: false, evalTimeoutMs: 60_000, revalidate: () => true, admitsInferred: () => false,
      gate: () => ({ admissible: true, strength: 'explicit', basis: { via: 'listed' } }) }),
    assessor: { request: () => {}, release: () => {} }, executor: { start: () => {}, deliver: () => {}, stop: () => {} },
    outbox: { send: () => {}, status: () => 'sent', withdraw: () => {} } })
  const project = { store, engine, assertOpen() {} } as unknown as ProjectRuntime
  const stop = (id: string, actor = 'owner') => ProjectRuntime.prototype.stopTicket.call(project, id, { id: actor, role: 'member' })
  const create = (id: string) => {
    engine.receive({ id, source: 'relay', threads: [{ source: 'relay', id }], actor: { source: 'relay', id: 'owner' }, human: true,
      at: new Date().toISOString(), text: 'Explicit work', meta: {} })
    engine.evaluateDue(); engine.decide(id, { kind: 'accept', title: id, scope: 'agreed work', reason: 'explicit' })
    return store.tickets.list().find(ticket => ticket.origin.triggerId === id)!
  }
  const fact = (id: string) => record<{ actorId?: string; endedAt?: string; state: string }>(`relay:execution-stop:${id}`)
  try {
    const pending = create('pending')
    assert.throws(() => store.atomic(() => { stop(pending.id); throw new Error('rollback fixture') }), /rollback fixture/)
    assert.equal(store.tickets.get(pending.id)!.ended, undefined)
    assert.equal(store.get(fact(pending.id)), undefined)
    const stopped = stop(pending.id)
    assert.equal(store.get(fact(pending.id))!.actorId, 'owner')
    assert.equal(store.get(fact(pending.id))!.endedAt, stopped.ended!.at)
    assert.equal(store.get(fact(pending.id))!.state, 'stopping', 'active assignments still require native stop confirmation')
    stop(pending.id, 'different-member')
    assert.equal(store.get(fact(pending.id))!.actorId, 'owner')

    for (const previous of [undefined, 'unknown'] as const) {
      const idle = create('idle-' + (previous ?? 'new'))
      for (const assignment of idle.assignments) assignment.state = 'ended'
      store.tickets.save(idle)
      if (previous) store.set(fact(idle.id), { state: previous })
      stop(idle.id)
      assert.equal(store.get(fact(idle.id))!.state, previous ?? 'stopped', 'no assignment may not erase an earlier unconfirmed stop')
    }
    const legacy = create('legacy')
    engine.stopTicket(legacy.id, 'Historical human stop')
    stop(legacy.id, 'later-reader')
    assert.equal(store.get(fact(legacy.id)), undefined, 'do not invent a historical stopping person')

    store.close(); store = new Store(path)
    assert.equal(store.get(fact(pending.id))!.actorId, 'owner')
    assert.equal(store.get(fact(pending.id))!.endedAt, store.tickets.get(pending.id)!.ended!.at)
  } finally { store.close(); rmSync(dir, { recursive: true, force: true }) }
})
