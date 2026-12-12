import test from 'node:test'
import assert from 'node:assert/strict'
import { mkdtemp, writeFile, readFile, access } from 'node:fs/promises'
import { join } from 'node:path'
import { tmpdir } from 'node:os'
import { fileURLToPath } from 'node:url'
import { request } from 'node:http'
import { build } from 'esbuild'
import { HarnessClient } from '@deepseek-ai/dsh-sdk-client'

test('pause parks automated input, explanation stays read-only, retry/restart cannot resume work', { timeout: 120_000 }, async () => {
  const root = fileURLToPath(new URL('../', import.meta.url)), dir = await mkdtemp(join(tmpdir(), 'relay-pause-'))
  const socket = join('/tmp', `relay-pause-${process.pid}.sock`), fixture = join(root, 'lib', `pause-fixture-${process.pid}.js`)
  await build({ entryPoints: [join(root, 'test/pause-fixture.ts')], outfile: fixture, bundle: true, packages: 'external', platform: 'node', format: 'esm' })
  const patch = join(dir, 'patch.json')
  await writeFile(patch, JSON.stringify([{ id: 'agent-default-model', config: { provider: 'pause-fixture', model: 'pause' } }, { insert: [{ id: 'pause-fixture', name: fixture }, { id: 'relay-runtime', name: join(root, 'lib/plugin.js'), config: { stateDir: join(dir, 'state'), socketPath: socket } }] }]))
  const options = { profile: 'sdk' as const, dshHome: join(dir, 'dsh'), processCwd: dir, patches: [join(root, 'profile.patch.yml'), join(root, 'node_modules/@deepseek-ai/dsh-web-app/presets/standard.patch.yml'), join(root, 'lib/presets.patch.yml'), patch] }
  const api = (method: string, path: string, body?: unknown, actor = 'owner'): Promise<{ status: number; value: any }> => new Promise((resolve, reject) => {
    const req = request({ socketPath: socket, path: '/v1/projects/p' + path, method, headers: { 'x-relay-actor': actor, 'x-relay-role': actor === 'owner' ? 'owner' : 'member', 'content-type': 'application/json' } }, res => {
      let text = ''; res.setEncoding('utf8').on('data', s => text += s).on('end', () => { try { resolve({ status: res.statusCode!, value: JSON.parse(text) }) } catch (e) { reject(e) } })
    }); req.on('error', reject); req.end(body === undefined ? undefined : JSON.stringify(body))
  })
  const until = async (get: () => Promise<any>, predicate: (value: any) => boolean) => {
    let last: any
    for (let i = 0; i < 250; i++) { last = await get(); if (predicate(last)) return last; await new Promise(r => setTimeout(r, 100)) }
    throw new Error('Unsettled: ' + JSON.stringify(last))
  }
  let client = new HarnessClient(options)
  try {
    await client.initialize({ cwd: dir, provider: 'pause-fixture', model: 'pause' })
    assert.equal((await api('PUT', '', { id: 'p', name: 'Pause', directory: join(dir, 'tasks'), nodeId: 'local', ownerId: 'owner', members: ['member'] })).status, 200)
    assert.equal((await api('POST', '/inputs', { id: 'start', threadId: 'thread', text: 'Plan the proof', explicit: true })).status, 202)
    const duringDispatch = { id: 'during-dispatch', targetInputId: 'start', threadId: 'thread', text: 'Retain this extra human context', explicit: true }
    await Promise.all([api('POST','/inputs',duringDispatch),api('POST','/inputs',duringDispatch)])
    const task = (await until(() => api('GET', '/tasks'), r => r.value.tasks?.[0]?.plan)).value.tasks[0]
    const path = '/tasks/' + task.id
    assert.ok(task.primaryTriggerIds.length)
    assert.equal((await api('POST', path + '/pause', {}, 'member')).status, 202)
    await until(() => api('GET', '/tasks'), r => r.value.tasks[0].pause?.state === 'paused')
    assert.equal((await api('POST', path + '/approval', { version: task.plan.version, decision: 'approve', approvalId: 'human-approved', actorId: 'owner' })).status, 200)
    assert.equal((await api('GET', '/tasks')).value.tasks[0].pause.state, 'paused')
    const explain = { id: 'explain', threadId: 'thread', ticketId: task.id, text: 'EXPLAIN_PAUSED', explicit: true }
    assert.equal((await api('POST', '/inputs', explain, 'member')).status, 202)
    const history = await until(() => api('GET', '/sessions/' + task.sessionId), r => JSON.stringify(r.value).includes('EXPLANATION_ONLY') && r.value.events.at(-1)?.type === 'turn/end')
    assert.ok(history.value.events.some((v: any) => v.type === 'tool/result' && v.data.callId === 'forbidden-explanation-write' && v.data.isError))
    await assert.rejects(access(join(task.execution.directory, 'forbidden.txt')), { code: 'ENOENT' })
    await client.close(); client = new HarnessClient(options)
    await client.initialize({ cwd: dir, provider: 'pause-fixture', model: 'pause' })
    assert.equal((await api('GET', '/tasks')).value.tasks[0].pause.state, 'paused')
    assert.equal((await api('POST', '/inputs', explain, 'member')).status, 202)
    assert.equal((await api('GET', '/tasks')).value.tasks[0].pause.state, 'paused')
    assert.equal((await api('POST', '/inputs', { ...explain, id: 'continue', text: 'CONTINUE_PAUSED' }, 'member')).status, 202)
    await until(() => api('GET', '/sessions/' + task.sessionId), r => JSON.stringify(r.value).includes('CONTINUED_WORK') && r.value.events.at(-1)?.type === 'turn/end')
    assert.equal(await readFile(join(task.execution.directory, 'proof.txt'), 'utf8'), 'continued')
    assert.equal((await api('GET', '/tasks')).value.tasks[0].pause, undefined)
    const receipt = await until(() => api('GET','/inputs?id=during-dispatch'),r=>['delivered','processed'].includes(r.value.receipts?.[0]?.state))
    assert.equal(receipt.value.receipts[0].ticketId,task.id)
    const finalHistory = (await api('GET','/sessions/'+task.sessionId+'?limit=200')).value
    assert.equal(finalHistory.events.filter((event:any)=>event.type==='user/message'&&JSON.stringify(event.data).includes('Retain this extra human context')).length,1,'concurrent retries and restart deliver the discussion once')
  } finally { await client.close() }
})
