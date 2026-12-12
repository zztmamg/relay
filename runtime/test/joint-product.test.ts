import test from 'node:test'
import assert from 'node:assert/strict'
import { mkdtemp, readFile, writeFile, copyFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { request } from 'node:http'
import { build } from 'esbuild'
import { HarnessClient } from '@deepseek-ai/dsh-sdk-client'

const root = fileURLToPath(new URL('../', import.meta.url))
test('one WSS request delegates two projects and a separately approved joint verification task', { timeout: 180000 }, async () => {
  const directory = await mkdtemp(join(tmpdir(), 'relay-joint-'))
  const socket = `/tmp/relay-joint-${process.pid}.sock`, trace = join(directory, 'requests.jsonl')
  const fixture = join(root, `lib/joint-fixture-${process.pid}.js`), plugin = join(root, `lib/joint-runtime-${process.pid}.js`)
  await copyFile(join(root, 'lib/plugin.js'), plugin)
  await build({ entryPoints: [join(root, 'test/joint-fixture.ts')], outfile: fixture, bundle: true, packages: 'external', platform: 'node', format: 'esm' })
  const patch = join(directory, 'joint.patch.yml')
  await writeFile(patch, JSON.stringify([{ id: 'agent-default-model', config: { provider: 'joint-fixture', model: 'router' } }, { insert: [
    { id: 'joint-fixture', name: fixture, config: { trace } },
    { id: 'relay-runtime', name: plugin, config: { stateDir: join(directory, 'state'), socketPath: socket, nodes: [] } },
  ] }]))
  const { NODE_TEST_CONTEXT: _test, ...env } = process.env
  const options = { profile: 'sdk', dshHome: join(directory, 'dsh'), processCwd: directory, env, initializeTimeoutMs: 30000,
    patches: [join(root, 'profile.patch.yml'), join(root, 'node_modules/@deepseek-ai/dsh-web-app/presets/standard.patch.yml'), join(root, 'lib/presets.patch.yml'), patch] }
  let client = new HarnessClient(options)
  const api = (method: string, path: string, data?: unknown): Promise<any> => new Promise((resolve, reject) => {
    const req = request({ socketPath: socket, method, path: '/v1' + path, signal: AbortSignal.timeout(20000),
      headers: { 'content-type': 'application/json', 'x-relay-actor': 'owner', 'x-relay-role': 'owner' } }, response => {
      let body = ''
      response.setEncoding('utf8').on('data', chunk => { body += chunk }).on('end', () => {
        if (response.statusCode! >= 400) { reject(new Error(body)); return }
        try { resolve(JSON.parse(body)) } catch (error) { reject(error) }
      })
    })
    req.on('error', reject); req.end(data === undefined ? undefined : JSON.stringify(data))
  })
  const until = async (read: () => Promise<any>, matches: (value: any) => boolean) => {
    let value: any
    for (let i = 0; i < 400; i++) {
      value = await read(); if (matches(value)) return value
      await new Promise(resolve => setTimeout(resolve, 100))
    }
    throw new Error('Joint timeout: ' + JSON.stringify(value))
  }
  const tasks = async () => (await Promise.all(['alpha', 'beta'].map(async project =>
    (await api('GET', `/projects/${project}/tasks`)).tasks.map((task: any) => ({ ...task, project }))))).flat()
  const approve = (task: any) => api('POST', `/projects/${task.project}/tasks/${task.id}/approval`, {
    version: task.plan.version, decision: 'approve', actorId: 'owner', approvalId: 'approve-' + task.id,
  })
  try {
    await client.initialize({ cwd: directory, provider: 'joint-fixture', model: 'router' })
    for (const id of ['alpha', 'beta']) await api('PUT', '/projects/' + id, { id, name: id, ownerId: 'owner', members: [], nodeId: 'local', directory: join(directory, id),
      routerModel: { provider: 'joint-fixture', model: 'router' }, workerModel: { provider: 'joint-fixture', model: 'worker' } })
    const input = { id: 'joint-request', text: `JOINT_REQUEST ${directory}`, source: 'web' }
    await api('POST', '/wss/inputs', input)
    await api('POST', '/wss/inputs', input)
    const planned = await until(tasks, value => value.length === 3 && value.every((task: any) => task.plan)
      && value.find((task: any) => task.title === 'Joint alpha')?.report?.state === 'blocked')
    assert.ok(planned.every((task: any) => !task.plan.approval))
    for (const part of ['alpha', 'beta']) await assert.rejects(readFile(join(directory, part + '.json')))
    for (const task of planned.filter((task: any) => task.title !== 'Joint verify')) await approve(task)
    const separate = await until(tasks, value => value.filter((task: any) => task.ended?.outcome === 'completed').length === 2)
    const verification = separate.find((task: any) => task.title === 'Joint verify')
    assert.equal(verification.ended, undefined)
    const before = await api('GET', '/wss')
    assert.ok(!JSON.stringify(before.events).includes('真实契约联合检查通过'))
    await approve(verification)
    const done = await until(tasks, value => value.every((task: any) => task.ended?.outcome === 'completed'))
    const transcript = await api('GET', `/projects/alpha/sessions/${verification.sessionId}`)
    assert.ok(transcript.events.some((event: any) => event.type === 'tool/result' && event.data.callId === 'execute' && !event.data.isError && JSON.stringify(event).includes('JOINT_MATCH alpha-v1 beta-v1')))
    // Native notice injection records facts without waking an idle WSS.
    // A real human summary request starts the read/summary turn.
    await until(() => api('GET', '/wss'), value => value.projectFacts.filter((fact: any) => fact.ended?.outcome === 'completed').length === 3)
    await api('POST', '/wss/inputs', { id: 'joint-summary', text: '请核对并汇总刚才联合任务的实际结果。', source: 'web' })
    const wss = await until(() => api('GET', '/wss'), value => JSON.stringify(value.events).includes('真实契约联合检查通过') && value.events.at(-1)?.type === 'turn/end')
    assert.equal(wss.projectFacts.length, 3)
    for (const task of done) assert.ok(wss.events.some((event: any) => event.type === 'tool/call' && event.data.callId === 'read-' + task.id))
    await client.close()
    const requests = await readFile(trace, 'utf8')
    client = new HarnessClient(options)
    await client.initialize({ cwd: directory, provider: 'joint-fixture', model: 'router' })
    assert.deepEqual((await tasks()).map((task: any) => task.id).sort(), done.map((task: any) => task.id).sort())
    await api('GET', '/wss')
    assert.equal(await readFile(trace, 'utf8'), requests)
    process.stdout.write(`Joint task evidence: ${directory}\n`)
  } finally { await client.close() }
})
