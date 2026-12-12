import test from 'node:test'
import assert from 'node:assert/strict'
import { mkdtemp, writeFile, copyFile, access } from 'node:fs/promises'
import { join } from 'node:path'
import { tmpdir } from 'node:os'
import { fileURLToPath } from 'node:url'
import { execFile } from 'node:child_process'
import { promisify } from 'node:util'
import { request } from 'node:http'
import { HarnessClient } from '@deepseek-ai/dsh-sdk-client'
import { build } from 'esbuild'
import { nodeSSHHost } from '../src/nodes.ts'

const run = promisify(execFile), root = fileURLToPath(new URL('../', import.meta.url))
const quote = (value: string) => "'" + value.replaceAll("'", "'\\''") + "'"
const configured = process.env.RELAY_DSH_CONSUMER_NODES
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
async function until(read: () => Promise<any>, check: (value: any) => boolean) {
  let last
  for (const end = Date.now() + 600_000; Date.now() < end;) {
    last = await read(); if (check(last)) return last
    const ended = last.events?.at(-1)
    if (ended?.type === 'turn/end' && ended.data.reason === 'error') throw new Error(`Node consumer turn failed: ${last.sessionId}: ${ended.data.error}`)
    await new Promise(resolve => setTimeout(resolve, 500))
  }
  throw new Error(`Node consumer timeout: ${JSON.stringify(last)}`)
}

test('configured node consumers use original remote PTC, skills, MCP and LSP', { skip: !configured, timeout: 1_800_000 }, async () => {
  const definitions = JSON.parse(configured!) as { id: string; host: string; root: string }[]
  const directory = await mkdtemp(join(tmpdir(), 'relay-consumers-')), socket = `/tmp/relay-consumers-${process.pid}.sock`
  const ssh = (host: string, command: string) => run('ssh', ['-o', 'BatchMode=yes', '-o', 'StrictHostKeyChecking=yes', '-o', 'ConnectTimeout=15', nodeSSHHost(host), command], { timeout: 60_000 })
  const nodes = []
  for (const definition of definitions) {
    const workspace = join(definition.root, 'consumers-' + process.pid)
    const helper = join(definition.root, 'helper/node_modules/@deepseek-ai/dsh-ssh/lib/helper.js')
    // Official SSH handshake identity, not file transfer verification.
    const helperHash = (await ssh(definition.host, `sha256sum -- ${quote(helper)}`)).stdout.split(' ')[0]!
    const skillRoot = join(workspace, '.agents/skills/node-proof')
    await ssh(definition.host, `mkdir -p -- ${quote(skillRoot)}`)
    const skill = `---\nname: node-proof\ndescription: Node consumer verification skill.\n---\nNode marker: ${definition.id}. Run proof.mjs only after plan approval.\n`
    const script = "import {writeFile} from 'node:fs/promises'; import {hostname} from 'node:os'; await writeFile(process.argv[2] ?? 'skill-location.json',JSON.stringify({host:hostname(),cwd:process.cwd(),uid:process.getuid()}));\n"
    await ssh(definition.host, `printf %s ${quote(skill)} > ${quote(join(skillRoot, 'SKILL.md'))}`)
    await ssh(definition.host, `printf %s ${quote(script)} > ${quote(join(skillRoot, 'proof.mjs'))}`)
    await ssh(definition.host, `printf %s ${quote(definition.id)} > ${quote(join(workspace, 'node-marker.txt'))}`)
    await ssh(definition.host, `chmod 700 -- ${quote(workspace)}`)
    nodes.push({ id: definition.id, skillDirectories: [join(workspace, '.agents/skills')], ssh: { host: definition.host, workspace, helper, helperHash,
      launch: { kind: 'node-script', node: '/opt/relay/runtime/node/bin/node' } },
      mcp: [{ serverName: 'nodefs', command: '/opt/relay/runtime/node/bin/node',
        args: [join(definition.root, 'helper/node_modules/@modelcontextprotocol/server-filesystem/dist/index.js'), workspace] }],
      lsp: { servers: { typescript: { command: '/opt/relay/runtime/node/bin/node',
        args: [join(definition.root, 'helper/node_modules/typescript-language-server/lib/cli.mjs'), '--stdio'],
        extensionToLanguage: { '.ts': 'typescript' },
        initializationOptions: { tsserver: { path: join(definition.root, 'helper/node_modules/typescript/lib/tsserver.js') } },
      } } },
      ptc: { executable: '/opt/relay/runtime/node/bin/node', bootstrapPath: join(definition.root, 'helper/node_modules/@deepseek-ai/dsh-ptc-runtime-node/lib/process.js') } })
  }
  const fixture = join(root, `lib/node-consumer-fixture-${process.pid}.js`), plugin = join(root, `lib/node-consumer-runtime-${process.pid}.js`)
  await build({ entryPoints: [join(root, 'test/node-consumers-fixture.ts')], outfile: fixture, bundle: true, packages: 'external', platform: 'node', format: 'esm' })
  await copyFile(join(root, 'lib/plugin.js'), plugin)
  const patch = join(directory, 'fixture.patch.yml')
  await writeFile(patch, JSON.stringify([{ id: 'agent-default-model', config: { provider: 'node-consumers', model: 'worker' } }, { insert: [
    { id: 'node-consumer-model', name: fixture, config: { trace: join(directory, 'ssh-trace.jsonl') } }, { id: 'relay-runtime', name: plugin, config: { stateDir: join(directory, 'state'), socketPath: socket, nodes } },
  ] }]))
  const { NODE_TEST_CONTEXT: _test, ...env } = process.env
  const client = new HarnessClient({ profile: 'sdk', dshHome: join(directory, 'dsh'), processCwd: directory, env, initializeTimeoutMs: 120_000, requestTimeoutMs: 120_000,
    patches: [join(root, 'profile.patch.yml'), join(root, 'node_modules/@deepseek-ai/dsh-web-app/presets/standard.patch.yml'), join(root, 'lib/presets.patch.yml'), patch] })
  try {
    await client.initialize({ cwd: directory, provider: 'node-consumers', model: 'router' })
    await until(async () => { try { return await call(socket, 'GET', '/v1/health') } catch { return {} } }, value => value.ready)
    for (const node of nodes) {
      await call(socket, 'PUT', `/v1/projects/${node.id}`, { id: node.id, name: node.id, nodeId: node.id, directory: node.ssh.workspace,
        ownerId: 'owner', members: [], routerModel: { provider: 'node-consumers', model: 'router' }, workerModel: { provider: 'node-consumers', model: 'worker' } })
      await call(socket, 'POST', `/v1/projects/${node.id}/inputs`, { id: 'consumers-' + node.id, threadId: node.id, text: 'Verify node consumer placement', explicit: true })
    }
    for (const node of nodes) {
      const task = (await until(() => call(socket, 'GET', `/v1/projects/${node.id}/tasks`), value => value.tasks[0]?.plan)).tasks[0]
      const transcriptPath = `/v1/projects/${node.id}/sessions/${task.sessionId}`
      const before = await until(() => call(socket, 'GET', transcriptPath), value => value.events.some((event: any) => event.type === 'subagent/catalog'))
      const analysisChild = before.events.find((event: any) => event.type === 'subagent/catalog').data.childId
      const analysis = await until(() => call(socket, 'GET', `/v1/projects/${node.id}/sessions/${analysisChild}`), value => value.events.some((event: any) => event.type === 'tool/result' && event.data.callId === 'lsp-denied') && value.events.at(-1)?.type === 'turn/end')
      for (const id of ['ptc-denied', 'script-denied', 'mcp-denied', 'lsp-denied']) assert.ok(before.events.some((event: any) => event.type === 'tool/result' && event.data.callId === id && event.data.isError && JSON.stringify(event.data.content).includes('初始方案尚未获得人工批准')))
      for (const id of ['ptc-denied', 'script-denied', 'mcp-denied', 'lsp-denied']) assert.ok(analysis.events.some((event: any) => event.type === 'tool/result' && event.data.callId === id && event.data.isError && JSON.stringify(event.data.content).includes('初始方案尚未获得人工批准')), JSON.stringify(analysis))
      assert.ok(before.events.some((event: any) => event.type === 'tool/result' && event.data.callId === 'skill-body' && !event.data.isError && JSON.stringify(event.data.content).includes(`Node marker: ${node.id}`)), JSON.stringify(before))
      await ssh(node.ssh.host, `test ! -e ${quote(join(task.execution.directory, 'ptc-denied.txt'))} && test ! -e ${quote(join(task.execution.directory, 'script-denied.txt'))} && test ! -e ${quote(join(node.ssh.workspace, 'mcp-denied.txt'))}`)
      await call(socket, 'POST', `/v1/projects/${node.id}/tasks/${task.id}/approval`, { version: task.plan.version, decision: 'approve', actorId: 'owner', approvalId: 'approve-' + node.id })
      const after = await until(() => call(socket, 'GET', transcriptPath), value => value.events.some((event: any) => event.type === 'tool/result' && event.data.callId === 'consumer-execute'))
      assert.ok(after.events.some((event: any) => event.type === 'tool/ptc-dispatch' && event.data.parentCallId === 'consumer-execute' && event.data.name === 'bash' && !event.data.isError), JSON.stringify(after))
      assert.ok(after.events.some((event: any) => event.type === 'tool/result' && event.data.callId === 'consumer-execute' && !event.data.isError), JSON.stringify(after))
      for (const name of ['mcp__nodefs__read_text_file', 'lsp']) assert.ok(after.events.some((event: any) => event.type === 'tool/ptc-dispatch' && event.data.parentCallId === 'consumer-execute' && event.data.name === name && !event.data.isError), JSON.stringify(after))
      const output = JSON.stringify(after.events.find((event: any) => event.type === 'tool/result' && event.data.callId === 'consumer-execute').data.content)
      assert.ok(output.includes(node.id), output)
      const text = after.events.find((event: any) => event.type === 'tool/result' && event.data.callId === 'consumer-execute').data.content.map((block: any) => block.text ?? '').join('\n')
      const definition = JSON.parse(text.split('LSP_RESULT:')[1]!.split('\n')[0]!)
      assert.equal(definition.locations[0].uri, 'file://' + join(task.execution.directory, 'source.ts'))
      assert.deepEqual(definition.locations[0].range.start, { line: 0, character: 16 })
      const hostname = (await ssh(node.ssh.host, 'hostname')).stdout.trim()
      const uid = Number((await ssh(node.ssh.host, 'id -u')).stdout.trim())
      if (!node.ssh.host.includes('@')) assert.equal(uid, 0, 'default node identity must be root')
      for (const name of ['ptc-location.json', 'skill-location.json']) {
        const value = JSON.parse((await ssh(node.ssh.host, `cat -- ${quote(join(task.execution.directory, name))}`)).stdout)
        assert.equal(value.host, hostname); assert.equal(value.cwd, task.execution.directory)
        assert.equal(value.uid, uid)
        const view = await call(socket, 'GET', `/v1/projects/${node.id}/tasks/${task.id}/files?path=${name}`)
        assert.equal(view.nodeId, node.id)
        assert.deepEqual(JSON.parse(view.text), value)
      }
      const parent = await until(() => call(socket, 'GET', transcriptPath), value => value.events.some((event: any) => event.type === 'subagent/catalog' && event.data.childId !== analysisChild))
      const childId = parent.events.find((event: any) => event.type === 'subagent/catalog' && event.data.childId !== analysisChild).data.childId
      const child = await until(() => call(socket, 'GET', `/v1/projects/${node.id}/sessions/${childId}`), value => value.events.some((event: any) => event.type === 'tool/result' && event.data.callId === 'consumer-child-execute') && value.events.at(-1)?.type === 'turn/end')
      const childResult = child.events.find((event: any) => event.type === 'tool/result' && event.data.callId === 'consumer-child-execute')
      assert.equal(childResult.data.isError, false, JSON.stringify(childResult))
      for (const name of ['skill', 'bash', 'mcp__nodefs__read_text_file', 'lsp']) assert.ok(child.events.some((event: any) => event.type === 'tool/ptc-dispatch' && event.data.name === name && !event.data.isError), JSON.stringify(child))
      const childText = childResult.data.content.map((block: any) => block.text ?? '').join('\n')
      const childDefinition = JSON.parse(childText.split('LSP_RESULT:')[1]!.split('\n')[0]!)
      assert.equal(childDefinition.locations[0].uri, 'file://' + join(task.execution.directory, 'child-source.ts'))
      for (const name of ['child-ptc-location.json', 'child-skill-location.json']) {
        const value = JSON.parse((await ssh(node.ssh.host, `cat -- ${quote(join(task.execution.directory, name))}`)).stdout)
        assert.equal(value.uid, uid)
        assert.equal(value.host, hostname); assert.equal(value.cwd, task.execution.directory)
        const view = await call(socket, 'GET', `/v1/projects/${node.id}/tasks/${task.id}/files?path=${name}`)
        assert.deepEqual(JSON.parse(view.text), value)
      }
      for (const other of nodes.filter(other => other.id !== node.id)) {
        await assert.rejects(call(socket, 'GET', `/v1/projects/${other.id}/sessions/${childId}`))
      }
      await assert.rejects(access(task.execution.directory), 'Node workspace must not be created on host')
      await call(socket, 'POST', `/v1/projects/${node.id}/tasks/${task.id}/stop`, {})
      console.log(`Verified parent/child remote PTC, skill, MCP and LSP: ${node.id} ${task.execution.directory}`)
    }
  } catch (error) { console.error('Node consumer fixture retained at', directory); throw error }
  finally { await client.close() }
})
