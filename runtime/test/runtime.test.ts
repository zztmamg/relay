import test from 'node:test'
import assert from 'node:assert/strict'
import { mkdtemp, mkdir, writeFile, readFile, access, copyFile, symlink } from 'node:fs/promises'
import { basename, join } from 'node:path'
import { tmpdir } from 'node:os'
import { execFile } from 'node:child_process'
import { promisify } from 'node:util'
import { request } from 'node:http'
import { fileURLToPath } from 'node:url'
import { build } from 'esbuild'
import { HarnessClient } from '@deepseek-ai/dsh-sdk-client'
import { verifyRouting } from './routing-scenario.ts'
import { Store } from '../vendor/superagent/src/app/store.ts'
import { record } from '../vendor/superagent/src/kv.ts'
import { DatabaseSync } from 'node:sqlite'

const root = fileURLToPath(new URL('../', import.meta.url))
const run = promisify(execFile)
const { NODE_TEST_CONTEXT: _testContext, ...runtimeEnv } = process.env
const quote = (value: string) => "'" + value.replaceAll("'", "'\\''") + "'"
type Reply = { status: number; body: any }
function http(socketPath: string, method: string, path: string, data?: unknown, actor = 'owner'): Promise<Reply> {
  return new Promise((resolve, reject) => {
    const req = request({ socketPath, path, method, headers: { 'x-relay-actor': actor, 'x-relay-role': actor === 'owner' ? 'owner' : 'member', 'content-type': 'application/json' } }, res => {
      let text = ''
      res.setEncoding('utf8').on('data', value => { text += value }).on('end', () => {
        try { resolve({ status: res.statusCode!, body: JSON.parse(text) }) } catch (error) { reject(error) }
      })
    })
    req.setTimeout(20_000, () => req.destroy(new Error('Bridge request timed out')))
    req.on('error', reject)
    req.end(data === undefined ? undefined : JSON.stringify(data))
  })
}
async function eventually<T>(read: () => Promise<T>, accept: (value: T) => boolean): Promise<T> {
  const deadline = Date.now() + (process.env.RELAY_DSH_TEST_SSH ? 600_000 : 30_000)
  let value: T
  do { value = await read(); if (accept(value)) return value; await new Promise(resolve => setTimeout(resolve, 100)) } while (Date.now() < deadline)
  throw new Error(`Timed out: ${JSON.stringify(value)}`)
}

async function verifyBlockedRevision(socket: string, directory: string) {
  const base = '/v1/projects/revision'
  assert.equal((await http(socket, 'PUT', base, {
    id: 'revision', name: 'Revision', directory: join(directory, 'revision'), nodeId: 'local', ownerId: 'owner', members: [],
    routerModel: { provider: 'relay-test', model: 'router-test' }, workerModel: { provider: 'relay-test', model: 'worker-test' },
  })).status, 200)
  assert.equal((await http(socket, 'POST', base + '/inputs', {
    id: 'revise', threadId: 'revision-thread', text: 'BLOCKED_REVISION 等待审核，拒绝后在原任务修订。', explicit: true,
  })).status, 202)
  const tasks = async () => (await http(socket, 'GET', base + '/tasks')).body.tasks
  const [ticket] = await eventually(tasks, rows => rows?.[0]?.plan?.version === 1 && rows[0].report?.state === 'blocked')
  const artifact = join(ticket.execution.directory, 'approved.txt')
  const events = async (): Promise<any[]> => (await http(socket, 'GET', base + '/sessions/' + ticket.sessionId + '?limit=200')).body.events
  const waiting = (version: number) => eventually(events, rows => rows.at(-1)?.type === 'turn/end' &&
    rows.some(event => event.type === 'tool/result' && event.data.callId === 'wait-' + version && !event.data.isError))
  const decide = (version: number, decision: string, approvalId: string) =>
    http(socket, 'POST', base + '/tasks/' + ticket.id + '/approval', { version, decision, approvalId, actorId: 'owner' })

  await waiting(1)
  await assert.rejects(access(artifact), { code: 'ENOENT' })
  const rejected = await decide(1, 'reject', 'reject-first')
  assert.equal(rejected.status, 200)
  assert.equal(rejected.body.reused, false)
  const revised = await waiting(2)
  const [second] = await tasks()
  assert.equal(second.id, ticket.id)
  assert.equal(second.plan.version, 2)
  assert.equal(second.plan.approval, undefined)
  assert.equal(second.report.state, 'blocked')
  assert.equal(revised.filter(event => event.type === 'user/message' && JSON.stringify(event.data).includes('人工拒绝了方案版本 1')).length, 1)
  assert.equal((await decide(1, 'reject', 'reject-first')).status, 409)
  assert.equal((await decide(1, 'approve', 'stale')).status, 409)
  assert.deepEqual(await events(), revised, 'stale decisions must not wake the revised plan')
  await assert.rejects(access(artifact), { code: 'ENOENT' })

  const approvals = await Promise.all([decide(2, 'approve', 'approve-second'), decide(2, 'approve', 'approve-second')])
  assert.deepEqual(approvals.map(result => result.status), [200, 200])
  assert.deepEqual(approvals.map(result => result.body.reused).sort(), [false, true])
  const completed = await eventually(tasks, rows => rows?.[0]?.ended?.outcome === 'completed')
  assert.equal(completed.length, 1)
  assert.equal(completed[0].sessionId, ticket.sessionId)
  assert.equal(completed[0].completion.planVersion, 2)
  const history = await events()
  assert.equal(history.filter(event => event.type === 'user/message' && JSON.stringify(event.data).includes('Relay 平台已记录人工批准')).length, 1)
  assert.equal(history.filter(event => event.type === 'tool/call' && event.data.name === 'bash').length, 1)
  assert.equal(await readFile(artifact, 'utf8'), 'approved\n')
}

test('full DSH profile: approval, evidence, completion, continuation, stop and persistence', { timeout: 3_600_000 }, async t => {
  const directory = await mkdtemp(join(tmpdir(), 'relay-dsh-'))
  const host = process.env.RELAY_DSH_TEST_SSH
  const remoteRoot = process.env.RELAY_DSH_TEST_REMOTE_ROOT
  if (host && !remoteRoot?.startsWith('/')) throw new Error('An absolute RELAY_DSH_TEST_REMOTE_ROOT is required for SSH validation')
  const ssh = (command: string) => run('ssh', ['-o', 'BatchMode=yes', '-o', 'StrictHostKeyChecking=yes', '-o', 'ConnectTimeout=10', host!, command], { timeout: 30_000 })
  const workspace = host ? join(remoteRoot!, 'workspace', basename(directory)) : directory
  const nodes = []
  if (host) {
    const helper = join(remoteRoot!, 'helper/node_modules/@deepseek-ai/dsh-ssh/lib/helper.js')
    // Required SSH protocol handshake digest, not a file-transfer checksum.
    const helperHash = (await ssh(`sha256sum -- ${quote(helper)}`)).stdout.split(' ')[0]!.trim()
    await ssh(`mkdir -p -- ${quote(workspace)}`)
    nodes.push({ id: 'test-remote', ssh: { host, workspace, helper, helperHash, launch: { kind: 'node-script', node: '/opt/relay/runtime/node/bin/node' } } })
  } else {
    // An unreachable node's optional MCP must not prevent initial startup or
    // cold restoration of unrelated local projects and personal conversations.
    nodes.push({ id: 'offline', ssh: { host: 'offline-node.invalid', workspace: '/unavailable', helper: '/unavailable/helper.js',
      helperHash: '0'.repeat(64), launch: { kind: 'node-script', node: '/unavailable/node' } },
      mcp: [{ serverName: 'offline', command: '/unavailable/server', args: [] }] })
  }
  let testEnv = runtimeEnv
  if (!host) {
    // Keep the SSH helper connection pending until its native 30 s deadline.
    // Two serialized preset registrations used to exceed SDK initialization;
    // this also works on hosts whose system ssh cannot resolve the local UID.
    const bin = join(directory, 'offline-bin')
    await mkdir(bin)
    await writeFile(join(bin, 'ssh'), `#!${process.execPath}\nprocess.on('SIGTERM', () => process.exit(0));\nprocess.stdin.resume();\nsetInterval(() => {}, 1000);\n`, { mode: 0o700 })
    testEnv = { ...runtimeEnv, PATH: bin + ':' + runtimeEnv.PATH }
  }
  const readArtifact = async (path: string) => host ? (await ssh(`cat -- ${quote(path)}`)).stdout : readFile(path, 'utf8')
  const assertAbsent = async (path: string) => {
    if (host) assert.equal((await ssh(`if test -e ${quote(path)}; then printf present; else printf absent; fi`)).stdout, 'absent')
    else await assert.rejects(access(path), { code: 'ENOENT' })
  }
  // macOS Unix socket paths have a small length limit.
  const socket = join('/tmp', `relay-${process.pid}.sock`)
  const controlSocket = join('/tmp', `relay-fixture-${process.pid}.sock`)
  const patch = join(directory, 'relay.patch.yml')
  const requestTrace = join(directory, 'requests.jsonl')
  const fixture = join(root, `lib/test-provider-${process.pid}.js`)
  const runtimePlugin = join(root, `lib/test-runtime-${process.pid}.js`)
  await copyFile(join(root, 'lib/plugin.js'), runtimePlugin)
  await build({ entryPoints: [join(root, 'test/fixture-provider.ts')], outfile: fixture, bundle: true, packages: 'external', platform: 'node', format: 'esm' })
  await writeFile(patch, JSON.stringify([{ id: 'agent-default-model', config: { provider: 'relay-test', model: 'router-test' } }, { insert: [
    { id: 'relay-test-provider', name: fixture, config: { trace: process.env.RELAY_DSH_TRACE_SSH, requestTrace, controlSocket } },
    { id: 'relay-runtime', name: runtimePlugin, config: { stateDir: join(directory, 'state'), socketPath: socket, nodes } },
  ] }]))
  const options = { disposeEofGraceMs:30000,disposeGraceMs:10000, profile: 'sdk', dshHome: join(directory, 'dsh'), processCwd: directory, env: testEnv,
    patches: [join(root, 'profile.patch.yml'), join(root, 'node_modules/@deepseek-ai/dsh-web-app/presets/standard.patch.yml'),
      join(root, 'lib/presets.patch.yml'), patch], initializeTimeoutMs: 60_000 }
  let client = new HarnessClient(options)
  try {
    await client.initialize({ cwd: directory, provider: 'relay-test', model: 'router-test' })
    await eventually(async()=>{try{return await http(socket,'GET','/v1/health')}catch{return {status:0,body:{}}}},result=>result.status===200)
    await eventually(async () => {
      try { return await http(socket, 'GET', '/v1/health') }
      catch { return { status: 0, body: {} } }
    }, result => result.status === 200)
    for (const id of ['alpha', 'beta']) {
      const result = await http(socket, 'PUT', `/v1/projects/${id}`, { id, name: id, directory: join(workspace, id), nodeId: host ? 'test-remote' : 'local', ownerId: 'owner', members: ['member'],
        routerModel: { provider: 'relay-test', model: 'router-test' }, workerModel: { provider: 'relay-test', model: 'worker-test' } })
      assert.equal(result.status, 200, JSON.stringify(result.body))
    }
    assert.equal((await http(socket, 'GET', '/v1/projects/alpha/tasks', undefined, 'outsider')).status, 404)
    if (!host) {
      await t.test('blocked rejection revises the same task, stale decisions do nothing, duplicate approval executes once',
        () => verifyBlockedRevision(socket, directory))
      assert.equal((await http(socket, 'POST', '/v1/wss/inputs', { id: 'identity-colon', source: 'im', text: 'IM namespace identity' }, 'dingtalk:member')).status, 202)
      const privateSession = await eventually(() => http(socket, 'GET', '/v1/wss', undefined, 'dingtalk:member'), value => value.body.events?.some((event: any) => event.type === 'assistant/message'))
      const message = privateSession.body.events.find((event: any) => event.type === 'user/message' && JSON.stringify(event).includes('IM namespace identity'))
      const archive = await http(socket, 'GET', `/v1/wss/archive-source/${message.seq}`, undefined, 'dingtalk:member')
      assert.equal(archive.body.text, 'IM namespace identity')
      assert.equal(archive.body.sessionId, 'relay-wss-dingtalk:member')
      assert.equal((await http(socket, 'GET', `/v1/wss/archive-source/${message.seq}`, undefined, 'another-person')).status, 404)
    }
    assert.equal((await http(socket, 'POST', '/v1/projects/alpha/inputs', { id: 'silent', threadId: 'one', text: '环境消息', explicit: false })).status, 400)
    const input = { id: 'input-1', threadId: 'one', text: '检查规划限制并提出方案', explicit: true }
    assert.equal((await http(socket, 'POST', '/v1/projects/alpha/inputs', input)).status, 202)
    assert.equal((await http(socket, 'POST', '/v1/projects/alpha/inputs', input)).status, 202)
    const tasks = await eventually(() => http(socket, 'GET', '/v1/projects/alpha/tasks'), result => result.body.tasks?.[0]?.plan)
    assert.equal(tasks.body.tasks.length, 1)
    const ticket = tasks.body.tasks[0]
    assert.equal(ticket.plan.version, 1)
    assert.equal(ticket.plan.approval, undefined)
    await assertAbsent(join(ticket.execution.directory, 'denied.txt'))
    if (host) await assert.rejects(access(ticket.execution.directory), 'Remote task directories must not be created on the control host')
    const session = `worker-${ticket.id}`
    const inspection = await http(socket, 'GET', `/v1/projects/alpha/sessions/${session}`)
    assert.equal(inspection.status, 200, JSON.stringify(inspection.body))
    assert.ok(inspection.body.events.some((event: any) => event.type === 'tool/result'))
    assert.ok(inspection.body.events.some((event: any) => event.type === 'tool/result' && event.data.callId === 'call-denied' &&
      event.data.isError && JSON.stringify(event.data.content).includes('初始方案尚未获得人工批准')))
    assert.ok(inspection.body.events.every((event: any) => !['request/header', 'assistant/stream'].includes(event.type)))
    const child = inspection.body.events.find((event: any) => event.type === 'subagent/catalog')
    assert.ok(child, 'upstream spawn created a child: ' + JSON.stringify(inspection.body.events.filter((event: any) => event.type === 'tool/result')))
    const childHistory = await eventually(() => http(socket, 'GET', `/v1/projects/alpha/sessions/${child.data.childId}`), result =>
      result.body.events?.some((event: any) => event.type === 'tool/result' && event.data.callId === 'call-child-action'))
    assert.ok(childHistory.body.events.some((event: any) => event.type === 'tool/result' && event.data.callId === 'call-child-action' && event.data.isError))
    const children = await eventually(() => http(socket, 'GET', `/v1/projects/alpha/sessions/${session}`), result =>
      result.body.children?.some((item: any) => item.id === child.data.childId && item.activity === 'turn_completed'))
    assert.equal(children.body.children.find((item: any) => item.id === child.data.childId).mode, 'continuable')
    await assertAbsent(join(ticket.execution.directory, 'child-denied.txt'))
    assert.equal((await http(socket, 'GET', `/v1/projects/beta/sessions/${child.data.childId}`)).status, 404)
    assert.equal((await http(socket, 'GET', `/v1/projects/beta/sessions/${session}`)).status, 404)
    assert.equal((await http(socket, 'GET', '/v1/projects/beta/tasks')).body.tasks.length, 0)
    const config = (await http(socket, 'GET', '/v1/projects/alpha')).body.project
    assert.equal(config.workerModel.model, 'worker-test')
    assert.equal((await http(socket, 'PUT', '/v1/projects/alpha', { ...config, routerModel: null })).status, 200)
    assert.equal((await http(socket, 'PUT', '/v1/projects/alpha', { ...config, workerModel: { provider: 'missing-provider', model: 'invalid' } })).status, 400)
    const firstPage = await http(socket, 'GET', `/v1/projects/alpha/sessions/${session}?limit=3`)
    assert.equal(firstPage.body.events.length, 3)
    assert.equal(firstPage.body.hasMore, true)
    const secondPage = await http(socket, 'GET', `/v1/projects/alpha/sessions/${session}?after=${firstPage.body.nextAfter}&limit=3`)
    assert.ok(secondPage.body.events.every((event: any) => event.seq > firstPage.body.nextAfter))
    assert.equal((await http(socket, 'GET', `/v1/projects/beta/sessions/${session}/events/${firstPage.body.events[0].seq}`)).status, 404)
    await client.close()
    client = new HarnessClient(options)
    await client.initialize({ cwd: directory, provider: 'relay-test', model: 'router-test' })
    await eventually(async()=>{try{return await http(socket,'GET','/v1/health')}catch{return {status:0,body:{}}}},result=>result.status===200)
    assert.equal((await http(socket, 'GET', '/v1/projects/alpha')).body.project.routerModel, null)
    const restored = await http(socket, 'GET', '/v1/projects/alpha/tasks')
    assert.equal(restored.body.tasks[0].id, ticket.id)
    assert.equal(restored.body.tasks[0].plan.version, 1)
    assert.equal(restored.body.tasks[0].plan.approval, undefined)
    const history = await http(socket, 'GET', `/v1/projects/alpha/sessions/${session}`)
    assert.equal(history.status, 200)
    assert.ok(history.body.events.length >= inspection.body.events.length)
    const approvalPath = `/v1/projects/alpha/tasks/${ticket.id}/approval`
    const decide = (version: number, decision: string, approvalId: string) => http(socket, 'POST', approvalPath, { version, decision, approvalId, actorId: 'owner' })
    assert.equal((await decide(0, 'approve', 'invalid')).status, 400)
    assert.equal((await decide(1, 'reject', 'reject-one')).status, 200)
    const revised = await eventually(() => http(socket, 'GET', '/v1/projects/alpha/tasks'), r => r.body.tasks[0]?.plan.version === 2)
    assert.equal(revised.body.tasks[0].plan.approval, undefined)
    await assertAbsent(join(ticket.execution.directory, 'result.txt'))
    assert.equal((await decide(1, 'approve', 'stale')).status, 409)
    assert.equal((await decide(2, 'approve', 'approve-two')).status, 200)
    assert.equal((await decide(2, 'approve', 'approve-two')).body.reused, true)
    assert.equal((await decide(2, 'reject', 'approve-two')).status, 409)
    const asked = await eventually(() => http(socket, 'GET', '/v1/projects/alpha/tasks'), r => r.body.tasks[0]?.questions.length > 0)
    assert.equal(asked.body.tasks[0].ended, undefined)
    await eventually(async () => { try { return await readArtifact(join(ticket.execution.directory, 'child-result.txt')) } catch { return '' } }, text => text === 'child verified\n')
    const questionPath = `/v1/projects/alpha/tasks/${ticket.id}/questions/${asked.body.tasks[0].questions[0].id}`
    assert.equal((await http(socket, 'POST', questionPath, { text: '保持 result.txt 命名。' })).status, 200)
    assert.equal((await http(socket, 'POST', questionPath, { text: '保持 result.txt 命名。' })).body.reused, true)
    assert.equal((await http(socket, 'POST', questionPath, { text: '改为其他命名。' }, 'member')).status, 409)
    const completed = await eventually(() => http(socket, 'GET', '/v1/projects/alpha/tasks'), r => r.body.tasks[0]?.ended?.outcome === 'completed')
    assert.equal(await readArtifact(join(ticket.execution.directory, 'result.txt')), 'verified\n')
    assert.equal(await readArtifact(join(ticket.execution.directory, 'child-result.txt')), 'child verified\n')
    assert.equal(completed.body.tasks[0].completion.planVersion, 2)
    const replied = await eventually(() => http(socket, 'GET', '/v1/projects/alpha/tasks'), value => value.body.tasks[0].replies?.some((reply: any) => reply.text.includes('任务已完成')))
    assert.ok(replied.body.tasks[0].replies.some((reply: any) => reply.kind === 'acknowledgement'))
    const files = `/v1/projects/alpha/tasks/${ticket.id}/files`
    const listing = await http(socket, 'GET', files)
    assert.equal(listing.status, 200, JSON.stringify(listing.body))
    assert.equal(listing.body.nodeId, host ? 'test-remote' : 'local')
    assert.ok(listing.body.entries.some((entry: any) => entry.path === 'result.txt'))
    const preview = await http(socket, 'GET', `${files}?path=result.txt`)
    assert.equal(preview.body.text, 'verified\n')
    const download = await http(socket, 'GET', `${files}?path=result.txt&download=true&version=${encodeURIComponent(preview.body.version)}`)
    assert.equal(Buffer.from(download.body.bytes, 'base64').toString(), 'verified\n')
    assert.equal((await http(socket, 'GET', `${files}?path=../outside`)).status, 400)
    assert.equal((await http(socket, 'GET', `${files}?path=result.txt&version=obsolete`)).status, 409)
    assert.equal((await http(socket, 'GET', files.replace('/alpha/', '/beta/'))).status, 404)
    if (!host) {
      const binary = Buffer.alloc(1_100_000, 7)
      await writeFile(join(ticket.execution.directory, 'large.bin'), binary)
      await symlink(directory, join(ticket.execution.directory, 'outside'))
      assert.equal((await http(socket, 'GET', `${files}?path=outside`)).status, 403)
      const large = await http(socket, 'GET', `${files}?path=large.bin`)
      assert.equal(large.body.preview, 'too_large')
      const chunks: Buffer[] = []
      let offset: number | null = 0
      do {
        const page = await http(socket, 'GET', `${files}?path=large.bin&download=true&offset=${offset}&version=${encodeURIComponent(large.body.version)}`)
        assert.equal(page.status, 200)
        chunks.push(Buffer.from(page.body.bytes, 'base64'))
        offset = page.body.nextOffset
      } while (offset !== null)
      assert.deepEqual(Buffer.concat(chunks), binary)
      await writeFile(join(ticket.execution.directory, 'binary.bin'), Buffer.from([0, 255, 17]))
      assert.equal((await http(socket, 'GET', `${files}?path=binary.bin`)).body.preview, 'binary')
    }
    assert.deepEqual(completed.body.tasks[0].completion.evidence[0].callIds, ['call-execute'])
    const after = await http(socket, 'GET', `/v1/projects/alpha/sessions/${session}`)
    for (const id of ['call-fake-ready']) {
      assert.ok(after.body.events.some((event: any) => event.type === 'tool/result' && event.data.callId === id && event.data.isError), id)
    }
    assert.ok(after.body.events.some((event: any) => event.type === 'tool/result' && event.data.callId === 'call-failure' && !event.data.isError), 'DSH nonzero exits are not infrastructure errors')
    const assignments = completed.body.tasks[0].assignments.length
    const followup = { id: 'followup-1', threadId: 'one', text: 'CONTINUE_FIX：原问题还在，请继续修', explicit: true }
    assert.equal((await http(socket, 'POST', '/v1/projects/alpha/inputs', followup)).status, 202)
    assert.equal((await http(socket, 'POST', '/v1/projects/alpha/inputs', followup)).status, 202)
    const continued = await eventually(() => http(socket, 'GET', '/v1/projects/alpha/tasks'), r => r.body.tasks[0]?.assignments.length === assignments + 1 && r.body.tasks[0]?.ended)
    assert.equal(continued.body.tasks.length, 1)
    assert.equal(continued.body.tasks[0].id, ticket.id)
    assert.equal(await readArtifact(join(ticket.execution.directory, 'result.txt')), 'verified\ncontinued\n')

    assert.equal((await http(socket, 'POST', '/v1/projects/beta/inputs', input)).status, 202)
    const stopping = await eventually(() => http(socket, 'GET', '/v1/projects/beta/tasks'), r => r.body.tasks[0]?.plan)
    const stoppedId = stopping.body.tasks[0].id
    assert.equal((await http(socket, 'POST', `/v1/projects/beta/tasks/${stoppedId}/stop`, {})).body.task.ended.by, 'human')
    const stopReceipt = (await http(socket, 'GET', '/v1/projects/beta/tasks')).body.tasks.find((task: any) => task.id === stoppedId)
    assert.equal(stopReceipt.executionStop.actorId, 'owner')
    assert.equal(stopReceipt.executionStop.endedAt, stopReceipt.ended.at)
    assert.equal((await http(socket, 'POST', `/v1/projects/beta/tasks/${stoppedId}/stop`, {}, 'member')).status, 200)
    assert.equal((await http(socket, 'GET', '/v1/projects/beta/tasks')).body.tasks.find((task: any) => task.id === stoppedId).executionStop.actorId, 'owner')
    assert.equal((await http(socket, 'POST', `/v1/projects/beta/tasks/${stoppedId}/approval`, { version: 1, decision: 'approve', approvalId: 'too-late', actorId: 'owner' })).status, 409)
    assert.equal((await http(socket, 'POST', '/v1/projects/beta/inputs', { ...input, id: 'new-after-stop', text: '重新接单处理原问题' })).status, 202)
    const newTask = await eventually(() => http(socket, 'GET', '/v1/projects/beta/tasks'), r => r.body.tasks.length === 2 && r.body.tasks.some((t: any) => t.id !== stoppedId && t.plan))
    assert.equal(newTask.body.tasks.find((t: any) => t.id === stoppedId).ended.by, 'human')
    assert.equal(newTask.body.tasks.find((t: any) => t.id !== stoppedId).plan.approval, undefined)
    if (!host) {
      const source = join(directory, 'code-source')
      await mkdir(source)
      await writeFile(join(source, 'sum.mjs'), 'export const sum = (a, b) => a - b;\n')
      await writeFile(join(source, 'sum.test.mjs'), "import test from 'node:test'; import assert from 'node:assert/strict'; import {sum} from './sum.mjs'; test('sums signed numbers', () => { assert.equal(sum(2, 3), 5); assert.equal(sum(-2, 3), 1); });\n")
      await run('git', ['init', '-q', source])
      await run('git', ['-C', source, 'add', '.'])
      await run('git', ['-C', source, '-c', 'user.name=Relay fixture', '-c', 'user.email=fixture@localhost', 'commit', '-qm', 'fixture'])
      await assert.rejects(run(process.execPath, ['--test', 'sum.test.mjs'], { cwd: source, env: runtimeEnv }), 'the original bug must actually fail')
      assert.equal((await http(socket, 'PUT', '/v1/projects/code', { ...config, id: 'code', name: 'code', directory: join(directory, 'code-tasks'), sourceDirectory: source })).status, 200)
      assert.equal((await http(socket, 'POST', '/v1/projects/code/inputs', { id: 'code-input', threadId: 'code-thread', text: `CODE_TASK ${source}`, explicit: true })).status, 202)
      const planned = await eventually(() => http(socket, 'GET', '/v1/projects/code/tasks'), r => r.body.tasks?.[0]?.plan)
      const code = planned.body.tasks[0]
      const codeBase = (await run('git', ['-C', source, 'rev-parse', 'HEAD'])).stdout.trim()
      assert.equal(code.plan.codeBase.commit, codeBase)
      await assertAbsent(join(code.execution.directory, 'worktree'))
      assert.equal((await http(socket, 'POST', `/v1/projects/code/tasks/${code.id}/approval`, { version: 1, decision: 'approve', approvalId: 'code-approved', actorId: 'owner' })).status, 200)
      const codeCompleted = await eventually(() => http(socket, 'GET', '/v1/projects/code/tasks'), r => r.body.tasks?.[0]?.ended?.outcome === 'completed')
      assert.deepEqual(codeCompleted.body.tasks[0].completion.code, { planVersion: 1, baseCommit: codeBase, candidateCommit: codeBase, dirty: true }, 'completion must preserve real uncommitted state, not label the fix as the base commit')
      assert.equal(await readFile(join(source, 'sum.mjs'), 'utf8'), 'export const sum = (a, b) => a - b;\n')
      await run(process.execPath, ['--test', 'sum.test.mjs'], { cwd: join(code.execution.directory, 'worktree'), env: runtimeEnv })
      const codePath = `/v1/projects/code/tasks/${code.id}/code`
      assert.equal((await http(socket, 'GET', codePath)).status, 409, 'the parent task folder must not select an ancestor repository')
      assert.equal((await http(socket, 'GET', `${codePath}?path=../code-source`)).status, 400)
      const codeMeta = await http(socket, 'GET', `${codePath}?path=worktree`)
      assert.equal(codeMeta.status, 200, JSON.stringify(codeMeta.body))
      assert.equal(codeMeta.body.baseCommit, codeBase)
      assert.equal(codeMeta.body.candidateCommit, codeBase)
      assert.ok(codeMeta.body.directory.endsWith('/worktree'))
      assert.equal((await http(socket, 'GET', codePath.replace('/projects/code/', '/projects/beta/'))).status, 404)

      assert.equal((await http(socket, 'POST', '/v1/projects/code/inputs', { id: 'long-input', threadId: 'long-thread', text: 'LONG_TASK', explicit: true })).status, 202)
      const longTask = (await eventually(() => http(socket, 'GET', '/v1/projects/code/tasks'), r => r.body.tasks.some((t: any) => t.id !== code.id && t.plan))).body.tasks.find((t: any) => t.id !== code.id)
      assert.equal((await http(socket, 'POST', `/v1/projects/code/tasks/${longTask.id}/approval`, { version: 1, decision: 'approve', approvalId: 'long-approved', actorId: 'owner' })).status, 200)
      await eventually(async () => { try { return await readFile(join(longTask.execution.directory, 'started.txt'), 'utf8') } catch { return '' } }, text => text === 'started')
      assert.equal((await http(socket, 'POST', '/v1/projects/code/inputs', { id: 'long-followup', threadId: 'long-thread', ticketId: longTask.id, text: 'INPUT_DURING_JOB', explicit: true })).status, 202)
      await eventually(async () => { try { return await readFile(join(longTask.execution.directory, 'received.txt'), 'utf8') } catch { return '' } }, text => text === 'received')
      await assertAbsent(join(longTask.execution.directory, 'finished.txt'))
      assert.equal((await http(socket, 'POST', `/v1/projects/code/tasks/${longTask.id}/stop`, {})).status, 200)
      const longStopped = await eventually(() => http(socket, 'GET', '/v1/projects/code/tasks'), r => r.body.tasks.find((t: any) => t.id === longTask.id)?.executionStop?.state === 'stopped')
      assert.equal(longStopped.body.tasks.find((t: any) => t.id === longTask.id).executionStop.actorId, 'owner', 'native stop confirmation retains the initiating person')
      await new Promise(resolve => setTimeout(resolve, 16_000))
      await assertAbsent(join(longTask.execution.directory, 'finished.txt'))

      const privateInput = { id: 'owner-private', text: 'PRIVATE_OWNER_ONLY WSS_DISPATCH', source: 'web' }
      assert.equal((await http(socket, 'POST', '/v1/wss/inputs', privateInput)).status, 202)
      assert.equal((await http(socket, 'POST', '/v1/wss/inputs', privateInput)).status, 202)
      const ownerWss = await eventually(() => http(socket, 'GET', '/v1/wss'), r => r.body.events?.some((event: any) => event.type === 'tool/result' && event.data.callId === 'call-wss-read'))
      assert.equal(ownerWss.body.sessionId, 'relay-wss-owner')
      assert.ok(ownerWss.body.events.some((event: any) => event.data.callId === 'call-wss-fake-quote' && event.type === 'tool/result' && event.data.isError))
      assert.ok(ownerWss.body.events.some((event: any) => event.data.callId === 'call-wss-dispatch' && event.type === 'tool/result' && !event.data.isError))
      const delegated = await eventually(() => http(socket, 'GET', '/v1/projects/alpha/tasks'), r => r.body.tasks.length === 2 && r.body.tasks.some((t: any) => t.id !== ticket.id && t.plan))
      assert.equal(delegated.body.tasks.length, 2)
      assert.ok(!JSON.stringify(delegated.body).includes('PRIVATE_OWNER_ONLY'))
      assert.equal((await http(socket, 'POST', '/v1/wss/inputs', { id: 'member-private', text: 'TRY_PRIVATE', source: 'im' }, 'member')).status, 202)
      const memberWss = await eventually(() => http(socket, 'GET', '/v1/wss', undefined, 'member'), r => r.body.events?.some((event: any) => event.type === 'tool/result' && event.data.callId === 'call-private-authority'))
      assert.equal(memberWss.body.sessionId, 'relay-wss-member')
      assert.ok(!JSON.stringify(memberWss.body).includes('PRIVATE_OWNER_ONLY'))
      for (const id of ['call-private-read', 'call-private-authority']) assert.ok(memberWss.body.events.some((event: any) => event.type === 'tool/result' && event.data.callId === id && event.data.isError))
      assert.equal((await http(socket, 'GET', '/v1/projects/alpha/sessions/relay-wss-owner', undefined, 'member')).status, 404)
      assert.equal((await http(socket, 'GET', '/v1/wss/owner', undefined, 'member')).status, 404)
      await http(socket, 'POST', '/v1/wss/inputs', { id: 'owner-im', text: '同人的 IM 跟进', source: 'im' })
      const crossEntry = await eventually(() => http(socket, 'GET', '/v1/wss'), r => JSON.stringify(r.body).includes('同人的 IM 跟进'))
      assert.equal(crossEntry.body.sessionId, ownerWss.body.sessionId)
      const projected = await eventually(() => http(socket, 'GET', '/v1/wss'), r => JSON.stringify(r.body).includes('project_fact') && JSON.stringify(r.body).includes('planVersion'))
      assert.ok(JSON.stringify(projected.body).includes('planVersion'))
      await client.close()
      client = new HarnessClient(options)
      await client.initialize({ cwd: directory, provider: 'relay-test', model: 'router-test' })
    await eventually(async()=>{try{return await http(socket,'GET','/v1/health')}catch{return {status:0,body:{}}}},result=>result.status===200)
      assert.equal((await http(controlSocket, 'POST', '/active', { sessionId: session })).body.active, false)
      const coldTranscript = await http(socket, 'GET', `/v1/projects/alpha/sessions/${session}`)
      const coldRequests = (await readFile(requestTrace, 'utf8')).trim().split('\n').length
      assert.equal((await http(socket, 'GET', files)).status, 200)
      const coldPreview = await http(socket, 'GET', `${files}?path=result.txt`)
      assert.equal(coldPreview.body.text, await readArtifact(join(ticket.execution.directory, 'result.txt')))
      const coldDownload = await http(socket, 'GET', `${files}?path=result.txt&download=true`)
      assert.equal(Buffer.from(coldDownload.body.bytes, 'base64').toString(), coldPreview.body.text)
      assert.equal((await http(controlSocket, 'POST', '/active', { sessionId: session })).body.active, false, 'file reads must not activate a cold Worker')
      assert.deepEqual((await http(socket, 'GET', `/v1/projects/alpha/sessions/${session}`)).body, coldTranscript.body)
      assert.equal((await readFile(requestTrace, 'utf8')).trim().split('\n').length, coldRequests)
      assert.equal((await http(controlSocket, 'POST', '/active', { sessionId: code.sessionId })).body.active, false)
      assert.deepEqual((await http(socket, 'GET', `${codePath}?path=worktree`)).body, codeMeta.body)
      assert.equal((await http(controlSocket, 'POST', '/active', { sessionId: code.sessionId })).body.active, false, 'code metadata reads must not activate a cold Worker')
      assert.equal((await http(socket, 'POST', '/v1/wss/inputs', privateInput)).status, 202)
      assert.equal((await http(socket, 'POST', '/v1/wss/inputs', { ...privateInput, text: 'changed' })).status, 409)
      const restoredWss = await eventually(() => http(socket, 'GET', '/v1/wss'), r => JSON.stringify(r.body).includes('PRIVATE_OWNER_ONLY'))
      assert.equal(restoredWss.body.sessionId, ownerWss.body.sessionId)
      assert.equal(restoredWss.body.events.filter((event: any) => event.type === 'user/message' && JSON.stringify(event.data).includes('PRIVATE_OWNER_ONLY')).length, 1)
      assert.equal((await http(socket, 'GET', '/v1/projects/alpha/tasks')).body.tasks.length, 2)
      assert.ok(!JSON.stringify((await http(socket, 'GET', '/v1/wss', undefined, 'member')).body).includes('PRIVATE_OWNER_ONLY'))
      assert.equal((await http(socket, 'POST', '/v1/wss/inputs', { id: 'after-restart', text: '恢复后的私人消息', source: 'web' })).status, 202)
      await eventually(() => http(socket, 'GET', '/v1/wss'), r => JSON.stringify(r.body).includes('恢复后的私人消息') && r.body.events.at(-1)?.type === 'turn/end')
      const recall = await verifyRouting((method, path, data, actor) => http(socket, method, path, data, actor), eventually,
        { name: 'Routing', directory: join(directory, 'routing'), nodeId: 'local', ownerId: 'owner', members: ['member'],
          routerModel: { provider: 'relay-test', model: 'router-test' }, workerModel: { provider: 'relay-test', model: 'worker-test' } }, ticket.id)
      const discussionStore = new DatabaseSync(join(directory, 'state', 'projects', 'routing', 'orchestrator.sqlite'), { readOnly: true })
      try {
        await eventually(async () => discussionStore.prepare("SELECT key FROM effect WHERE kind = 'discussion'").all(), rows =>
          !rows.some(row => recall.settledDiscussions.includes(String(row.key))))
      } finally { discussionStore.close() }
      for (const id of [recall.worker, 'relay-router-routing']) {
        const history = async () => {
          const events: any[] = []
          let after = -1
          for (;;) {
            const page = await http(socket, 'GET', `/v1/projects/routing/sessions/${id}?after=${after}`)
            events.push(...page.body.events)
            if (!page.body.hasMore) return events
            after = page.body.nextAfter
          }
        }
        await eventually(history, events => events.at(-1)?.type === 'turn/end')
        const compact = await http(controlSocket, 'POST', '/compact', { sessionId: id })
        assert.equal(compact.status, 200, JSON.stringify(compact.body))
        assert.equal(compact.body.result.kind, 'success', JSON.stringify(compact.body))
        assert.match(compact.body.result.text, /^Compacted /)
        assert.equal((await http(controlSocket, 'POST', '/prompt', { sessionId: id, text: 'RECALL_AFTER_COMPACT ' + recall.resource })).status, 200)
        const events = await eventually(history, value => value.some(event => event.type === 'tool/result' && event.data.callId === 'recall-missing') && value.at(-1)?.type === 'turn/end')
        const pages = events.filter(event => event.type === 'tool/result' && event.data.callId?.startsWith('recall-source-')).map(event => JSON.parse(event.data.content[0].text))
        assert.ok(pages.length > 1)
        assert.equal(pages.at(-1).next_offset, null)
        assert.equal(pages.map(page => page.text).join(''), recall.source)
        assert.equal(events.find(event => event.type === 'tool/result' && event.data.callId === 'recall-missing').data.isError, true)
        const requests = (await readFile(requestTrace, 'utf8')).trim().split('\n').map(line => JSON.parse(line)).filter(value => value.sessionId === id)
        const compactIndex = requests.findLastIndex(value => value.purpose === 'compaction')
        assert.ok(compactIndex > 0)
        const previous = requests[compactIndex - 1], summary = requests[compactIndex], resumed = requests[compactIndex + 1]
        assert.deepEqual(summary.tools, previous.tools, 'compaction preserves the routed tool inventory')
        assert.deepEqual(summary.messages.slice(0, previous.messages.length), previous.messages, 'compaction retains the full routed request prefix')
        assert.ok(!JSON.stringify(resumed.messages).includes('END_OF_ORIGINAL_SOURCE'), 'original text was not retained in the compacted surface')
        assert.ok(JSON.stringify(resumed.messages).includes('<compacted-summary>'))
        assert.deepEqual(resumed.tools, previous.tools, 'recall does not replace the stable tool schema')
        for (let index = compactIndex + 2; index < requests.length; index++) {
          const before = requests[index - 1], after = requests[index]
          assert.deepEqual(after.tools, before.tools)
          assert.deepEqual(after.messages.slice(0, before.messages.length), before.messages, 'paged recall appends to the compacted request prefix')
        }
      }
      const stableRequests = (await readFile(requestTrace, 'utf8')).trim().split('\n').length
      assert.equal((await http(socket, 'GET', files)).status, 200)
      assert.equal((await readFile(requestTrace, 'utf8')).trim().split('\n').length, stableRequests, 'viewing task files must not schedule model work')
    } else {
      await client.close()
      client = new HarnessClient(options)
      await client.initialize({ cwd: directory, provider: 'relay-test', model: 'router-test' })
    await eventually(async()=>{try{return await http(socket,'GET','/v1/health')}catch{return {status:0,body:{}}}},result=>result.status===200)
      assert.equal((await http(controlSocket, 'POST', '/active', { sessionId: session })).body.active, false)
      const coldTranscript = await http(socket, 'GET', `/v1/projects/alpha/sessions/${session}`)
      const coldRequests = (await readFile(requestTrace, 'utf8')).trim().split('\n').length
      assert.equal((await http(socket, 'GET', files)).status, 200)
      const coldPreview = await http(socket, 'GET', `${files}?path=result.txt`)
      assert.equal(coldPreview.body.text, await readArtifact(join(ticket.execution.directory, 'result.txt')))
      const coldDownload = await http(socket, 'GET', `${files}?path=result.txt&download=true`)
      assert.equal(Buffer.from(coldDownload.body.bytes, 'base64').toString(), coldPreview.body.text)
      assert.equal((await http(controlSocket, 'POST', '/active', { sessionId: session })).body.active, false, 'remote file reads must not activate a cold Worker')
      assert.deepEqual((await http(socket, 'GET', `/v1/projects/alpha/sessions/${session}`)).body, coldTranscript.body)
      assert.equal((await readFile(requestTrace, 'utf8')).trim().split('\n').length, coldRequests)
      await assert.rejects(access(ticket.execution.directory), { code: 'ENOENT' })
    }
    if (!host) {
      const deleting = { id: 'deletion', name: 'Deletion', directory: join(directory, 'deletion'), nodeId: 'local', ownerId: 'owner', members: ['member'],
        routerModel: { provider: 'relay-test', model: 'router-test' }, workerModel: { provider: 'relay-test', model: 'worker-test' } }
      assert.equal((await http(socket, 'PUT', '/v1/projects/deletion', deleting)).status, 200)
      assert.equal((await http(socket, 'DELETE', '/v1/projects/deletion', undefined, 'member')).status, 403)
      const input = { id: 'delete-input', threadId: 'delete-thread', text: '检查规划限制并提出方案', explicit: true }
      await http(socket, 'POST', '/v1/projects/deletion/inputs', input)
      const task = (await eventually(() => http(socket, 'GET', '/v1/projects/deletion/tasks'), value => value.body.tasks?.[0]?.plan)).body.tasks[0]
      assert.equal((await http(socket, 'DELETE', '/v1/projects/deletion')).status, 409, 'active assignment must prevent deletion')
      await writeFile(join(task.execution.directory, 'keep.txt'), 'project deletion preserves node files')
      await http(socket, 'POST', `/v1/projects/deletion/tasks/${task.id}/stop`, {})
      await eventually(() => http(socket, 'GET', '/v1/projects/deletion/tasks'), value => value.body.tasks?.[0]?.executionStop?.state === 'stopped')
      const removed = await eventually(() => http(socket, 'DELETE', '/v1/projects/deletion'), value => value.status === 200)
      assert.deepEqual(removed.body, { id: 'deletion', deleted: true, unconfirmedStops: [] })
      assert.equal((await http(socket, 'POST', '/v1/projects/deletion/inputs', input)).status, 409)
      assert.equal((await http(socket, 'PUT', '/v1/projects/deletion', deleting)).status, 409)
      assert.equal(await readFile(join(task.execution.directory, 'keep.txt'), 'utf8'), 'project deletion preserves node files')
      await client.close()
      // Fault injection: shutdown completed but the registry's final receipt
      // transaction was lost. The original project Store and Session remain.
      const registry = new Store(join(directory, 'state', 'registry.sqlite'))
      registry.set(record('relay:project:deletion'), deleting)
      registry.set(record('relay:project-deletion:deletion'), { actorId: 'owner', at: new Date().toISOString(), closed: false })
      registry.close()
      client = new HarnessClient(options)
      await client.initialize({ cwd: directory, provider: 'relay-test', model: 'router-test' })
    await eventually(async()=>{try{return await http(socket,'GET','/v1/health')}catch{return {status:0,body:{}}}},result=>result.status===200)
      assert.equal((await http(socket, 'POST', '/v1/projects/deletion/inputs', input)).status, 409)
      assert.equal((await http(controlSocket, 'POST', '/active', { sessionId: task.sessionId })).body.active, false)
      const reconciledDeletion = await http(socket, 'DELETE', '/v1/projects/deletion')
      assert.equal(reconciledDeletion.status, 200, `lost deletion receipt can be retried after restart: ${JSON.stringify(reconciledDeletion.body)}`)
      assert.equal((await http(socket, 'PUT', '/v1/projects/deletion', deleting)).status, 409)
      assert.equal((await http(socket, 'POST', '/v1/projects/deletion/inputs', input)).status, 409)
      assert.equal((await http(controlSocket, 'POST', '/active', { sessionId: task.sessionId })).body.active, false)
      const survivingProject = await http(socket, 'GET', '/v1/projects/alpha/tasks')
      assert.equal(survivingProject.status, 200, JSON.stringify(survivingProject.body))
      assert.equal(await readFile(join(task.execution.directory, 'keep.txt'), 'utf8'), 'project deletion preserves node files')
    }
  } catch (error) {
    console.error('Failed runtime fixture retained at', directory)
    const tasks = await http(socket, 'GET', '/v1/projects/alpha/tasks').catch(() => undefined)
    for (const task of tasks?.body.tasks ?? []) {
      const session = await http(socket, 'GET', `/v1/projects/alpha/sessions/${task.sessionId}`).catch(() => undefined)
      console.error('Last public fixture events:', JSON.stringify(session?.body.events?.slice(-8)))
    }
    throw error
  } finally {
    await client.close()
  }
})
