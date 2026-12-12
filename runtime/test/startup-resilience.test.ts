import test from 'node:test'
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import type { Context } from '@deepseek-ai/cordis'
import { Store } from '../vendor/superagent/src/app/store.ts'
import { record } from '../vendor/superagent/src/kv.ts'
import { Conversations } from '../src/conversations.ts'
import type { Nodes } from '../src/nodes.ts'

// One malformed chat record is skipped and logged; the others still open.
test('an unreadable chat record does not keep the other chats from starting', async () => {
  const dir = mkdtempSync(join(tmpdir(), 'relay-startup-'))
  const store = new Store(join(dir, 'registry.sqlite'))
  const logged: string[] = []
  const ctx = { on: () => () => {}, agents: { get: () => undefined }, logger: { error: (...args: unknown[]) => { logged.push(args.map(String).join(' ')) } } } as unknown as Context
  const conversations = new Conversations(ctx, store, dir, {} as Nodes, () => [])
  try {
    store.set(record('relay:conversation:broken'), { id: 'broken', kind: 'nonsense' })
    store.set(record('relay:conversation:good'), { id: 'good', sessionId: 'session', kind: 'chat', owner: { id: 'owner', role: 'owner' }, nodeId: 'local', cwd: '/w', version: 1 })
    await conversations.restore()
    assert.ok(conversations.values.has('good'), 'the readable chat was opened')
    assert.ok(!conversations.values.has('broken'), 'the malformed chat was not opened')
    assert.ok(logged.some(line => line.includes('relay:conversation:broken')))
  } finally {
    await conversations.stop()
    store.close()
    rmSync(dir, { recursive: true, force: true })
  }
})
