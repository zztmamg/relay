import test from 'node:test'
import assert from 'node:assert/strict'
import { mkdtemp, writeFile, copyFile, readFile, access } from 'node:fs/promises'
import { join } from 'node:path'
import { tmpdir } from 'node:os'
import { fileURLToPath } from 'node:url'
import { execFile } from 'node:child_process'
import { promisify } from 'node:util'
import { request } from 'node:http'
import { HarnessClient } from '@deepseek-ai/dsh-sdk-client'
import { build } from 'esbuild'

const run = promisify(execFile), root = fileURLToPath(new URL('../', import.meta.url))
const quote = (value: string) => "'" + value.replaceAll("'", "'\\''") + "'"
const definitions = JSON.parse(process.env.RELAY_DSH_CONSUMER_NODES ?? '[]') as { id: string; host: string; root: string }[]
function call(socketPath: string, method: string, path: string, body?: unknown): Promise<any> {
  return new Promise((resolve, reject) => {
    const req = request({ socketPath, method, path, signal: AbortSignal.timeout(30_000),
      headers: { 'x-relay-actor': 'owner', 'x-relay-role': 'owner', 'content-type': 'application/json' } }, response => {
      let text = ''
      response.setEncoding('utf8').on('data', chunk => { text += chunk }).on('end', () => {
        try { assert.ok(response.statusCode! < 400, text); resolve(JSON.parse(text)) } catch (error) { reject(error) }
      })
    }); req.on('error', reject); req.end(body === undefined ? undefined : JSON.stringify(body))
  })
}
async function until(read: () => Promise<any>, label: string) {
  for (const end = Date.now() + 120_000; Date.now() < end;) {
    if (await read()) return
    await new Promise(resolve => setTimeout(resolve, 250))
  }
  throw new Error('Timed out: ' + label)
}

for (const definition of definitions) test(`node disconnect preserves uncertainty without replay: ${definition.id}`, { timeout: 600_000 }, async () => {
  const directory = await mkdtemp(join(tmpdir(), 'relay-disconnect-'))
  const suffix = definition.id + '-' + process.pid
  const socket = `/tmp/relay-disconnect-${suffix}.sock`, control = `/tmp/relay-fault-${suffix}.sock`
  const ssh = (command: string) => run('ssh', ['-o', 'BatchMode=yes', '-o', 'StrictHostKeyChecking=yes', '-o', 'ConnectTimeout=15', definition.host, command], { timeout: 30_000 })
  const workspace = join(definition.root, 'disconnect-' + process.pid)
  const helper = join(definition.root, 'helper/node_modules/@deepseek-ai/dsh-ssh/lib/helper.js')
  // Required official SSH handshake identity; not transfer/archive checking.
  const helperHash = (await ssh(`sha256sum -- ${quote(helper)}`)).stdout.split(' ')[0]!
  await ssh(`mkdir -p -- ${quote(workspace)}`)
  const nodes = [{ id: definition.id, ssh: { host: definition.host, workspace, helper, helperHash,
    launch: { kind: 'node-script', node: '/opt/relay/runtime/node/bin/node' } } }]
  const fixture = join(root, `lib/disconnect-fixture-${suffix}.js`), plugin = join(root, `lib/disconnect-runtime-${suffix}.js`)
  await build({ entryPoints: [join(root, 'test/node-disconnect-fixture.ts')], outfile: fixture, bundle: true, packages: 'external', platform: 'node', format: 'esm' })
  await copyFile(join(root, 'lib/plugin.js'), plugin)
  const patch = join(directory, 'fixture.patch.yml'), trace = join(directory, 'requests.jsonl')
  await writeFile(patch, JSON.stringify([{ id: 'agent-default-model', config: { provider: 'disconnect-test', model: 'router' } }, { insert: [
    { id: 'disconnect-fixture', name: fixture, config: { socket: control, trace } },
    { id: 'relay-runtime', name: plugin, config: { stateDir: join(directory, 'state'), socketPath: socket, nodes } },
  ] }]))
  const { NODE_TEST_CONTEXT: _test, ...env } = process.env
  const options = { profile: 'sdk', dshHome: join(directory, 'dsh'), processCwd: directory, env, initializeTimeoutMs: 120_000, requestTimeoutMs: 120_000,
    patches: [join(root, 'profile.patch.yml'), join(root, 'node_modules/@deepseek-ai/dsh-web-app/presets/standard.patch.yml'), join(root, 'lib/presets.patch.yml'), patch] }
  let client = new HarnessClient(options)
  const start = async () => {
    await client.initialize({ cwd: directory, provider: 'disconnect-test', model: 'router' })
    await until(async () => { try { return (await call(socket, 'GET', '/v1/health')).ready } catch { return false } }, 'runtime ready')
  }
  let task: any
  try {
    await start()
    for (const [id, path, nodeId] of [['remote', workspace, definition.id], ['independent', join(directory, 'independent'), 'local']]) {
      await call(socket, 'PUT', `/v1/projects/${id}`, { id, name: id, directory: path, nodeId, ownerId: 'owner', members: [],
        routerModel: { provider: 'disconnect-test', model: 'router' }, workerModel: { provider: 'disconnect-test', model: 'worker' } })
    }
    await call(socket, 'POST', '/v1/projects/remote/inputs', { id: 'disconnect', threadId: 'remote-thread', text: 'DISCONNECT_LONG', explicit: true })
    await until(async () => { task = (await call(socket, 'GET', '/v1/projects/remote/tasks')).tasks[0]; return task?.plan }, 'remote plan')
    const taskPath = `/v1/projects/remote/tasks/${task.id}`
    const transcriptPath = `/v1/projects/remote/sessions/${task.sessionId}`
    await ssh(`test ! -e ${quote(join(task.execution.directory, 'admitted.txt'))}`)
    await call(socket, 'POST', taskPath + '/approval', { version: task.plan.version, decision: 'approve', actorId: 'owner', approvalId: 'approve' })
    await until(async () => (await ssh(`test -f ${quote(join(task.execution.directory, 'command.pid'))} && cat ${quote(join(task.execution.directory, 'command.pid'))} || true`)).stdout.trim(), 'remote command started')
    assert.equal((await call(control, 'POST', '/disconnect?session=' + task.sessionId)).disconnected, true)
    const failedCommand = (event: any) => event.data.callId === 'disconnect-command' &&
      (event.type === 'tool/result' && event.data.isError || event.type === 'job/settled' && (event.data.status !== 'completed' || !event.data.producerReported))
    await until(async () => (await call(socket, 'GET', transcriptPath)).events.some(failedCommand), 'recorded foreground or background failure')
    const beforeStop = (await call(socket, 'GET', '/v1/projects/remote/tasks')).tasks[0]
    assert.notEqual(beforeStop.ended?.outcome, 'completed')
    await assert.rejects(access(task.execution.directory))
    await call(socket, 'POST', taskPath + '/stop', {})
    let stopped: any
    await until(async () => { stopped = (await call(socket, 'GET', '/v1/projects/remote/tasks')).tasks[0]; return stopped.executionStop?.state !== 'stopping' }, 'stop result')
    assert.equal(stopped.executionStop.state, 'unknown', JSON.stringify(stopped))
    // A different execution world must remain usable despite the failed peer.
    await call(socket, 'POST', '/v1/projects/independent/inputs', { id: 'independent', threadId: 'independent-thread', text: 'INDEPENDENT', explicit: true })
    let other: any
    await until(async () => { other = (await call(socket, 'GET', '/v1/projects/independent/tasks')).tasks[0]; return other?.plan }, 'independent plan')
    await call(socket, 'POST', `/v1/projects/independent/tasks/${other.id}/approval`, { version: other.plan.version, decision: 'approve', actorId: 'owner', approvalId: 'other-approve' })
    await until(async () => { try { return await readFile(join(other.execution.directory, 'independent.txt'), 'utf8') === 'independent' } catch { return false } }, 'independent execution')
    await call(socket, 'POST', `/v1/projects/independent/tasks/${other.id}/stop`, {})
    await until(async () => (await call(socket, 'GET', '/v1/projects/independent/tasks')).tasks[0].executionStop?.state === 'stopped', 'independent stopped')
    // Read the actual node after the original helper's cleanup, not a client flag.
    await until(async () => (await ssh(`if kill -0 "$(cat ${quote(join(task.execution.directory, 'command.pid'))})" 2>/dev/null; then printf running; else printf gone; fi`)).stdout === 'gone', 'node process cleanup')
    await ssh(`test ! -e ${quote(join(task.execution.directory, 'finished.txt'))}`)
    assert.equal((await ssh(`cat ${quote(join(task.execution.directory, 'admitted.txt'))}`)).stdout, 'once\n')
    await client.close()
    const requestCount = (await readFile(trace, 'utf8')).trim().split('\n').length
    client = new HarnessClient(options)
    await start()
    const restored = (await call(socket, 'GET', '/v1/projects/remote/tasks')).tasks[0]
    assert.equal(restored.id, task.id)
    assert.deepEqual(restored.plan.approval, stopped.plan.approval)
    assert.equal(restored.executionStop.state, 'unknown')
    assert.ok((await call(socket, 'GET', transcriptPath)).events.some(failedCommand))
    await new Promise(resolve => setTimeout(resolve, 1000))
    assert.equal((await readFile(trace, 'utf8')).trim().split('\n').length, requestCount)
    assert.equal((await ssh(`cat ${quote(join(task.execution.directory, 'admitted.txt'))}`)).stdout, 'once\n')
    console.log('Verified disconnect, original cleanup, independent execution and cold state:', definition.id, directory)
  } catch (error) {
    console.error('Disconnect evidence retained:', directory, task?.execution?.directory)
    if (task) await writeFile(join(directory, 'public-failure.json'), JSON.stringify(await call(socket, 'GET', `/v1/projects/remote/sessions/${task.sessionId}`).catch(() => ({})))).catch(() => {})
    throw error
  }
  finally { await client.close() }
})
