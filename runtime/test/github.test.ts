import test from 'node:test'
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { Engine, type Candidate } from '../vendor/superagent/src/core/index.ts'
import { Store } from '../vendor/superagent/src/app/store.ts'
import { sourceContextOf } from '../vendor/superagent/src/app/source-context.ts'
import { SourceRegistry } from '../vendor/superagent/src/sources/registry.ts'
import { Github, NodeGithubCommands } from '../src/github.ts'
import { ProjectSchema } from '../src/contracts.ts'
import { Planning } from '../src/planning.ts'
import { record } from '../vendor/superagent/src/kv.ts'
import { CliError } from '../vendor/superagent/src/infra/commands.ts'

test('original GitHub commands, claims and reports respect configured node and approved delivery target', async () => {
  const directory = mkdtempSync(join(tmpdir(), 'relay-github-'))
  let store = new Store(join(directory, 'state.sqlite'))
  try {
    let candidate: Candidate | undefined
    const engine = new Engine({ repo: store, scope: { scope: () => ({ listened: true, observed: false }) },
      policy: () => ({ version: 'v1', paused: false, evalTimeoutMs: 60000, revalidate: () => true, admitsInferred: () => false,
        gate: () => ({ admissible: true, strength: 'explicit', basis: { via: 'listed' } }) }),
      assessor: { request: value => { candidate = value }, release: () => {} }, executor: { start: () => {}, deliver: () => {}, stop: () => {} },
      outbox: { send: () => {}, status: () => 'pending', withdraw: () => {} } })
    engine.receive({ id: 'input', source: 'relay', threads: [{ source: 'relay', id: 'thread' }], actor: { source: 'relay', id: 'owner' },
      human: true, at: new Date().toISOString(), text: 'Create a PR', channel: { source: 'relay', thread: 'thread', address: {} }, meta: {} })
    engine.evaluateDue()
    assert.ok(candidate)
    engine.decide(candidate.triggers[0]!.id, { kind: 'accept', evalId: candidate.evalId, title: 'PR', scope: 'code', reason: 'explicit', acknowledgement: 'Accepted' })
    const ticket = store.tickets.list()[0]!
    ticket.execution = { name: 'ticket-one', directory, assignment: 'one' }; store.tickets.save(ticket)
    let planning = new Planning(store)
    const config = ProjectSchema.parse({ id: 'alpha', name: 'alpha', directory, nodeId: 'remote', ownerId: 'owner', members: [],
      github: { repository: 'acme/widgets', cli: '/node/bin/project-gh' } })
    const plan = { goal: 'Create PR', scope: 'code', acceptance: ['Verified PR'], steps: ['Push', 'Create'], completionTarget: 'PR created',
      pullRequestTarget: { repository: 'acme/widgets', stage: 'created' as const, baseBranch: 'main' } }
    planning.propose(ticket.id, plan)
    assert.ok(planning.guard(ticket.id, 'relay_github_create'))
    assert.ok(planning.guard(ticket.id, 'relay_github_push'))
    assert.equal(planning.guard(ticket.id, 'relay_github_read'), undefined)
    let approved = planning.approve(ticket.id, 1, { id: 'owner', role: 'owner' })
    let pull = { number: 7, title: 'PR', state: 'open', merged: false, html_url: 'https://github.com/acme/widgets/pull/7', user: { login: 'agent-bot' },
      head: { sha: 'commit-one', ref: 'agent/ticket-one', repo: { full_name: 'acme/widgets' } }, base: { ref: 'main', repo: { full_name: 'acme/widgets' } } }
    let listed = false, posts = 0, failPost = true, checked = 0, changedDuringRead = false
    let remote: string | undefined = 'commit-one', pushes = 0, losePush = true
    let localCommit = 'commit-one', localBranch = 'agent/ticket-one'
    const invoke = async (argv: string[], _cwd: string | undefined, signal: AbortSignal) => {
      signal.throwIfAborted()
      if (argv[0] === 'test') { assert.deepEqual(argv, ['test', '-x', '/node/bin/project-gh']); return '' }
      if (argv[0] === 'git') {
        if (!argv.includes('push')) return localBranch + '\n'
        assert.ok(argv.includes("credential.https://github.com.helper=!'/node/bin/project-gh' auth git-credential"))
        assert.ok(argv.includes('https://github.com/acme/widgets.git'))
        assert.equal(argv.at(-1), 'commit-one:refs/heads/agent/ticket-one')
        assert.ok(!argv.includes('--force'))
        pushes++; remote = 'commit-one'
        if (losePush) throw new Error('push response lost')
        return ''
      }
      assert.equal(argv[0], '/node/bin/project-gh', 'all gh execution retains configured node CLI')
      const path = argv[2]
      if (path === 'user') { checked++; return JSON.stringify({ login: 'agent-bot', id: 1 }) }
      if (path === 'repos/acme/widgets') return JSON.stringify({ name: 'acme/widgets', push: true })
      if (path?.startsWith('repos/acme/widgets/git/ref/')) {
        if (!remote) throw new CliError('gh: Not Found (HTTP 404)', 404, 1)
        return JSON.stringify({ object: { sha: remote } })
      }
      if (path?.startsWith('repos/acme/widgets/pulls?')) return JSON.stringify(listed ? [{ number: 7 }] : [])
      if (path === 'repos/acme/widgets/pulls' && argv.includes('POST')) {
        posts++; listed = true
        if (failPost) throw new Error('response lost after remote creation')
        return JSON.stringify({ number: 7 })
      }
      assert.equal(path, 'repos/acme/widgets/pulls/7')
      if (changedDuringRead) { planning.propose(ticket.id, plan); changedDuringRead = false }
      return JSON.stringify(pull)
    }
    const attach = () => {
      const value = new Github(config, directory, store, planning, invoke, new AbortController().signal, async () => localCommit)
      value.context = sourceContextOf({ store, commands: value.commands, sources: new SourceRegistry(() => store.settings()), engine,
        get deployment() { return value.setup() }, ready: Promise.resolve(), configured: () => true, outbox: { send: () => {} }, receive: trigger => engine.receive(trigger) },
      { kind: 'github', health: [] })
      return value
    }
    let github = attach()
    const signal = AbortSignal.timeout(10000)
    assert.ok(github.commands.withSignal(signal) instanceof NodeGithubCommands)
    await assert.rejects(github.commands.api('../outside'), /restricted/)
    await github.check(signal)
    const verified = await github.verify(ticket.id, approved, 7, directory, signal)
    assert.equal(verified.merged, false)
    assert.equal(store.tickets.get(ticket.id)?.follows?.length ?? 0, 0, 'claim validation must not force waiting for merge')
    const create = () => github.tools(ticket.id).find(tool => tool.name === 'relay_github_create')!.execute({ directory, title: 'PR', body: 'Body' }, signal)
    await assert.rejects(create(), /response lost/)
    assert.equal(posts, 1)
    // Real SQLite close/reopen preserves unknown; startup does not make calls.
    store.close(); store = new Store(join(directory, 'state.sqlite')); planning = new Planning(store)
    const before = checked
    github = attach()
    assert.equal(checked, before)
    const recovered = await create() as { existing: boolean }
    assert.equal(recovered.existing, true); assert.equal(posts, 1)
    listed = false
    await assert.rejects(create(), /待核对/); assert.equal(posts, 1)
    const savedPull = structuredClone(pull)
    for (const mutate of [() => { pull.head.sha = 'other' }, () => { pull.head.ref = 'agent/other-ticket' },
      () => { pull.head.repo.full_name = 'outsider/fork' }, () => { pull.base.ref = 'other' }, () => { pull.state = 'closed' }]) {
      mutate(); await assert.rejects(github.verify(ticket.id, approved, 7, directory, signal)); pull = structuredClone(savedPull)
    }
    planning.propose(ticket.id, { ...plan, pullRequestTarget: { ...plan.pullRequestTarget, stage: 'merged' } })
    approved = planning.approve(ticket.id, 2, { id: 'owner', role: 'owner' })
    pull.state = 'closed'
    await assert.rejects(github.verify(ticket.id, approved, 7, directory, signal), /未达到/)
    pull.merged = true
    assert.equal((await github.verify(ticket.id, approved, 7, directory, signal)).merged, true)
    changedDuringRead = true
    await assert.rejects(github.verify(ticket.id, approved, 7, directory, signal), /版本已变化/)
    assert.equal(store.get(record<{ state: string }>(`relay:github-create:${ticket.id}:agent/ticket-one`))?.state, 'completed')
    assert.equal(posts, 1)
    approved = planning.approve(ticket.id, 3, { id: 'owner', role: 'owner' })
    remote = undefined
    const push = () => github.tools(ticket.id).find(tool => tool.name === 'relay_github_push')!.execute({ directory }, signal)
    await assert.rejects(push(), /push response lost/)
    assert.equal(pushes, 1)
    assert.equal((await push() as { confirmed: boolean }).confirmed, true)
    assert.equal(pushes, 1, 'read confirms remote success without pushing again')
    store.set(record(`relay:github-push:${ticket.id}`), { state: 'unknown', commit: 'commit-one', branch: 'agent/ticket-one' })
    remote = localCommit = 'new-commit'
    await assert.rejects(push(), /不能用新版本覆盖/)
    localCommit = remote = 'commit-one'; localBranch = 'other/ticket-one'
    await assert.rejects(push(), /不能用新版本覆盖/)
    localBranch = 'agent/ticket-one'
    assert.equal(store.get(record<{ commit: string }>(`relay:github-push:${ticket.id}`))?.commit, 'commit-one')
    remote = undefined
    await assert.rejects(push(), /待核对/)
    assert.equal(pushes, 1)
    assert.equal(github.pending(), true)
    const stopped = store.tickets.get(ticket.id)!
    stopped.ended = { at: new Date().toISOString(), by: 'human', outcome: 'stopped' }
    store.tickets.save(stopped)
    pull.head.ref = 'agent/another-ticket'
    await assert.rejects(github.inspect(ticket.id, 7, signal), /不属于此任务/)
    assert.equal(github.pending(), true)
    pull.head.ref = 'agent/ticket-one'
    const observed = await github.inspect(ticket.id, 7, signal)
    assert.equal(observed.operations.find(operation => operation.kind === 'push')?.state, 'completed')
    assert.equal(github.pending(), false)
    assert.deepEqual(store.tickets.get(ticket.id)?.ended, stopped.ended, 'human reconciliation never resumes the stopped Ticket')
    assert.equal(planning.get(ticket.id)?.version, 3)
    assert.equal(posts, 1); assert.equal(pushes, 1)
    // No PR is needed to reconcile a stopped task's unknown branch push.
    store.delete(record(`relay:github-pull:${ticket.id}`))
    store.set(record(`relay:github-push:${ticket.id}`), { state: 'running', commit: 'commit-one', branch: 'agent/ticket-one', repository: 'acme/widgets' })
    store.close(); store = new Store(join(directory, 'state.sqlite')); planning = new Planning(store); github = attach()
    assert.equal(github.view(ticket.id).pull, undefined)
    assert.equal(github.pending(), true)
    await assert.rejects(github.inspectPush(ticket.id, signal))
    remote = 'different-commit'
    await assert.rejects(github.inspectPush(ticket.id, signal), /待核对/)
    assert.equal(github.pending(), true)
    remote = 'commit-one'
    await github.inspectPush(ticket.id, signal)
    assert.equal(github.pending(), false)
    assert.equal(github.view(ticket.id).pull, undefined)
    assert.deepEqual(store.tickets.get(ticket.id)?.ended, stopped.ended)
    assert.equal(planning.get(ticket.id)?.version, 3)
    assert.equal(posts, 1); assert.equal(pushes, 1)
  } finally { store.close(); rmSync(directory, { recursive: true, force: true }) }
})
