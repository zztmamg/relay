import test from 'node:test'
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { Store } from '../vendor/superagent/src/app/store.ts'
import { Effects } from '../vendor/superagent/src/app/effects.ts'
import { Outbox } from '../vendor/superagent/src/app/outbox.ts'
import { SourceRegistry } from '../vendor/superagent/src/sources/registry.ts'
import { HealthBoard } from '../vendor/superagent/src/infra/health.ts'
import { Engine, type Candidate } from '../vendor/superagent/src/core/index.ts'
import { coordinationTools } from '../vendor/superagent/src/app/tools/main.ts'
import type { Commands } from '../vendor/superagent/src/infra/commands.ts'
import { RelayChannel, retireLegacyReceipts } from '../src/channel.ts'
import { record } from '../vendor/superagent/src/kv.ts'
import { RelayPrompts, migratePrompts, privateConversationPrompt } from '../src/prompts.ts'
import { promptParts } from '../vendor/superagent/src/app/prompts.ts'
import { Planning } from '../src/planning.ts'
import { recordToolFact, validateEvidence } from '../src/evidence.ts'
import type { ToolExecution, ToolExecutionResult } from '@deepseek-ai/dsh-tools'
import { z } from 'zod'
import { createServer } from 'node:http'
import { once } from 'node:events'
import { Platform } from '../src/platform.ts'
import { sourceContextOf } from '../vendor/superagent/src/app/source-context.ts'
import { githubKind, pollRound } from '../vendor/superagent/src/sources/github.ts'
import type { Deployment } from '../vendor/superagent/src/deployment.ts'

test('subscribed GitHub facts reach the original task without new admission or PR-close completion', async () => {
  const dir = mkdtempSync('/tmp/relay-follow-'), store = new Store(join(dir, 'state.sqlite'))
  const sources = new SourceRegistry(() => store.settings()); sources.register(githubKind)
  const engine = new Engine({ repo: store, scope: { scope: () => ({ listened: true, observed: false }) },
    policy: () => ({ version: 'explicit', paused: false, evalTimeoutMs: 60000, revalidate: () => true, admitsInferred: () => false,
      gate: trigger => trigger.source === 'relay' ? { admissible: true, strength: 'explicit', basis: { via: 'listed' } } : { admissible: false, reason: 'context only' } }),
    assessor: { request: () => {}, release: () => {} }, executor: { start: () => {}, deliver: () => {}, stop: () => {} },
    outbox: { send: () => {}, status: () => 'sent', withdraw: () => {} } })
  let changed = false
  const paths: string[] = []
  const pull = { number: 7, title: 'PR', state: 'open', merged: false, html_url: 'https://github.com/acme/widgets/pull/7', user: { login: 'agent-bot' },
    head: { sha: 'commit-one', ref: 'agent/task', repo: { full_name: 'acme/widgets' } } }
  const commands = {
    withSignal() { return this },
    async api(schema: z.ZodType, path: string) {
      paths.push(path)
      if (path === 'pulls/7') return schema.parse(pull)
      if (path.includes('/check-runs?')) return schema.parse([{ check_runs: [{ name: 'test', status: 'completed', conclusion: changed ? 'success' : 'failure' }] }])
      throw new Error(`Unexpected GitHub read: ${path}`)
    },
    async pages(schema: z.ZodType, path: string) {
      paths.push(path)
      if (path.startsWith('issues/7/comments?')) return changed ? [schema.parse({ id: 9, body: 'Review observation', user: { login: 'reviewer' }, created_at: new Date().toISOString() })] : []
      if (path.startsWith('pulls/7/comments?') || path.startsWith('pulls/7/reviews?') || path.includes('/statuses?')) return []
      throw new Error(`Unexpected GitHub page: ${path}`)
    },
  } as unknown as Commands
  try {
    engine.receive({ id: 'input', source: 'relay', threads: [{ source: 'relay', id: 'request' }], actor: { source: 'relay', id: 'owner' }, human: true,
      at: new Date().toISOString(), text: 'Deliver agreed PR', meta: {} })
    engine.evaluateDue(); engine.decide('input', { kind: 'accept', title: 'PR', scope: 'approved', reason: 'explicit' })
    const ticket = store.tickets.list()[0]!
    ticket.execution = { name: 'task', directory: dir, assignment: 'one' }; store.tickets.save(ticket)
    engine.followForContext(ticket.id, { source: 'github', id: '7' })
    store.threads.patchMeta('github:7', { number: 7, isPr: true, title: 'PR' })
    const context = sourceContextOf({ store, sources, commands, deployment: { repository: 'acme/widgets', github: { login: 'agent-bot' } } as Deployment,
      ready: Promise.resolve(), configured: () => true, outbox: { send: () => {} }, receive: trigger => engine.receive(trigger),
      engine: { bindThread: (id, thread) => { engine.followForContext(id, thread); return store.tickets.get(id)! }, threadClosed: () => {} } }, githubKind)
    context.config = <C extends Record<string, unknown>>(): C | undefined => githubKind.schema.parse({ repository: 'acme/widgets', cli: '/node/gh' }) as unknown as C
    await pollRound(context, undefined, true)
    assert.equal(store.read.threadTriggers('github:7', 100).length, 0)
    changed = true; pull.merged = true; pull.state = 'closed'
    await pollRound(context, undefined, true)
    assert.equal(store.read.threadTriggers('github:7', 100).length, 3, 'review, CI and PR state all arrive')
    const updated = store.tickets.get(ticket.id)!
    assert.equal(updated.ended, undefined)
    assert.ok(updated.inputs.filter(input => input.kind === 'trigger' && input.context).length >= 3)
    assert.equal(updated.follows?.length ?? 0, 0)
    await pollRound(context, undefined, true)
    assert.equal(store.read.threadTriggers('github:7', 100).length, 3)
    engine.evaluateDue(); assert.equal(store.tickets.list().length, 1)
    engine.stopTicket(ticket.id, 'Human stop')
    const before = store.tickets.get(ticket.id)!.inputs.length
    pull.head.sha = 'next-head'; await pollRound(context, undefined, true); engine.evaluateDue()
    assert.equal(store.tickets.get(ticket.id)!.inputs.length, before)
    assert.equal(store.tickets.list().length, 1)
    assert.ok(paths.every(path => !path.startsWith('notifications') && !path.startsWith('issues?')))
  } finally { store.close(); rmSync(dir, { recursive: true, force: true }) }
})

test('Source awaits actual UDS delivery and preserves message identity across retries', async () => {
  const dir = mkdtempSync('/tmp/relay-source-'), store = new Store(join(dir, 'state.sqlite'))
  const socket = join(dir, 'transport.sock'), received: unknown[] = []
  let status = 'waiting'
  const server = createServer(async (request, response) => {
    assert.equal(request.url, '/v1/source-reply/project')
    const chunks: Buffer[] = []; for await (const chunk of request) chunks.push(Buffer.from(chunk))
    received.push(JSON.parse(Buffer.concat(chunks).toString()))
    response.end(JSON.stringify({ status }))
  })
  server.listen(socket); await once(server, 'listening')
  const channel = new RelayChannel(store, 'project', new Platform(socket))
  const message = { id: 'message', kind: 'reply' as const, text: 'Result', ticketId: 'ticket',
    channel: { source: 'relay', thread: 'thread', address: { entry: 'im', inputId: 'input', actorId: 'owner' } } }
  try {
    await assert.rejects(channel.send(message), /not ready/)
    assert.equal(channel.messages().length, 0)
    status = 'invalid'; await assert.rejects(channel.send(message), /did not confirm/)
    status = 'sent'; assert.equal(await channel.send(message), 'sent')
    assert.equal(channel.messages('ticket').length, 1)
    assert.deepEqual(received, [message, message, message])
    status = 'gone'; assert.equal(await channel.send({ ...message, id: 'gone' }), 'gone')
    assert.equal(channel.messages().length, 1)
  } finally { server.close(); await once(server, 'close'); store.close(); rmSync(dir, { recursive: true, force: true }) }
})

test('original Router tools and Outbox keep purpose, source, withdrawal and retry semantics', async () => {
  const dir = mkdtempSync(join(tmpdir(), 'relay-direction-')), store = new Store(join(dir, 'state.sqlite'))
  let clock = Date.now(), attempts = 0, unavailable = false
  const effects = new Effects(store, new HealthBoard(), () => clock)
  const channel = new RelayChannel(store, 'project')
  const sources = new SourceRegistry(() => store.settings())
  sources.register({ kind: 'relay', title: { en: 'Relay', zh: 'Relay' }, description: { en: 'Test source', zh: '测试来源' },
    schema: z.object({}), fields: [], health: [], channel: { link: () => ({ url: '', label: { en: 'Relay', zh: 'Relay' } }),
      send: async (_ctx, message) => { attempts++; if (unavailable) throw new Error('transport failed'); return channel.send(message) } } })
  const outbox = new Outbox({ store, effects, sources, commands: {} as Commands, paused: () => false })
  const legacy = { id: 'legacy-receipt', kind: 'acknowledgement' as const, ticketId: 'old-task', text: 'Old unsent acknowledgement',
    channel: { source: 'relay', thread: 'original', address: { entry: 'web', actorId: 'owner' } } }
  store.receipts.add(legacy)
  retireLegacyReceipts(store, effects, outbox)
  assert.equal(outbox.status(legacy.id), undefined)
  assert.ok(store.get(record(`relay:legacy-unsent-receipt:${legacy.id}`)))
  outbox.send({ ...legacy, id: 'new-reply', text: 'Current result' })
  effects.start(); await effects.idle('reply')
  assert.equal(outbox.status('new-reply'), 'sent', 'old orphan receipt cannot block the same task/channel')
  store.delete(record('relay:channel-message:new-reply'))
  attempts = 0
  let candidate: Candidate | undefined
  const engine = new Engine({ repo: store, scope: sources, outbox,
    policy: () => ({ version: 'explicit', paused: false, evalTimeoutMs: 60000, admitsInferred: () => false, revalidate: () => true,
      gate: trigger => trigger.human ? { admissible: true, strength: 'explicit', basis: { via: 'listed' } } : { admissible: false, reason: 'human only' } }),
    assessor: { request: value => { candidate = value }, release: () => {} },
    executor: { start: () => {}, deliver: () => {}, stop: () => {} } })
  try {
    engine.receive({ id: 'human', source: 'relay', threads: [{ source: 'relay', id: 'original' }], actor: { source: 'relay', id: 'owner' }, human: true,
      at: new Date().toISOString(), text: 'Inspect the supplied data', meta: {}, channel: { source: 'relay', thread: 'original', address: { entry: 'web', actorId: 'owner' } } })
    engine.evaluateDue(); assert.ok(candidate)
    engine.decide('human', { kind: 'accept', title: 'Inspect', scope: 'supplied data', acknowledgement: 'I will inspect the data.', reason: 'explicit' })
    const ticket = store.tickets.list()[0]!
    const tools = coordinationTools({ engine, store, requestPass: () => {}, sendReplies: () => outbox.sent() })
    assert.deepEqual(tools.map(tool => tool.name), ['orchestrator_ticket_request_status', 'orchestrator_ticket_note', 'orchestrator_reply'])
    effects.start(); await effects.idle('reply')
    assert.equal(channel.messages().length, 1)
    assert.throws(() => engine.reply({ purpose: 'result', ticketId: ticket.id, text: 'Not ready yet' }))
    engine.report(ticket.id, { state: 'progress', summary: 'Still inspecting' })
    await effects.idle('reply'); assert.equal(attempts, 1, 'progress does not authorize an outbound message')
    await tools.find(tool => tool.name === 'orchestrator_ticket_note')!.execute({ ticket_id: ticket.id, text: 'A related task found version 2.' }, AbortSignal.timeout(1000))
    assert.ok(store.tickets.get(ticket.id)!.inputs.some(input => input.kind === 'note'))
    const asking = engine.report(ticket.id, { state: 'progress', summary: 'One choice is open', question: 'Use version 2?' })
    unavailable = true
    const pending = engine.reply({ purpose: 'attention', ticketId: ticket.id, question: asking.attention!.question, text: 'Use version 2?' })
    await effects.idle('reply'); assert.equal(outbox.status(pending.id), 'pending')
    engine.report(ticket.id, { state: 'progress', summary: 'The choice is no longer needed', question: null })
    assert.equal(outbox.status(pending.id), undefined, 'upstream clears and withdraws the stale question')
    engine.report(ticket.id, { state: 'ready', summary: 'Inspection complete; source: supplied data.' })
    const reply = engine.reply({ purpose: 'result', ticketId: ticket.id, text: 'Inspection complete.' })
    await effects.idle('reply'); assert.equal(outbox.status(reply.id), 'pending')
    unavailable = false; clock += 6000; await effects.idle('reply')
    assert.equal(outbox.status(reply.id), 'sent')
    assert.equal(channel.messages().at(-1)!.channel.thread, 'original')
    assert.ok(!channel.messages().some(message => message.text === 'Use version 2?'))
    const previous = attempts
    assert.equal(engine.reply({ purpose: 'result', ticketId: ticket.id, text: 'Inspection complete.' }).reused, true)
    await effects.idle('reply'); assert.equal(attempts, previous)
  } finally { await effects.drain(); store.close(); rmSync(dir, { recursive: true, force: true }) }
})

test('completion accepts actual analysis sources without an acceptance/tool success matrix', () => {
  const dir = mkdtempSync(join(tmpdir(), 'relay-analysis-')), store = new Store(join(dir, 'state.sqlite'))
  try {
    const planning = new Planning(store)
    const plan = planning.propose('task', { goal: 'Diagnose a failure', scope: 'read-only', steps: ['Inspect'], acceptance: ['Identify the cause', 'Explain limits'], completionTarget: 'Diagnosis with sources' })
    const fact = (callId: string, name: string, value: unknown) => recordToolFact(store, 'task', plan,
      { agent: { id: 'analysis' }, callId, name } as unknown as ToolExecution, { value, isError: false } as ToolExecutionResult)
    fact('source', 'relay_wiki_read', { text: 'Source finding' })
    fact('reproduction', 'bash', { kind: 'foreground', exitCode: 7 })
    assert.throws(() => validateEvidence(store, 'task', plan, undefined), /批准/)
    const approved = planning.approve('task', 1, { id: 'owner', role: 'owner' })
    assert.equal(validateEvidence(store, 'task', approved, undefined).evidence.length, 0)
    assert.equal(validateEvidence(store, 'task', approved, [{ criterion: 0, callIds: ['source', 'reproduction'], explanation: 'Earlier sources and the reproduced failure support the diagnosis.' }]).evidence.length, 1)
    assert.throws(() => validateEvidence(store, 'task', approved, [{ criterion: 0, callIds: ['invented'], explanation: 'invalid reference' }]), /不存在/)
  } finally { store.close(); rmSync(dir, { recursive: true, force: true }) }
})

test('existing prompt versions migrate to upstream work and handoff without losing persistence', () => {
  const dir = mkdtempSync(join(tmpdir(), 'relay-prompts-')), store = new Store(join(dir, 'state.sqlite'))
  try {
    const prompts = new RelayPrompts(store, () => 100000, () => [], () => false)
    prompts.save({ ...prompts.current().config, overrides: { 'runtime/work': { text: 'Old short prompt' }, 'runtime/handoff/worker': { text: 'Old short handoff' } } }, 0, 'panel')
    migratePrompts(prompts, store)
    const version = prompts.current(), text = prompts.compose(version.config, 'worker')
    assert.equal(version.revision, 2)
    assert.ok(text.includes('A routing note or ticket title never substitutes'))
    assert.ok(text.includes('Repeating the same question reuses'))
    assert.ok(text.includes('reasonably') || text.includes('Choose reasonable defaults'))
    assert.ok(text.includes('relay_plan'))
    assert.ok(!text.includes('Old short'))
    assert.ok(!text.includes('A verified PR closure or merge ends'))
    assert.ok(!text.includes('recover a missing association'))
    assert.ok(!text.includes('$DSH_SUPERAGENT_GITHUB_ACCOUNT'))
    assert.ok(!text.includes('orchestrator_thread_unsubscribe'))
    assert.ok(!prompts.compose(version.config, 'orchestrator').includes('orchestrator_eval'))
    assert.ok(!prompts.compose(version.config, 'orchestrator').includes('The host queues a brief PR closure/merge notice'))
    migratePrompts(prompts, store); assert.equal(prompts.current().revision, 2)
    assert.ok(!prompts.skills(version.config).some(([name]) => name === 'github'))
    prompts.githubEnabled = true
    assert.ok(prompts.skills(version.config).some(([name, text]) => name === 'github' && text.includes('orchestrator_read')))
    const github = prompts.skills(version.config).find(([name]) => name === 'github')![1]
    for (const content of [text, prompts.compose(version.config, 'orchestrator'), github]) {
      assert.doesNotMatch(content, /assesses proactive|Outside (?:an|proactive) assessment|orchestrator_eval|Proactive-rule tickets|Feishu|lark-cli|automated-reviewer budget|automated-reviewer round limit/)
    }
    assert.doesNotMatch(github, /acknowledge new human requests|review comment, call|as the Communication section says|DSH_SUPERAGENT_GITHUB/)
    assert.match(github, /do not call orchestrator_ack for them/)
    assert.match(github, /Before plan approval, use orchestrator_read resources or relay_github_read/)
    assert.match(github, /resolve it only when the finding has been addressed/)
    assert.match(github, /RELAY_GITHUB_CLI/)
    assert.equal(version.config.overrides?.['skill/github']?.text, github, 'the corrected skill is persisted, not appended after loading an old version')
    const routerParts = promptParts(version.config, 'orchestrator')
    const workerParts = promptParts(version.config, 'worker')
    for (const name of ['runtime/shared', 'communication', 'scope', 'delivery', 'runtime/subscriptions', 'runtime/replies']) {
      assert.equal(routerParts.find(part => part.name === name)?.text, workerParts.find(part => part.name === name)?.text)
    }
    assert.match(version.config.scope, /File counts, failing tests and layout defects alone are not reasons to stop/)
    assert.match(version.config.scope, /An already approved redesign is within scope/)
    assert.match(version.config.scope, /questions or new technical clues do not lift it/)
    assert.match(version.config.scope, /resume autonomously without asking the human to say continue/)
    assert.match(text, /Do not run Bash, scripts, tests, dependency installation or experiments/)
    assert.match(text, /keep unrelated authorized work running/)
    assert.match(text, /same question reuses its request/)
    assert.match(text, /pass the goal, relevant source references, scope, approval stage and human holds to the subagent/)
    assert.doesNotMatch(text, /An incomplete draft is blocked|For an incomplete draft report blocked/)
    const personal = privateConversationPrompt('owner')
    assert.match(personal, /actual human_input request_id/)
    assert.match(personal, /never forward the full private conversation/)
    // The personal assistant shares the language, plain-speech, source and approval rules with project roles.
    const shared = personal.split('\n\n').filter(paragraph => text.includes(paragraph))
    assert.ok(shared.length >= 4, 'the private entry shares applicable language, plain-speech, source and approval rules')
    assert.match(personal, /Do it yourself, in this conversation, when all of these hold/)
  } finally { store.close(); rmSync(dir, { recursive: true, force: true }) }
})

test('deployed v2 policy migrates once across cold reopen and preserves old versions and custom skills', () => {
  const dir = mkdtempSync(join(tmpdir(), 'relay-prompt-upgrade-')), path = join(dir, 'state.sqlite')
  let store = new Store(path)
  try {
    let prompts = new RelayPrompts(store, () => 100000, () => [], () => false)
    prompts.save({ ...prompts.current().config, skills: { project: 'Keep repository-specific guidance.' } }, 0, 'panel')
    const old = prompts.save({ ...prompts.current().config, scope: 'Old role-only scope.' }, 1, 'sync')
    store.set(record<boolean>('relay:prompts:upstream-policy-v1'), true)
    migratePrompts(prompts, store)
    assert.equal(prompts.current().revision, 3)
    assert.deepEqual(prompts.version(2), old)
    assert.equal(prompts.current().config.skills.project, 'Keep repository-specific guidance.')
    const composed = prompts.compose(prompts.current().config, 'worker')
    store.close(); store = new Store(path)
    prompts = new RelayPrompts(store, () => 100000, () => [], () => false)
    migratePrompts(prompts, store)
    assert.equal(prompts.current().revision, 3)
    assert.equal(prompts.compose(prompts.current().config, 'worker'), composed)
    assert.deepEqual(prompts.version(2), old)
  } finally { store.close(); rmSync(dir, { recursive: true, force: true }) }
})
