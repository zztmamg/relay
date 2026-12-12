import test from 'node:test'
import assert from 'node:assert/strict'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'
import type { Context } from '@deepseek-ai/cordis'
import { Store } from '../vendor/superagent/src/app/store.ts'
import { Conversations } from '../src/conversations.ts'
import type { Nodes } from '../src/nodes.ts'
import type { Platform } from '../src/platform.ts'

test('native personal and descendant events produce batched wake hints without reading or copying the transcript', async () => {
  const directory = await mkdtemp(join(tmpdir(), 'relay-session-updates-'))
  const store = new Store(join(directory, 'registry.sqlite'))
  const listeners = new Map<string, Set<(...args: any[]) => unknown>>()
  const calls: { path: string; body: any }[] = []
  let reads = 0
  const ctx = {
    on: (name: string, listener: (...args: any[]) => unknown) => {
      if (!listeners.has(name)) listeners.set(name, new Set())
      listeners.get(name)!.add(listener)
      return () => listeners.get(name)!.delete(listener)
    },
    agents: { get: () => undefined },
    sessionController: { inspect: async () => { reads++; return { meta: { parentSession: 'root' } } } },
  } as unknown as Context
  const platform = { request: async (path: string, _signal: AbortSignal, body: any) => { calls.push({ path, body }) } } as unknown as Platform
  const conversations = new Conversations(ctx, store, directory, {} as Nodes, () => [], undefined, undefined, platform)
  try {
    conversations.open({ id: 'chat', sessionId: 'root', kind: 'chat', owner: { id: 'owner', role: 'owner' }, nodeId: 'local', version: 1 })
    const emit = (id: string, parentSession?: string) => {
      for (const listener of listeners.get('session/event') || []) listener({ id, header: { parentSession } },
        { seq: 1, time: 0, type: 'assistant/message', data: { message: { content: [{ type: 'text', text: 'private message must never enter a wake hint' }] } } })
    }
    emit('root'); emit('root'); emit('child', 'root'); emit('grandchild', 'child'); emit('unrelated')
    await delay(300)
    assert.equal(calls.length, 1)
    assert.equal(calls[0]!.path, '/v1/session-updates')
    assert.deepEqual(calls[0]!.body.updates.map((v: any) => v.sessionId).sort(), ['child', 'grandchild', 'root'])
    assert.ok(calls[0]!.body.updates.every((v: any) => v.conversationId === 'chat'))
    assert.ok(!JSON.stringify(calls).includes('private message'))
    assert.equal(reads, 0, 'known live ancestors need no full transcript inspection')
  } finally { await conversations.stop(); store.close(); await rm(directory, { recursive: true, force: true }) }
})
