import test from 'node:test'
import assert from 'node:assert/strict'
import type { Context } from '@deepseek-ai/cordis'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { Wss } from '../src/wss.ts'

test('new Chat work rechecks shared-node project access without invalidating accepted inputs or private reads', async () => {
  const directory = await mkdtemp(join(tmpdir(), 'relay-chat-admission-'))
  let permitted = true, sharedOwner = 'other-owner', state = 'active', accessReads = 0
  const ctx = {
    on: () => () => {}, agents: { get: () => undefined },
    sessionController: { inspect: async () => ({ events: [], meta: {} }) },
  } as unknown as Context
  const chat = new Wss(ctx, { id: 'member', role: 'member' }, directory, () => [],
    async () => { accessReads++; return new Set(permitted ? ['project'] : []) },
    { chat: true, defaultProjectId: 'project', nodeId: 'shared-node',
      nodeShare: () => ({ ownerId: sharedOwner, state }) })
  try {
    const original = { id: 'accepted', text: 'original work', source: 'web' as const }
    const receipt = await chat.receive(original)
    permitted = false
    const before = accessReads
    await assert.rejects(async () => chat.receive({ ...original, id: 'revoked' }),
      (error: any) => error.code === 'chat_node_access_revoked')
    assert.ok(accessReads > before, 'new input must fetch current access')
    assert.deepEqual(await chat.inputReceipts(['revoked']), [{ id: 'revoked', state: 'unknown' }])
    assert.deepEqual(await chat.receive(original), receipt, 'an accepted input keeps its original identity after revocation')
    assert.deepEqual(await chat.inputReceipts(['accepted']), [{ id: 'accepted', state: 'queued' }], 'private receipt inspection remains readable')
    sharedOwner = 'member'
    await chat.receive({ ...original, id: 'own-node' })
    sharedOwner = 'other-owner'; permitted = true; state = 'draining'
    await assert.rejects(async () => chat.receive({ ...original, id: 'draining' }),
      (error: any) => error.code === 'node_share_withdrawing')
  } finally { await chat.stop(); await rm(directory, { recursive: true, force: true }) }
})
