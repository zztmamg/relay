import assert from 'node:assert/strict'
import { test } from 'node:test'
import { SessionPersistenceNotFoundError } from '@deepseek-ai/dsh-session-persistence'
import type { SessionId } from '@deepseek-ai/dsh-session'
import type { Context } from '@deepseek-ai/cordis'
import { projectSessionPage } from '../src/session-history.ts'
import { Nodes, NodeSchema } from '../src/nodes.ts'

test('Router log publication race is reconciled once, without hiding missing logs or replaying work', async () => {
  const id = 'relay-router-project' as SessionId
  const missing = new SessionPersistenceNotFoundError(id)
  let opens = 0, flushes = 0, fail: Error | undefined = missing, live = true
  const ctx = {
    agents: { get: () => live ? { status: 'idle' } : undefined },
    sessionPersistence: {
      flush: async () => { if (++flushes === 1) fail = undefined },
      open: async () => {
        opens++
        if (fail) throw fail
        return { read: async (offset: number) => {
          assert.equal(offset, 6)
          return { events: [] }
        }, [Symbol.asyncDispose]: async () => {} }
      },
    },
  }
  const read = (router = String(id)) => projectSessionPage(ctx as unknown as Context, router, id, 5, 100)
  assert.equal((await read()).nextAfter, 5)
  assert.deepEqual([opens, flushes], [2, 1])
  fail = missing
  await assert.rejects(read(), missing)
  assert.deepEqual([opens, flushes], [4, 2])
  fail = new Error('unrelated disk failure')
  await assert.rejects(read(), fail)
  fail = missing
  await assert.rejects(read('different-router'), missing)
  live = false
  await assert.rejects(read(), missing)
  assert.deepEqual([opens, flushes], [7, 2])
})

test('node readiness is a local registration check and rejects stale aliases or changed users', () => {
  const nodes = new Nodes({} as Context, [NodeSchema.parse({ id: 'demo', ssh: {
    host: 'demo', workspace: '/work', helper: '/helper', helperHash: '0'.repeat(64), launch: { kind: 'executable' },
  } })])
  assert.equal(nodes.registered('demo', 'root@demo'), false, 'configuration alone cannot prove registration')
  nodes['nodeDisposers'].set('demo', [])
  assert.equal(nodes.registered('demo', 'root@demo'), true)
  assert.equal(nodes.registered('demo', 'old-alias'), false)
  assert.equal(nodes.registered('demo', 'member@demo'), false)
  assert.equal(nodes.registered('uninstalled', 'demo'), false)
})
