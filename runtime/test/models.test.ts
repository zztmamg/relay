import test from 'node:test'
import assert from 'node:assert/strict'
import { createServer, request } from 'node:http'
import { mkdtemp, readFile, writeFile, copyFile } from 'node:fs/promises'
import { globSync } from 'node:fs'
import { join } from 'node:path'
import { tmpdir } from 'node:os'
import { fileURLToPath } from 'node:url'
import { HarnessClient } from '@deepseek-ai/dsh-sdk-client'
import { spawn } from 'node:child_process'
import { once } from 'node:events'

const root = fileURLToPath(new URL('../', import.meta.url))
function call(socketPath: string, method: string, path: string, body?: unknown, actor = 'owner'): Promise<{ status: number; body: any }> {
  return new Promise((resolve, reject) => {
    const req = request({ socketPath, method, path, headers: { 'X-Relay-Actor': actor, 'X-Relay-Role': actor.startsWith('dingtalk:') ? 'member' : 'owner', 'content-type': 'application/json' } }, response => {
      let data = ''
      response.setEncoding('utf8').on('data', chunk => { data += chunk }).on('end', () => {
        try { resolve({ status: response.statusCode!, body: JSON.parse(data) }) } catch (error) { reject(error) }
      })
    })
    req.setTimeout(30_000, () => req.destroy(new Error('fixture request timeout')))
    req.on('error', reject); req.end(body ? JSON.stringify(body) : undefined)
  })
}
async function eventually<T>(read: () => Promise<T>, check: (value: T) => boolean): Promise<T> {
  for (const until = Date.now() + 30_000; Date.now() < until;) {
    const result = await read()
    if (check(result)) return result
    await new Promise(resolve => setTimeout(resolve, 100))
  }
  throw new Error('Model fixture did not reach expected state')
}

test('native provider adapter resolves platform credentials and distinct role models', { timeout: 90_000 }, async () => {
  const directory = await mkdtemp(join(tmpdir(), 'relay-models-'))
  const socket = `/tmp/relay-models-${process.pid}.sock`, productSocket = `/tmp/relay-product-${process.pid}.sock`
  let secret = 'fixture-secret-one'
  let actors = [{ id: 'owner', role: 'owner' }, { id: 'other', role: 'owner' }, { id: 'dingtalk:bob', role: 'member' }]
  let sharedProjects = ['wire']
  const seen: { model: string; key?: string; messages: any[]; tools?: any[]; path?: string; userAgent?: string; beta?: string | string[]; reasoning?: string }[] = []
  const gateway = createServer(async (req, res) => {
    let text = ''
    for await (const chunk of req) text += chunk
    const body = JSON.parse(text)
    seen.push({ model: body.model, key: req.headers.authorization, messages: body.messages || body.input, tools: body.tools, path: req.url, userAgent: req.headers['user-agent'], beta: req.headers['openai-beta'], reasoning: body.reasoning_effort })
    if (body.model === 'responses-wire') {
      const item = { id: 'msg-fixture', type: 'message', role: 'assistant', content: [{ type: 'output_text', text: 'Responses fixture reply', annotations: [] }], status: 'completed' }
      res.writeHead(200, { 'content-type': 'text/event-stream' })
      const send = (value: object) => res.write(`data: ${JSON.stringify(value)}\n\n`)
      send({ type: 'response.output_item.added', output_index: 0, item: { ...item, content: [], status: 'in_progress' } })
      send({ type: 'response.content_part.added', output_index: 0, content_index: 0, part: { type: 'output_text', text: '', annotations: [] } })
      send({ type: 'response.output_text.delta', output_index: 0, content_index: 0, delta: 'Responses fixture reply' })
      send({ type: 'response.output_item.done', output_index: 0, item })
      send({ type: 'response.completed', response: { id: 'resp-fixture', status: 'completed', model: body.model, output: [item], usage: { input_tokens: 100, output_tokens: 10, total_tokens: 110, input_tokens_details: { cached_tokens: 20 } } } })
      res.end(); return
    }
    const users = body.messages.filter((message: any) => message.role === 'user').flatMap((message: any) => {
      const text = typeof message.content === 'string' ? message.content : message.content.map((part: any) => part.text || '').join('')
      try { return [JSON.parse(text)] } catch { return [] }
    })
    let tool: { name: string; arguments: object } | undefined
    if (body.model === 'router-wire') {
      const candidate = users.findLast((value: any) => value.kind === 'candidate')
      if (candidate && !body.messages.some((message: any) => message.tool_calls?.some((call: any) => call.function.arguments.includes(candidate.trigger_id)))) {
        tool = { name: 'orchestrator_route', arguments: { decisions: [{ kind: 'accept', trigger_id: candidate.trigger_id, title: '配置联调', worktree_name: 'model-wiring', acknowledgement: '调查配置并提交方案。' }] } }
      }
    } else if (!body.messages.some((message: any) => message.tool_calls?.some((call: any) => call.function.name === 'relay_plan'))) {
      tool = { name: 'relay_plan', arguments: { goal: '验证配置', scope: 'fixture', acceptance: ['仅验证配置'], steps: ['等待批准'], completionTarget: '配置验证记录' } }
    }
    res.writeHead(200, { 'content-type': 'text/event-stream' })
    const delta = tool ? { tool_calls: [{ index: 0, id: 'call-wire-' + seen.length, type: 'function', function: { name: tool.name, arguments: JSON.stringify(tool.arguments) } }] } : { content: '配置可用，等待具体方案批准。' }
    res.write(`data: ${JSON.stringify({ id: 'fixture', object: 'chat.completion.chunk', model: body.model, choices: [{ index: 0, delta, finish_reason: null }] })}\n\n`)
    res.write(`data: ${JSON.stringify({ id: 'fixture', object: 'chat.completion.chunk', model: body.model, choices: [{ index: 0, delta: {}, finish_reason: tool ? 'tool_calls' : 'stop' }] })}\n\n`)
    res.end('data: [DONE]\n\n')
  })
  await new Promise<void>(resolve => gateway.listen(0, '127.0.0.1', resolve))
  const port = (gateway.address() as { port: number }).port
  const product = createServer((req, res) => {
    res.setHeader('content-type', 'application/json')
    if (req.url === '/v1/access') { res.end(JSON.stringify({ actors, projects: sharedProjects })); return }
    if (req.url?.startsWith('/v1/model-credential?')) { res.end(JSON.stringify({ value: secret })); return }
    res.end(JSON.stringify({ providers: [{ id: 'relay-wire', name: 'Fixture gateway', base_url: `http://127.0.0.1:${port}/v1`, api: 'openai-completions',
      key_configured: true, headers: { 'User-Agent': 'relay-fixture', 'OpenAI-Beta': 'fixture-beta' }, compat: { supportsStore: false, supportsReasoningEffort: true, sendSessionAffinityHeaders: true },
      models: [{ id: 'router-wire', contextWindow: 100_000, maxTokens: 4096, reasoning: false, input: ['text'] },
        { id: 'worker-wire', contextWindow: 100_000, maxTokens: 4096, reasoning: true, thinkingLevelMap: { high: 'medium', low: 'low', xhigh: null }, input: ['text'], baseUrl: `http://127.0.0.1:${port}/alternate` },
        { id: 'claude-wire', api: 'anthropic-messages', compat: { forceAdaptiveThinking: true }, reasoning: true, thinkingLevelMap: { high: 'high' } },
        { id: 'responses-wire', api: 'openai-responses' }] }] }))
  })
  await new Promise<void>(resolve => product.listen(productSocket, resolve))
  const plugin = join(root, `lib/test-model-runtime-${process.pid}.js`)
  await copyFile(join(root, 'lib/plugin.js'), plugin)
  const patch = join(directory, 'relay.patch.yml')
  await writeFile(patch, JSON.stringify([{ insert: [{ id: 'relay-runtime', name: plugin,
    config: { stateDir: join(directory, 'state'), socketPath: socket, platformSocket: productSocket } }] }]))
  const { NODE_TEST_CONTEXT: _nodeTest, ...env } = process.env
  const client = new HarnessClient({ profile: 'sdk', dshHome: join(directory, 'dsh'), processCwd: directory, env, initializeTimeoutMs: 30_000,
    patches: [join(root, 'profile.patch.yml'), join(root, 'node_modules/@deepseek-ai/dsh-web-app/presets/standard.patch.yml'), join(root, 'lib/presets.patch.yml'), patch] })
  try {
    await client.initialize({ cwd: directory, provider: 'deepseek-official', model: 'deepseek-flash' })
    assert.equal((await call(socket, 'GET', '/v1/health')).body.ready, false)
    const bootstrap = await call(socket, 'POST', '/v1/bootstrap')
    assert.equal(bootstrap.status, 200, JSON.stringify(bootstrap.body))
    const catalog = await call(socket, 'GET', '/v1/models')
    assert.equal(catalog.status, 200, JSON.stringify(catalog.body))
    assert.ok(catalog.body.catalog.groups.find((group: any) => group.id === 'relay-wire').models.some((model: any) => model.id === 'router-wire'))
    const workerGroup = catalog.body.catalog.groups.find((group: any) => group.models.some((model: any) => model.id === 'worker-wire'))
    assert.ok(workerGroup)
    assert.deepEqual(workerGroup.models[0].reasoning.efforts.map((effort: any) => effort.id), ['low', 'high'])
    assert.ok(catalog.body.catalog.groups.some((group: any) => group.models.some((model: any) => model.id === 'claude-wire')),
      'a per-model protocol override must not inherit incompatible route defaults')
    assert.ok(!JSON.stringify(catalog.body).includes(secret))
    const project = { id: 'wire', name: 'Wire', directory: join(directory, 'work'), nodeId: 'local', ownerId: 'owner', members: [],
      routerModel: { provider: 'relay-wire', model: 'router-wire' }, workerModel: { provider: workerGroup.id, model: 'worker-wire', reasoningEffort: 'high' } }
    assert.equal((await call(socket, 'PUT', '/v1/projects/wire', project)).status, 200)
    assert.equal((await call(socket, 'GET', '/v1/projects/wire/tasks', undefined, 'dingtalk:bob')).status, 200)
    actors = actors.filter(actor => actor.id !== 'dingtalk:bob')
    assert.equal((await call(socket, 'GET', '/v1/projects/wire/tasks', undefined, 'dingtalk:bob')).status, 403)
    assert.equal((await call(socket, 'GET', '/v1/wss', undefined, 'dingtalk:bob')).status, 403)
    sharedProjects = []
    assert.equal((await call(socket, 'GET', '/v1/projects/wire/tasks')).status, 404)
    sharedProjects = ['wire']
    assert.equal((await call(socket, 'POST', '/v1/projects/wire/inputs', { id: 'wire-input', threadId: 'wire-thread', text: '验证角色配置', explicit: true })).status, 202)
    const task = (await eventually(() => call(socket, 'GET', '/v1/projects/wire/tasks'), value => value.body.tasks[0]?.plan)).body.tasks[0]
    assert.ok(seen.some(request => request.model === 'router-wire' && request.key === 'Bearer fixture-secret-one'))
    assert.ok(seen.some(request => request.model === 'worker-wire' && request.key === 'Bearer fixture-secret-one'))
    assert.ok(seen.some(request => request.model === 'worker-wire' && request.path === '/alternate/chat/completions'
      && request.userAgent?.startsWith('deepseek-harness/0.2.1-rc.3 ') && request.beta === 'fixture-beta' && request.reasoning === 'medium'),
      JSON.stringify(seen.map(({ model, path, userAgent, beta, reasoning }) => ({ model, path, userAgent, beta, reasoning }))))
    secret = 'fixture-secret-two'
    assert.equal((await call(socket, 'POST', '/v1/projects/wire/inputs', { id: 'wire-followup', threadId: 'wire-thread', text: 'AFTER_KEY_ROTATION', ticketId: task.id, explicit: true })).status, 202)
    await eventually(async () => seen, values => values.some(value => value.key === 'Bearer fixture-secret-two' && value.model === 'worker-wire' && JSON.stringify(value.messages).includes('AFTER_KEY_ROTATION')))
    const events = await call(socket, 'GET', `/v1/projects/wire/sessions/${task.sessionId}`)
    assert.ok(!JSON.stringify(events.body).includes('fixture-secret'))
    for (const path of globSync(join(directory, 'dsh/**/*.yml'))) assert.ok(!(await readFile(path, 'utf8')).includes('fixture-secret'))
    assert.equal((await call(socket, 'PUT', '/v1/projects/wire', { ...project, workerModel: { provider: 'relay-wire', model: 'unknown' } })).status, 400)
    assert.equal((await call(socket, 'GET', '/v1/projects/wire')).body.project.workerModel.model, 'worker-wire')
    const sessionPath = `/v1/projects/wire/sessions/${task.sessionId}`
    const selected = { provider: workerGroup.id, model: 'worker-wire', reasoningEffort: 'low' }
    const switchResult = await call(socket, 'POST', `${sessionPath}/model`, selected)
    assert.equal(switchResult.status, 200, JSON.stringify(switchResult.body))
    assert.deepEqual((await call(socket, 'GET', sessionPath)).body.model.next, selected)
    assert.equal((await call(socket, 'GET', '/v1/projects/wire')).body.project.workerModel.reasoningEffort, 'high')
    assert.equal((await call(socket, 'POST', '/v1/projects/wire/sessions/relay-wss-other/model', selected)).status, 404)
    assert.equal((await call(socket, 'POST', `${sessionPath}/model`, { ...selected, model: 'absent' })).status, 400)
    await client.close()
    const config = join(directory, 'runtime.json')
    await writeFile(config, JSON.stringify({ stateDir: join(directory, 'state'), dshHome: join(directory, 'dsh'),
      socketPath: socket, platformSocket: productSocket, cwd: directory, provider: 'relay-wire', model: 'router-wire' }))
    const launcher = spawn(process.execPath, [join(root, 'start.mjs'), config], { cwd: directory, env, stdio: ['ignore', 'pipe', 'pipe'] })
    const exited = once(launcher, 'exit')
    let output = ''
    launcher.stdout.on('data', value => { output += value })
    launcher.stderr.on('data', value => { output += value })
    try {
      await eventually(async () => {
        assert.equal(launcher.exitCode, null, output)
        return output
      }, value => value.includes('Relay DSH bridge ready:'))
      assert.equal((await call(socket, 'GET', '/v1/health')).body.ready, true)
      assert.equal((await call(socket, 'GET', '/v1/projects/wire/tasks')).body.tasks[0].sessionId, task.sessionId)
      assert.deepEqual((await call(socket, 'GET', sessionPath)).body.model.next, selected)
      await call(socket, 'POST', '/v1/projects/wire/inputs', { id: 'model-after-restart', threadId: 'wire-thread', text: 'AFTER_MODEL_SWITCH', ticketId: task.id, explicit: true })
      await eventually(async () => seen, values => values.some(value => value.model === 'worker-wire' && value.reasoning === 'low' && JSON.stringify(value.messages).includes('AFTER_MODEL_SWITCH')))
      assert.equal((await call(socket, 'POST', '/v1/wss/inputs', { id: 'launch-wss', text: 'LAUNCH_WSS_DEFAULT', source: 'web' })).status, 202)
      await eventually(async () => seen, values => values.some(value => value.model === 'router-wire' && JSON.stringify(value.messages).includes('LAUNCH_WSS_DEFAULT')))
      await call(socket, 'POST', '/v1/wss/model', selected)
      await call(socket, 'POST', '/v1/wss/inputs', { id: 'wss-switch', text: 'AFTER_WSS_MODEL_SWITCH', source: 'web' })
      await eventually(async () => seen, values => values.some(value => value.model === 'worker-wire' && value.reasoning === 'low' && JSON.stringify(value.messages).includes('AFTER_WSS_MODEL_SWITCH')))
      const responsesGroup = catalog.body.catalog.groups.find((group: any) => group.models.some((model: any) => model.id === 'responses-wire'))
      await call(socket, 'POST', '/v1/wss/model', { provider: responsesGroup.id, model: 'responses-wire' })
      await call(socket, 'POST', '/v1/wss/inputs', { id: 'responses-schema', text: 'RESPONSES_SCHEMA', source: 'web' })
      const nativeReply = await eventually(() => call(socket, 'GET', '/v1/wss'), value => value.body.events.some((event: any) => event.data.usage?.totalTokens === 110))
      assert.ok(seen.find(value => value.model === 'responses-wire')!.tools!.every(tool => tool.type !== 'function' || tool.strict === false))
      assert.ok(nativeReply.body.events.some((event: any) => event.data.usage?.inputTokens === 80 && event.data.usage?.cacheReadTokens === 20))
      await call(socket, 'POST', '/v1/wss/inputs', { id: 'other-default', text: 'UNRELATED_WSS_DEFAULT', source: 'web' }, 'other')
      await eventually(async () => seen, values => values.some(value => value.model === 'router-wire' && JSON.stringify(value.messages).includes('UNRELATED_WSS_DEFAULT')))
      assert.ok(seen.every(value => ['router-wire', 'worker-wire', 'responses-wire'].includes(value.model)), 'transport bootstrap must not send inference requests')
    } finally {
      launcher.kill('SIGTERM')
      await exited
    }
  } finally {
    await client.close()
    await Promise.all([new Promise<void>(resolve => gateway.close(() => resolve())), new Promise<void>(resolve => product.close(() => resolve()))])
  }
})
