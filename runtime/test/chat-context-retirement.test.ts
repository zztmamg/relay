import test from 'node:test'
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { join } from 'node:path'
import { tmpdir } from 'node:os'
import type { Context } from '@deepseek-ai/cordis'
import { Store } from '../vendor/superagent/src/app/store.ts'
import { record } from '../vendor/superagent/src/kv.ts'
import { Conversations, type ConversationConfig } from '../src/conversations.ts'
import type { Nodes } from '../src/nodes.ts'

test('retired manual switches preserve durable execution state without replaying work', async () => {
  for (const phase of ['preparing', 'applying', undefined] as const) {
    for (const committed of [false, true]) {
      const dir = mkdtempSync(join(tmpdir(), 'relay-chat-retirement-'))
      const store = new Store(join(dir, 'registry.sqlite'))
      const before: ConversationConfig = { id: 'chat', sessionId: 'session', kind: 'chat', owner: { id: 'owner', role: 'owner' }, nodeId: 'local', cwd: '/old', version: 1 }
      const target = { ...before, nodeId: 'remote', cwd: '/new', defaultProjectId: 'new-project', version: 2 }
      let reads = 0
      const ctx = { on: () => () => {}, agents: { get: () => undefined },
        sessionController: { inspect: async () => {
          reads++
          return { meta: { cwd: '/old' }, events: committed ? [
            { type: 'working-directory/change', data: { cwd: '/new' } },
            { type: 'agent-preset/selected', data: { agentPreset: 'relay-standard-remote' } },
          ] : [] }
        } },
      } as unknown as Context
      const nodes = { get: () => ({}) } as unknown as Nodes
      const create = () => new Conversations(ctx, store, dir, nodes, () => [])
      let conversations = create()
      try {
        store.set(record('relay:conversation:chat'), before)
        store.set(record('relay:context:chat:1'), { before, after: target, state: 'pending', phase })
        await conversations.restore()
        const changed = phase !== 'preparing' && committed
        const settled = conversations.config('chat')!
        assert.equal(settled.nodeId, changed ? 'remote' : 'local')
        assert.equal(settled.cwd, changed ? '/new' : '/old')
        assert.equal(settled.defaultProjectId, undefined, 'uncommitted project background is not guessed from the requested target')
        assert.equal(settled.sessionId, before.sessionId)
        assert.equal(settled.version, 2)
        assert.equal(reads, phase === 'preparing' ? 0 : 1)
        assert.equal(conversations.open(before).sessionId, before.sessionId, 'Go can adopt the settled binding after a lost response')
        assert.throws(() => conversations.open({ ...before, cwd: '/unrequested' }), (e: any) => e.code === 'conversation_binding_conflict')
        await conversations.stop()
        conversations = create()
        await conversations.restore()
        assert.deepEqual(conversations.config('chat'), settled, 'retirement is idempotent after restart')
        assert.equal(reads, phase === 'preparing' ? 0 : 1, 'no repeated inspection or environment mutation')
      } finally {
        await conversations.stop()
        store.close()
        rmSync(dir, { recursive: true, force: true })
      }
    }
  }
})

test('an unreadable legacy Session does not erase its recovery evidence', async () => {
  const dir = mkdtempSync(join(tmpdir(), 'relay-chat-retirement-error-'))
  const store = new Store(join(dir, 'registry.sqlite'))
  const before: ConversationConfig = { id: 'chat', sessionId: 'session', kind: 'chat', owner: { id: 'owner', role: 'owner' }, nodeId: 'local', cwd: '/old', version: 1 }
  const logged: string[] = []
  const ctx = { on: () => () => {}, agents: { get: () => undefined }, logger: { error: (...args: unknown[]) => { logged.push(args.map(String).join(' ')) } }, sessionController: { inspect: async () => { throw new Error('unreadable session') } } } as unknown as Context
  const conversations = new Conversations(ctx, store, dir, {} as Nodes, () => [])
  const intent = { before, after: { ...before, cwd: '/new', version: 2 }, state: 'pending' }
  try {
    store.set(record('relay:conversation:chat'), before)
    store.set(record('relay:context:chat:1'), intent)
    // The rest of the runtime starts; this chat keeps its stored settings.
    await conversations.restore()
    assert.ok(logged.some(line => line.includes('unreadable session')))
    assert.deepEqual(conversations.config('chat'), before)
    assert.deepEqual(store.get(record('relay:context:chat:1')), intent)
  } finally {
    await conversations.stop()
    store.close()
    rmSync(dir, { recursive: true, force: true })
  }
})
