import test from 'node:test'
import assert from 'node:assert/strict'
import { mkdtemp, mkdir, writeFile, readFile, copyFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { execFile } from 'node:child_process'
import { promisify } from 'node:util'
import { request } from 'node:http'
import { build } from 'esbuild'
import { HarnessClient } from '@deepseek-ai/dsh-sdk-client'

const root = fileURLToPath(new URL('../', import.meta.url))
const run = promisify(execFile)
const quote = (value: string) => "'" + value.replaceAll("'", "'\\''") + "'"
test('DSH project configuration, plan approval, real worktree, PR target and cold restart', { timeout: 180000 }, async () => {
  const directory = await mkdtemp(join(tmpdir(), 'relay-github-product-'))
  const source = join(directory, 'source')
  await mkdir(source)
  await run('git', ['init', '-b', 'main', source])
  await run('git', ['init', '--bare', join(directory, 'remote.git')])
  await writeFile(join(source, 'README.md'), 'Original\n')
  await run('git', ['add', '.'], { cwd: source })
  await run('git', ['-c', 'user.name=RelayTest', '-c', 'user.email=test@example.invalid', 'commit', '-m', 'Initial'], { cwd: source })
  const cli = join(directory, 'project-gh')
  await writeFile(cli, `#!/bin/sh\nexec ${quote(process.execPath)} ${quote(join(root, 'test/github-cli-fixture.mjs'))} ${quote(directory)} "$@"\n`, { mode: 0o700 })
  const socket = `/tmp/relay-gh-${process.pid}.sock`
  const fixture = join(root, `lib/github-model-${process.pid}.js`)
  const plugin = join(root, `lib/github-runtime-${process.pid}.js`)
  await copyFile(join(root, 'lib/plugin.js'), plugin)
  await build({ entryPoints: [join(root, 'test/fixture-provider.ts')], outfile: fixture, bundle: true, packages: 'external', platform: 'node', format: 'esm' })
  const trace = join(directory, 'model-requests.jsonl')
  const patch = join(directory, 'fixture.patch.yml')
  await writeFile(patch, JSON.stringify([{ id: 'agent-default-model', config: { provider: 'relay-test', model: 'router-test' } }, { insert: [
    { id: 'github-model', name: fixture, config: { requestTrace: trace } },
    { id: 'relay-runtime', name: plugin, config: { stateDir: join(directory, 'state'), socketPath: socket, nodes: [] } },
  ] }]))
  const { NODE_TEST_CONTEXT: _test, ...env } = process.env
  const options = { profile: 'sdk', dshHome: join(directory, 'dsh'), processCwd: directory, env,
    patches: [join(root, 'profile.patch.yml'), join(root, 'node_modules/@deepseek-ai/dsh-web-app/presets/standard.patch.yml'), join(root, 'lib/presets.patch.yml'), patch], initializeTimeoutMs: 30000 }
  let client = new HarnessClient(options)
  const api = (method: string, path: string, body?: unknown): Promise<any> => new Promise((resolve, reject) => {
    const req = request({ socketPath: socket, method, path: `/v1/projects/alpha${path}`, headers: { 'content-type': 'application/json', 'x-relay-actor': 'owner', 'x-relay-role': 'owner' } }, response => {
      let text = ''
      response.setEncoding('utf8').on('data', value => { text += value }).on('end', () => {
        if (response.statusCode! >= 400) { reject(new Error(`HTTP ${response.statusCode}: ${text}`)); return }
        try { resolve(JSON.parse(text)) } catch (error) { reject(error) }
      })
    })
    req.on('error', reject); req.end(body === undefined ? undefined : JSON.stringify(body))
  })
  const wait = async (predicate: (tasks: any[]) => boolean) => {
    let tasks: any[] = []
    for (let i = 0; i < 600; i++) {
      tasks = (await api('GET', '/tasks')).tasks
      if (predicate(tasks)) return tasks
      await new Promise(resolve => setTimeout(resolve, 100))
    }
    throw new Error('Task timeout: ' + JSON.stringify(tasks))
  }
  try {
    await client.initialize({ cwd: directory, provider: 'relay-test', model: 'router-test' })
    const config = { id: 'alpha', name: 'alpha', directory: join(directory, 'tasks'), sourceDirectory: source, nodeId: 'local', ownerId: 'owner', members: [],
      routerModel: { provider: 'relay-test', model: 'router-test' }, workerModel: { provider: 'relay-test', model: 'worker-test' }, github: { repository: 'acme/widgets', cli } }
    await api('PUT', '', config)
    assert.equal((await api('POST', '/github', {})).login, 'agent-bot')
    await api('POST', '/inputs', { id: 'github-one', threadId: 'github-thread', text: `GITHUB_TASK ${source}`, explicit: true })
    let ticket = (await wait(tasks => !!tasks[0]?.plan))[0]
    assert.equal(ticket.plan.approval, undefined)
    await assert.rejects(readFile(join(directory, 'pull.json')))
    const before = await api('GET', `/sessions/${ticket.sessionId}`)
    assert.ok(before.events.some((event: any) => event.type === 'tool/result' && event.data.callId === 'github-denied' && event.data.isError))
    await assert.rejects(api('PUT', '', { ...config, github: null }), /活动任务/)
    await api('POST', `/tasks/${ticket.id}/approval`, { version: 1, decision: 'approve', actorId: 'owner', approvalId: 'github-approval' })
    ticket = (await wait(tasks => !!tasks[0]?.ended))[0]
    assert.equal(ticket.ended.outcome, 'completed')
    assert.equal(ticket.completion.pull.merged, false, 'created target ends with an open PR')
    const actual = JSON.parse(await readFile(join(directory, 'pull.json'), 'utf8'))
    assert.equal(ticket.completion.pull.head, actual.head.sha)
    assert.deepEqual(ticket.completion.code, { planVersion: ticket.plan.version, baseCommit: ticket.plan.codeBase.commit, candidateCommit: actual.head.sha, dirty: false })
    assert.equal(await readFile(join(source, 'README.md'), 'utf8'), 'Original\n')
    await assert.rejects(readFile(join(source, 'result.txt')))
    const transcript = await api('GET', `/sessions/${ticket.sessionId}`)
    const loadedSkill = transcript.events.find((event: any) => event.type === 'tool/result' && event.data.callId === 'github-skill')
    assert.ok(loadedSkill && !loadedSkill.data.isError, 'the Worker loads its configured GitHub skill before plan approval')
    assert.match(JSON.stringify(loadedSkill), /do not call orchestrator_ack for them/)
    assert.doesNotMatch(JSON.stringify(loadedSkill), /orchestrator_eval|lark-cli|acknowledge new human requests/)
    assert.ok(transcript.events.some((event: any) => event.type === 'tool/result' && event.data.callId === 'github-create' && !event.data.isError))
    const requests = (await readFile(join(directory, 'github-requests.jsonl'), 'utf8')).trim().split('\n').map(line => JSON.parse(line))
    assert.equal(requests.filter(row => row.flags.includes('POST')).length, 1)
    await client.close()
    const modelTrace = await readFile(trace, 'utf8')
    const modelRequests = modelTrace.trim().split('\n').map(line => JSON.parse(line))
    for (const role of ['router-test', 'worker-test']) {
      const request = modelRequests.find(row => row.model === role)
      assert.ok(request, `${role} makes an actual DSH request`)
      const system = request.messages.filter((message: any) => message.role === 'system').map((message: any) => typeof message.content === 'string' ? message.content : message.content.filter((block: any) => block.type === 'text').map((block: any) => block.text).join('\n')).join('\n')
      assert.match(system, /File counts, failing tests and layout defects alone are not reasons to stop/)
      if (role === 'router-test') assert.match(system, /Proactive admission is disabled|Proactive\/inferred admission/)
      assert.doesNotMatch(system, /assesses proactive|orchestrator_eval|automated-reviewer budget|Feishu/)
    }
    client = new HarnessClient(options)
    await client.initialize({ cwd: directory, provider: 'relay-test', model: 'router-test' })
    const restored = (await api('GET', '/tasks')).tasks[0]
    assert.equal(restored.id, ticket.id)
    assert.deepEqual(restored.completion, ticket.completion)
    assert.equal(await readFile(trace, 'utf8'), modelTrace, 'read and cold restart do not replay model work')
    const observed = await api('GET', `/tasks/${ticket.id}/github?number=7`)
    assert.equal(observed.pull.head, ticket.completion.pull.head)
    assert.deepEqual((await api('GET', '/tasks')).tasks[0].ended, restored.ended)
    assert.equal(await readFile(trace, 'utf8'), modelTrace, 'PR reconciliation is a read, not an Agent turn')
    assert.equal((await readFile(join(directory, 'github-requests.jsonl'), 'utf8')).trim().split('\n').filter(line => JSON.parse(line).flags.includes('POST')).length, 1)
    process.stdout.write(`GitHub product evidence: ${directory}\n`)
  } finally { await client.close() }
})
