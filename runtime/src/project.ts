import { nodeFileTools } from './node-files.ts'
import { nodeAccessTools } from './node-access.ts'
import { projectSessionPage, sessionEventText } from './session-history.ts'
import { mediaFor, mediaTools } from './media.ts'
import type { Context } from '@deepseek-ai/cordis'
import { sessionModel } from './session-models.ts'
import { sessionChildren, sessionTreePending } from './session-children.ts'
import { sessionProjections } from './session-experience.ts'
import type { Agent } from '@deepseek-ai/dsh-agent'
import type { SessionId } from '@deepseek-ai/dsh-session'
import { mkdirSync } from 'node:fs'
import { join } from 'node:path'
import { randomUUID } from 'node:crypto'
import { z } from 'zod'
import { Engine, key, latestReport, waitsForPerson, type Trigger, type Ticket, type Policy } from '../vendor/superagent/src/core/index.ts'
import { Store } from '../vendor/superagent/src/app/store.ts'
import { Effects } from '../vendor/superagent/src/app/effects.ts'
import { Sessions } from '../vendor/superagent/src/app/sessions.ts'
import { DshExecutor, workerSessionId, ticketOfSession } from '../vendor/superagent/src/executor/dsh.ts'
import { RelayPrompts, migratePrompts } from './prompts.ts'
import { HealthBoard } from '../vendor/superagent/src/infra/health.ts'
import { GIT_LOCATION, runAsWorker, verifyDirectory } from '../vendor/superagent/src/infra/environment.ts'
import { sourceContextOf } from '../vendor/superagent/src/app/source-context.ts'
import { githubKind, watch as watchGithub } from '../vendor/superagent/src/sources/github.ts'
import { TextCache } from '../vendor/superagent/src/app/cache.ts'
import { MasterAssessor } from '../vendor/superagent/src/app/assessment.ts'
import { readResource, type ResourceHost } from '../vendor/superagent/src/app/resources.ts'
import { routeTool, coordinationTools } from '../vendor/superagent/src/app/tools/main.ts'
import { Outbox } from '../vendor/superagent/src/app/outbox.ts'
import { RelayChannel, retireLegacyReceipts, type RelayDelivery } from './channel.ts'
import { executorTools } from '../vendor/superagent/src/app/tools/executor.ts'
import { readTool, tool, type Tool } from '../vendor/superagent/src/app/tools/tool.ts'
import { record } from '../vendor/superagent/src/kv.ts'
import { PlanSchema, Planning, type Plan } from './planning.ts'
import { RelayError, type Actor, type Input, type ProjectConfig } from './contracts.ts'
import { publicEventPage, publicEventText, publicEvents } from './transcript.ts'
import { EvidenceSchema, recordToolFact, toolFacts, validateEvidence } from './evidence.ts'
import type { Nodes } from './nodes.ts'
import { resolveRoleModel } from '../vendor/superagent/src/app/role-models.ts'
import { Passes } from '../vendor/superagent/src/app/passes.ts'
import { candidateCard } from '../vendor/superagent/src/app/links.ts'
import { eventNotice, followupNotice } from '../vendor/superagent/src/app/notices.ts'
import { SourceRegistry } from '../vendor/superagent/src/sources/registry.ts'
import type { Platform } from './platform.ts'
import { wikiTools } from './wiki.ts'
import { taskFiles, taskPath } from './files.ts'
import { createScope } from '@deepseek-ai/dsh-scope'
import type { FileSystem } from '@deepseek-ai/dsh-fs'
import { codeCommit, codeSnapshot, requireWorktree, sourceCodeBase } from './code.ts'
import { Deployments } from './deployments.ts'
import { runningJobs } from '../vendor/superagent/src/executor/background.ts'
import { projectTools } from './project-tools.ts'
import { Github } from './github.ts'
import { discussionTools } from './discussions.ts'
import { NodeAdmission } from './node-admission.ts'
import type { DirectoryAdmission } from './directory-admission.ts'
import { Later } from '../vendor/superagent/src/app/effects.ts'
import { inputReceipt, primaryTicket, type InputReceipt } from './input-receipts.ts'

type PendingDiscussion = { input: Input; actor: Actor; acceptedAt?: string; error?: string }

declare module '../vendor/superagent/src/app/effects.ts' {
  interface EffectPayloads { discussion: PendingDiscussion; productUpdate: {changeId:string} }
}

type Question = { id: string; question: string; affectedSteps: string[]; createdAt: string; answer?: { text: string; actorId: string; at: string } }
type ExecutionStop = { state: 'stopping' | 'stopped' | 'unknown'; at: string; error?: string; actorId?: string; endedAt?: string }
type TaskPause = { state: 'stopping' | 'paused' | 'unknown' | 'responding'; actorId: string; at: string; error?: string; wakeInput?: string; parked: string[] }

// This composition uses the upstream Engine, Store, Effects, Sessions,
// MasterAssessor, DshExecutor and resource readers; no second task scheduler.
export class ProjectRuntime {
  readonly store: Store
  readonly effects: Effects
  readonly sessions: Sessions
  readonly executor: DshExecutor
  readonly engine: Engine
  readonly planning: Planning
  readonly deployments: Deployments
  readonly github: Github
  readonly prompts: RelayPrompts
  readonly resources: ResourceHost
  readonly outbox: Outbox
  readonly channel: RelayChannel
  readonly masterId: string
  readonly admission: NodeAdmission
  private readonly passes: Passes
  private readonly assessor: MasterAssessor
  private quiet = 0
  readonly health = new HealthBoard()
  private readonly lifetime = new AbortController()
  private closing = false
  private stopping?: Promise<void>
  private githubWatching?: Promise<void>
  private readonly guards = new Map<Agent, () => void>()
  private readonly disposeListeners: (() => void)[] = []

  constructor(readonly ctx: Context, readonly config: ProjectConfig, readonly stateDir: string, readonly nodes: Nodes, private readonly platform?: Platform, toWss?: RelayDelivery, private readonly directories?: DirectoryAdmission) {
    mkdirSync(stateDir, { recursive: true, mode: 0o700 })
    this.store = new Store(join(stateDir, 'orchestrator.sqlite'), error => ctx.logger.error(String(error)))
    this.admission = new NodeAdmission(this.store, platform, config.id, config.nodeId)
    if (directories) this.disposeListeners.push(directories.register({id:config.id,store:this.store,coordinate:()=>this.ordinaryDirectory(),settled:id=>this.directorySettled(id),paused:id=>this.isPaused(id)}))
    for (const key of this.store.keys('relay:execution-stop:')) {
      const value = this.store.get(record<ExecutionStop>(key))
      if (value?.state === 'stopping') this.store.set(record<ExecutionStop>(key), { ...value, state: 'unknown', error: '运行时重启，停止结果未确认。' })
    }
    for (const key of this.store.keys('relay:pause:')) {
      const value = this.store.get(record<TaskPause>(key))!
      const id = key.slice('relay:pause:'.length)
      if (value.state === 'responding' || value.state === 'stopping') {
        const stopped = this.store.get(record<ExecutionStop>(`relay:execution-stop:${id}`))?.state === 'stopped'
        this.store.set(record<TaskPause>(key), { ...value, state: stopped ? 'paused' : 'unknown', wakeInput: undefined })
      }
    }
    this.store.set(record<ProjectConfig>('relay:project'), config)
    const previous = this.store.settings()
    this.store.saveSettings({ ...previous, eval: { ...previous.eval, mode: 'off', model: config.routerModel },
      executor: { ...previous.executor, directory: config.directory, model: config.workerModel, maxWorkers: config.maxWorkers, prepare: '' } })
    this.masterId = `relay-router-${config.id}`
    this.effects = new Effects(this.store, this.health)
    this.effects.handle('productUpdate',async value=>{
      if(!this.platform)throw new Later('Waiting for the platform resource notification endpoint')
      await this.platform.request('/v1/runtime-resources',this.lifetime.signal,{projectId:config.id,...value})
    },{quiet:true})
    this.effects.handle('discussion',async({input,actor,acceptedAt})=>{
      const origin=key('relay',config.id,input.targetInputId!)
      const ticket=primaryTicket(this.store,origin)
      const receipt=inputReceipt(this.store,origin)
      if(receipt.state==='failed'||ticket?.ended?.by==='human') {
        const name=record<PendingDiscussion>(`relay:pending-discussion:${input.id}`),pending=this.store.get(name)!
        this.store.set(name,{...pending,error:receipt.reason??'原任务已明确终止，讨论保留'})
        this.resourceChanged()
        return
      }
      if(!ticket)throw new Later('Waiting for the explicitly dispatched task Worker')
      const pause=this.pauseState(ticket.id)
      // Delayed comments accepted before the pause are backlog. They wait
      // through explanation turns until explicit continuation clears the pause.
      if(pause&&(!acceptedAt||acceptedAt<=pause.at))throw new Later('Older discussion waits for explicit continuation')
      const {targetInputId,...rest}=input
      this.receive({...rest,ticketId:ticket.id},actor)
    },{quiet:true})
    this.planning = new Planning(this.store)
    const environment = (ticket?: Ticket) => [
      { key: 'RELAY_PROJECT', value: config.id, description: { en: 'Project identity', zh: '项目' }, owner: 'relay' },
      { key: 'RELAY_NODE', value: config.nodeId, description: { en: 'Execution node', zh: '执行节点' }, owner: 'relay' },
      { key: 'RELAY_SOURCE', value: config.sourceDirectory ?? config.directory, description: { en: 'Project source directory on the execution node', zh: '执行节点上的项目来源目录' }, owner: 'relay' },
      ...(config.github ? [
        { key: 'RELAY_GITHUB_REPOSITORY', value: config.github.repository, description: { en: 'Configured GitHub repository', zh: '项目 GitHub 仓库' }, owner: 'relay' },
        { key: 'RELAY_GITHUB_CLI', value: config.github.cli, description: { en: 'Node CLI signed in to the project account; use this CLI for Git credentials', zh: '节点上项目账号的 CLI；Git 凭据使用此入口' }, owner: 'relay' },
      ] : []),
      ...(ticket ? [{ key: 'DSH_SUPERAGENT_NAME', value: ticket.execution?.name ?? '', description: { en: 'Ticket branch suffix', zh: '任务分支最后一段' }, owner: 'relay' }] : []),
      ...(ticket ? [{ key: 'DSH_SUPERAGENT_DIR', value: ticket.execution?.directory ?? '', description: { en: 'Task directory', zh: '任务目录' }, owner: 'relay' }] : []),
    ]
    this.prompts = new RelayPrompts(this.store, () => 100_000, () => environment(), () => false)
    this.prompts.githubEnabled = !!config.github
    migratePrompts(this.prompts, this.store)
    this.github = new Github(config, stateDir, this.store, this.planning, async (argv, cwd, signal) => {
      const preset = config.nodeId === 'local' ? 'dsh-superagent-worker' : nodes.preset(config.nodeId)
      await using lease = await ctx.agentPresets.acquireScope(preset)
      const scope = createScope(ctx, {}, { parent: lease.key })
      try {
        const subprocess = ctx.agentPresets.serviceFor(scope, 'subprocess') ?? (config.nodeId === 'local' ? ctx.subprocess : undefined)
        if (!subprocess) throw new RelayError(503, 'node_unavailable', 'GitHub 节点进程服务不可用，不能回退本机。')
        return await runAsWorker(subprocess, ['env', ...GIT_LOCATION.flatMap(name => ['-u', name]), ...argv], cwd ?? config.sourceDirectory ?? config.directory, signal,
          { GH_HOST: 'github.com', GH_PROMPT_DISABLED: '1', GIT_TERMINAL_PROMPT: '0',
            GIT_CONFIG_GLOBAL: '/dev/null', GIT_CONFIG_NOSYSTEM: '1', GIT_CONFIG_COUNT: '0', GIT_CONFIG_PARAMETERS: '' })
      } finally { await scope.dispose() }
    }, this.lifetime.signal, (ticketId, directory, signal) => this.readTaskScope(ticketId, async (scope, fs, _sessionId, root) => {
      if (!this.planning.get(ticketId)?.codeBase) throw new RelayError(409, 'code_base_unavailable', 'PR 任务须保留方案的代码来源版本。')
      const boundary = await fs.resolve(root, { signal }), target = await fs.resolve(directory, { signal })
      if (!fs.contains(boundary, target)) throw new RelayError(403, 'path_outside_task', 'PR 工作目录不属于此任务。')
      const subprocess = ctx.agentPresets.serviceFor({ ctx: scope }, 'subprocess') ?? (config.nodeId === 'local' ? ctx.subprocess : undefined)
      if (!subprocess) throw new RelayError(503, 'node_unavailable', 'PR 节点进程服务不可用。')
      const cwd = fs.processPath(target)
      await requireWorktree(fs, subprocess, cwd, signal)
      await verifyDirectory(cwd, subprocess, signal)
      const status = await runAsWorker(subprocess, ['git', '-c', 'core.hooksPath=/dev/null', '-c', 'core.fsmonitor=false', 'status', '--porcelain'], cwd, signal)
      if (status.trim()) throw new RelayError(409, 'github_uncommitted', 'PR 工作目录仍有未提交修改，请先核对提交内容。')
      return codeCommit(subprocess, cwd, signal)
    }))
    const commands = this.github.commands
    this.sessions = new Sessions({ context: ctx, store: this.store, prompts: this.prompts, effects: this.effects,
      workTools: agent => nodes.workTools(agent, config.nodeId),
      ...(config.nodeId !== 'local' ? { workerPreset: nodes.preset(config.nodeId), createWorker: (id: string, cwd: string) => nodes.create(id, cwd, config.nodeId, this.config.workerModel) } : {}),
      health: this.health.claim('models'), masterId: this.masterId, lifetime: this.lifetime.signal,
      closing: () => this.closing, environment, tools: (agent, ticket) => this.tools(agent, ticket) })
    this.resources = { store: this.store, prompts: this.prompts, pages: new TextCache(4_000_000), commands,
      projectResource: signal => platform ? platform.request(`/v1/project-resources/${encodeURIComponent(config.id)}`,signal) : Promise.resolve({id:config.id,name:config.name,directory:config.sourceDirectory??config.directory,nodeId:config.nodeId,resources:[]}),
      context: ctx, masterId: this.masterId, promptVersion: id => this.sessions.promptVersion(id),
      mayRead: (id, revision) => this.sessions.mayRead(id, revision), feishuPageSize: () => 20,
      sourceLink: async trigger => trigger.url ? { source_url: trigger.url } : {},
    }
    Object.assign(this.resources, { sessions: this.sessions, settings: {
      view: () => ({ project: config.id, node: config.nodeId }), block: () => ({ project: config.id, node: config.nodeId }),
    } })
    const project = this
    this.executor = new DshExecutor({ context: ctx, get engine() { return project.engine }, store: this.store,
      effects: this.effects, health: this.health.claim('worker'), machine: { stateDir }, lifetime: this.lifetime.signal,
      sessions: this.sessions, closing: () => this.closing, paused: () => this.closing, environment,
      ticketPaused: id => this.isPaused(id),
      reserveExecution: id => directories?.reserve(config.id,id) ?? Promise.resolve(() => {}),
      sourceLink: async trigger => trigger.url ? { source_url: trigger.url } : {}, repliedTo: () => undefined,
      preserveSubagentsOnHandoff: id => {
        const ticket = this.store.tickets.get(id)
        return !!ticket?.attention && latestReport(ticket)?.state === 'progress'
      },
      executionStop: (id, state, error) => {
        const pause = this.pauseState(id)
        if (pause && pause.state !== 'responding' && !this.closing) this.store.set(record<TaskPause>(`relay:pause:${id}`), { ...pause, state: state === 'stopped' ? 'paused' : state, ...(error ? { error } : {}) })
        // A bounded shutdown may close Store before remote confirmation
        // settles. Leave a persisted stopping record for cold-start unknown.
        if (!this.closing) {
          const fact = record<ExecutionStop>(`relay:execution-stop:${id}`), previous = this.store.get(fact)
          this.store.set(fact, { state, at: new Date().toISOString(), ...(previous?.actorId ? { actorId: previous.actorId, endedAt: previous.endedAt } : {}), ...(error ? { error } : {}) })
        }
      },
      confirmExecutionStop: async id => {
        const agent = this.ctx.agents.get(workerSessionId(id) as SessionId)
        // Cancelling a foreground tool is asynchronous. Background registry
        // cleanup alone does not establish that the worker has settled.
        if (agent) await agent.whenIdle()
        await nodes.confirmStopConnection(agent, config.nodeId)
      },
      ...(config.nodeId !== 'local' ? { prepareWorkspace: (ticket: Ticket, agent: Agent) => nodes.prepare(agent, ticket.execution!.directory, config.nodeId, this.lifetime.signal) } : {}),
    })
    const sources = new SourceRegistry(() => this.store.settings())
    this.channel = new RelayChannel(this.store, config.id, platform, toWss)
    sources.register(githubKind)
    sources.register({ kind: 'relay', title: { en: 'Relay', zh: 'Relay' }, description: { en: 'Explicit platform inputs', zh: '平台显式输入' },
      schema: z.object({}).strict(), fields: [], health: [],
      channel: { send: (_context, message) => this.channel.send(message), link: () => ({ url: '', label: { en: 'Relay', zh: 'Relay' } }) },
      find: query => ({ threads: query.startsWith('relay:') ? [query] : [], terms: [query] }) })
    this.outbox = new Outbox({ store: this.store, effects: this.effects, sources, commands, paused: () => this.closing,
      validate: message => {
        if (this.store.get(record(`relay:legacy-unsent-receipt:${message.id}`))) throw new RelayError(409, 'historical_reply_retired', '旧版未投递通知已撤回；请根据当前任务状态回复，不补发历史通知。')

      } })
    retireLegacyReceipts(this.store, this.effects, this.outbox)
    const links = { store: this.store, links: new TextCache(4_000_000), commands, sources, lifetime: this.lifetime.signal }
    const assessor = this.assessor = new MasterAssessor({ get engine() { return project.engine }, commands,
      get deployment(): never { throw new RelayError(409, 'inferred_disabled', 'Relay 不启用推断接单。') },
      effects: this.effects, settings: () => this.store.settings(), paused: () => this.closing, threadContext: () => undefined,
      deliver: async (id, text) => { await this.ensureRouter(); await this.sessions.prompt(this.masterId, id, text, 'steer') },
      candidateCard: candidate => candidateCard(links, candidate),
    })
    const policy: Policy = { version: 'relay-explicit-v1', paused: false, evalTimeoutMs: 300_000,
      gate: trigger => trigger.human && trigger.addressed === 'direct' && trigger.meta.explicit === true
        ? { admissible: true, strength: 'explicit', basis: { via: 'addressed', addressed: 'direct', sender: trigger.actor.id } }
        : { admissible: false, reason: 'Explicit user input is required' },
      revalidate: mandate => mandate.strength === 'explicit', admitsInferred: () => false,
    }
    this.engine = new Engine({ repo: this.store, policy: () => policy,
      scope: { scope: input => input.source === 'relay' || input.source === 'github' && !!config.github
        ? { listened: true, observed: false } : { listened: false, reason: 'Source not enabled' } },
      assessor, executor: this.executor, prepareTicket: (ticket, outcome) => { this.admission.assertTicket(ticket.id,ticket.origin.triggerId); return this.executor.prepare(ticket, outcome) },
      outbox: this.outbox,
      emit: event => {
        this.resourceChanged()
        const notice = this.quiet ? undefined : eventNotice(event, id => this.store.tickets.get(id))
        if (notice) this.sessions.notify(...notice)
        if (!this.quiet && (event.type === 'trigger.received' || event.type === 'ticket.resumed' || event.type === 'trigger.followup')) {
          const notice = followupNotice(this.store, sources, event.data.triggerId)
          if (notice) this.sessions.relay(notice.id, notice.text)
        }
      },
    })
    this.passes = new Passes({ engine: this.engine, effects: this.effects, health: this.health.claim('passes'),
      lifetime: this.lifetime.signal, configured: () => true, closing: () => this.closing })
    const githubContext = sourceContextOf({ store: this.store, commands, sources,
      get deployment() { return project.github.setup() }, ready: Promise.resolve(), configured: () => true,
      engine: { bindThread: (id, thread) => { this.engine.followForContext(id, thread); return this.store.tickets.get(id)! }, threadClosed: () => {} }, outbox: this.outbox,
      receive: trigger => this.passes.receive(trigger),
    }, githubKind)
    this.github.context = githubContext
    this.github.context.config = <C extends Record<string, unknown>>() => config.github ? githubKind.schema.parse(config.github) as unknown as C : undefined
    this.deployments = new Deployments(platform, config.id, this.store, this.effects, this.engine, this.planning)
    this.disposeListeners.push(ctx.on('agent/created', async ({ agent }) => { this.guard(agent) }),
      ctx.on('agent/disposed', ({ agent }) => { this.guards.get(agent)?.(); this.guards.delete(agent) }))
    this.disposeListeners.push(ctx.on('session/event',(session,event)=>{
      if(!publicEvents([event]).length && event.type !== 'turn/start')return
      const ticket=ticketOfSession(session.id)
      if(session.id===this.masterId||ticket&&this.store.tickets.get(ticket))this.resourceChanged()
      else if(session.header.parentSession)void this.inspection(session.id).then(()=>this.resourceChanged()).catch(()=>{})
    }))
    this.sessions.install()
    this.disposeListeners.push(ctx.on('agent/status', ({ agent, status }) => {
      const id = ticketOfSession(agent.id), pause = id ? this.pauseState(id) : undefined
      if (id && pause?.state === 'responding' && status === 'idle') this.store.set(record<TaskPause>(`relay:pause:${id}`), { ...pause, state: 'paused' })
    }))
    this.executor.install()
    this.disposeListeners.push(ctx.on('agent/pre-step', async ({ agent }, next) => {
      let current: Agent | undefined = agent
      for (let depth = 0; current && depth < 32; depth++) {
        const id = ticketOfSession(current.id)
        if (id && this.isPaused(id)) return { kind: 'reject' }
        current = current.session.header.parentSession ? this.ctx.agents.get(current.session.header.parentSession) : undefined
      }
      return next()
    }))
    // Retain historical question rows, but move any still pending request to
    // the upstream attention owner. No second question lifecycle remains live.
    const migration = record<boolean>('relay:attention-migrated-v1')
    if (!this.store.get(migration)) this.store.atomic(() => {
      for (const ticket of this.store.tickets.open()) {
        const questions = this.store.keys(`relay:question:${ticket.id}:`).flatMap(name => this.store.get(record<Question>(name)) ?? []).filter(question => !question.answer)
        if (!ticket.attention && questions.length) this.engine.report(ticket.id, {
          state: 'progress', summary: latestReport(ticket)?.summary ?? '等待局部问题回答。',
          question: questions.map(question => question.question).join('\n'),
        })
      }
      this.store.set(migration, true)
    })
  }

  private guard(agent: Agent): void {
    let current: Agent | undefined = agent
    for (let depth = 0; current && depth < 32; depth++) {
      const ticketId = ticketOfSession(current.id)
      if (ticketId && this.store.tickets.get(ticketId)) {
        const admittedPlans = new Map<symbol, Plan | undefined>()
        const disposeGuard = agent.ctx.tools.guard(execution => {
          if (this.closing) return '项目运行时正在关闭，不能执行新工具。'
          if (this.isPaused(ticketId)) return '任务已由成员暂停；新的有效用户输入到达前不能执行。'
          if (this.pauseState(ticketId)?.state === 'responding' && execution.name !== 'relay_continue') {
            const reason = this.planning.investigationGuard(execution.name, execution.arguments)
            if (reason) return '本轮先响应暂停后的新问题；只有用户要求继续实施时才调用 relay_continue。'
          }
          const reason = this.planning.guard(ticketId, execution.name, execution.arguments)
          if (!reason && !admittedPlans.has(execution.token)) admittedPlans.set(execution.token, this.planning.get(ticketId))
          return reason
        })
        const disposeFacts = agent.ctx.on('tools/result', (execution, result) => {
          if (execution.agent === agent) {
            recordToolFact(this.store, ticketId, admittedPlans.get(execution.token), execution, result)
            admittedPlans.delete(execution.token)
          }
        })
        this.guards.set(agent, () => { disposeGuard(); disposeFacts() })
        return
      }
      if (current.id === this.masterId) {
        const allow = new Set(['orchestrator_read', 'orchestrator_route', 'orchestrator_ticket_note', 'orchestrator_ticket_request_status', 'orchestrator_reply', 'relay_wiki_info', 'relay_wiki_search', 'relay_wiki_read', 'relay_discussion_read','relay_attachment_read','relay_nodes','relay_node_read'])
        this.guards.set(agent, agent.ctx.tools.guard(execution => !this.closing && allow.has(execution.name) ? undefined : '项目 Router 仅在项目有效时路由和读取项目记录。'))
        return
      }
      current = current.session.header.parentSession ? this.ctx.agents.get(current.session.header.parentSession) : undefined
    }
  }

  private tools(agent: Agent, ticket?: Ticket): Tool[] {
    const nodeFiles=nodeFileTools(this.ctx,this.nodes,async id=>{await this.admission.refresh();return this.admission.readable(id)})
    const attachments=mediaTools(this.ctx,agent,id=>{const media=mediaFor(this.ctx);if(!media.allowedProjects(id).includes(this.config.id))throw new RelayError(404,'media_not_found','附件不属于本项目。');return media.owner(id)!})
    if (!ticket) return [
      ...nodeFiles,
      ...attachments.filter(tool=>tool.name==='relay_attachment_read'),
      ...discussionTools(this.platform, this.config.id),
      ...wikiTools(this.platform, this.config.id),
      readTool('沿项目任务、来源和会话引用分页读取正文；project/resources 返回项目说明和多个仓库、目录与资料引用。', false,
        (resource, offset, limit, signal) => readResource(this.resources, resource, offset, limit, undefined, signal)),
      (() => { const route = routeTool({ context: this.ctx, engine: this.engine, store: this.store,
        quietly: run => { this.quiet++; try { return run() } finally { this.quiet-- } }, requestPass: () => this.passes.request() });
        return { ...route, execute: async (args: any, signal: AbortSignal) => { await this.admission.refresh(); return route.execute(args, signal) } } })(),
      ...coordinationTools({ engine: this.engine, store: this.store, requestPass: () => this.passes.request(), sendReplies: () => this.outbox.sent() }).map(definition => definition.name === 'orchestrator_reply' && definition.schema instanceof z.ZodObject ? {
        ...definition, description: 'Reply to the person through the original source. Answer fully at the requested depth; Web has no IM word limit. The IM transport summarizes unsolicited updates and links to the complete record.',
        schema: definition.schema.extend({ text: z.string().min(1), notification_summary:z.string().min(1).optional().describe('主动 IM 结果的一段简报，保留交付位置、失败和重要限制；完整正文仍放 text。直接详细问答不需要摘要。') }),
        execute: async (args: any) => {
          const result = this.engine.reply({ purpose: args.purpose, text: args.text, ...(args.trigger_id ? {triggerId:args.trigger_id}:{}), ...(args.ticket_id?{ticketId:args.ticket_id}:{}), ...(args.human_action?{question:args.human_action}:{}) })
          if(!this.store.get(record(`relay:reply-purpose:${result.id}`)))this.store.set(record(`relay:reply-purpose:${result.id}`), {purpose:args.purpose,summary:args.purpose==='result'?args.notification_summary:undefined})
          await this.outbox.sent()
          return {status:this.store.replyStatus(result.id)??result.status}
        },
      } : definition),
    ]
    const ordinary = [...nodeFiles,...attachments, ...discussionTools(this.platform, this.config.id), ...executorTools({ engine: this.engine, store: this.store, sessions: this.sessions, resources: this.resources,
      github: this.github.context, claimGithubPull: pull => {
        const refused = this.github.claim(ticket.id, pull)
        if (!refused) this.engine.followForContext(ticket.id, { source: 'github', id: String(pull.number) })
        return refused
      },
      sendReplies: () => this.outbox.sent() }, ticket)]
    const guarded = ordinary.map(definition => {
      if (definition.name !== 'orchestrator_report' || !(definition.schema instanceof z.ZodObject)) return definition
      return tool({ ...definition, schema: definition.schema.extend({ evidence: EvidenceSchema.optional(),
        code_directory: z.string().startsWith('/').optional().describe('代码交付所用的任务内 Git 工作目录；完成时保存实际 HEAD 与未提交状态，PR 交付必须提供。') }),
        execute: async (args, signal) => {
          const { evidence: rawEvidence, code_directory, ...report } = args
          const plan = this.planning.get(ticket.id)
          if (report.pr_number != null && !plan?.pullRequestTarget) throw new RelayError(409, 'github_target_required', '请先在方案中声明 PR 交付目标。')
          const evidence = report.state === 'ready' ? validateEvidence(this.store, ticket.id, plan, rawEvidence) : undefined
          const pull = report.state === 'ready' && plan?.pullRequestTarget
            ? await this.github.verify(ticket.id, plan, typeof report.pr_number === 'number' ? report.pr_number : undefined, typeof code_directory === 'string' ? code_directory : undefined, signal) : undefined
          if (evidence?.deliveries.length && plan) await this.deployments.verifyCompletion(ticket.id, plan, evidence.deliveries, signal)
          // Code deliveries may name their worktree, or use the task root when
          // it is itself a repository. Verify its relation to the plan baseline.
          // Missing/unavailable code is unknown; it is not a new completion gate.
          let code = evidence && plan?.codeBase
            ? await this.completionCode(ticket.id, plan, typeof code_directory === 'string' ? code_directory : undefined, signal)
            : undefined
          if (pull && (code?.dirty || code?.candidateCommit !== pull.head)) code = undefined
          // Persist evidence first: a crash must never leave a completed Ticket
          // whose completion basis was only in memory. Rejected reports do not
          // complete the Ticket; their facts remain available for correction.
          if (evidence && this.planning.get(ticket.id)?.version !== evidence.planVersion) throw new RelayError(409, 'stale_plan', '完成核对期间方案已变化。')
          if (pull) this.engine.followForContext(ticket.id, { source: 'github', id: String(pull.number) })
          if (evidence) this.store.set(record(`relay:evidence:${ticket.id}`), { ...evidence, ...(pull ? { pull } : {}), ...(code ? { code } : {}) })
          // The verified snapshot is used in the same turn as the core report;
          // don't make a second async PR read between validation and commit.
          return definition.execute(pull ? { ...report, pr_number: undefined } : report, signal)
        } })
    })
    return [...guarded, ...this.github.tools(ticket.id), ...wikiTools(this.platform, this.config.id), ...this.deployments.tools(ticket.id),
      tool({ name: 'relay_continue', description: '仅当暂停后的最新用户输入明确要求继续实施或转向执行时调用。解释、状态追问不恢复实施；原方案及操作批准仍有效。',
        schema: z.object({}).strict(), execute: async () => {
          const pause = this.pauseState(ticket.id)
          if (!pause || pause.state !== 'responding' || !pause.wakeInput || !this.store.triggers.get(key('relay', this.config.id, pause.wakeInput))) throw new RelayError(409, 'fresh_user_input_required', '继续须有暂停后本轮的新用户输入。')
          this.store.atomic(() => {
            const current = this.store.tickets.get(ticket.id)!
            current.undelivered = [...new Set([...current.undelivered, ...pause.parked])]
            this.store.tickets.save(current)
            this.store.delete(record(`relay:pause:${ticket.id}`))
            const assignment = current.assignments.at(-1)
            if (assignment) this.executor.deliver(current, assignment)
          })
          return { resumed: true, plan: this.planning.get(ticket.id) }
        } }),
      ...nodeAccessTools(this.platform, this.config.id, ticket.id, this.store, this.planning),
      ...projectTools(this.platform, this.config.id, ticket.id, this.planning),
      tool({ name: 'relay_plan', description: '提交待人工批准的初始或变更方案；新版本会使旧批准失效。', schema: PlanSchema,
        execute: async args => {
          if (args.pullRequestTarget && args.pullRequestTarget.repository.toLowerCase() !== this.config.github?.repository.toLowerCase()) {
            throw new RelayError(409, 'github_target_unconfigured', '方案 PR 仓库须与当前项目 GitHub 配置一致。')
          }
          let codeBase = this.planning.get(ticket.id)?.codeBase
          if (!codeBase && this.config.sourceDirectory) {
            const fs = this.ctx.agentPresets.serviceFor(agent, 'fs') ?? (this.config.nodeId === 'local' ? this.ctx.fs : undefined)
            const subprocess = this.ctx.agentPresets.serviceFor(agent, 'subprocess') ?? (this.config.nodeId === 'local' ? this.ctx.subprocess : undefined)
            if (!fs || !subprocess) throw new RelayError(503, 'node_unavailable', '无法读取任务节点的代码来源。')
            codeBase = await sourceCodeBase(fs, subprocess, this.config.sourceDirectory, AbortSignal.any([this.lifetime.signal, AbortSignal.timeout(30_000)]))
          }
          return { plan: this.planning.propose(ticket.id, args, codeBase), state: 'awaiting_approval' }
        } }),
      tool({ name: 'relay_progress', description: '记录面向用户的进展、已知事实或局部阻塞。',
        schema: z.object({ text: z.string().min(1) }).strict(),
        execute: async ({ text }) => { this.engine.report(ticket.id, { state: 'progress', summary: text }); return { recorded: true } } }),
      tool({ name: 'relay_evidence', description: '读取本任务实际调用及退出事实，包含调查阶段和失败结果。完成报告可引用这些调用，也可引用原始来源和产物；工具成功本身不代表目标已达成。',
        schema: z.object({}).strict(), execute: async () => ({ plan: this.planning.get(ticket.id), facts: toolFacts(this.store, ticket.id) }) }),
    ]
  }

  private openingRouter?: Promise<Agent>
  ensureRouter(): Promise<Agent> {
    // A first page, a second tab and the first delivery can arrive together.
    // Only share the in-flight operation, never a stale Agent or a failure.
    return this.openingRouter ??= this.openRouter().finally(() => { this.openingRouter = undefined })
  }
  private async openRouter(): Promise<Agent> {
    const directory = this.config.nodeId === 'local' ? this.config.directory : join(this.stateDir, 'router')
    mkdirSync(directory, { recursive: true })
    return this.sessions.ensure(this.masterId, directory, `${this.config.name} · Router`, 'orchestrator')
  }
  start(): void {
    this.executor.resume(); this.passes.start(); this.passes.request(); this.effects.start()
    this.githubWatching ??= watchGithub(this.github.context, this.lifetime.signal, true)
      .catch(error => { if (!this.closing) this.github.context.report('github', { state: 'error', detail: String(error) }) })
  }
  busy(): boolean { return [...this.guards.keys()].some(agent => agent.status === 'running') }
  private resourceChanged() {
    if(this.platform&&!this.closing)this.effects.enqueue('productUpdate',this.config.id,{changeId:randomUUID()})
  }
  assertOpen(): void {
    if (this.closing) throw new RelayError(409, 'project_closing', '项目正在关闭，不能接受新操作。')
  }
  holdForDeletion(): void { this.closing = true }
  beginDeletion(): { ticketId: string; nodeId: string; state: 'unknown'; at: string }[] {
    const prefix = 'relay:execution-stop:'
    const unresolved = this.store.keys(prefix).map(key => ({
      ticketId: key.slice(prefix.length), stop: this.store.get(record<ExecutionStop>(key)),
    })).filter(item => item.stop?.state !== 'stopped')
    if (this.busy() || this.github.pending() || this.store.tickets.active().length || this.store.threads.active().length ||
      [...this.guards.keys()].some(agent => runningJobs(agent.ctx, agent.id).length) ||
      unresolved.some(item => item.stop?.state !== 'unknown' || !this.store.tickets.get(item.ticketId)?.ended)) {
      throw new RelayError(409, 'project_busy', '项目仍有待处理、执行中或未核对的工作，请先停止并核对。')
    }
    // Synchronous with registry tombstoning: late WSS deliveries cannot pass
    // receive(), and queued effects cannot start another model turn.
    this.closing = true
    this.quiet++
    try { for (const ticket of this.store.tickets.open()) this.engine.stopTicket(ticket.id, 'Project deleted by owner') }
    finally { this.quiet-- }
    // An already-ended ticket may retain an unknown remote stop receipt. The
    // deletion tombstone retains that fact; it is never rewritten as stopped.
    return unresolved.map(item => ({ ticketId: item.ticketId, nodeId: this.config.nodeId, state: 'unknown', at: item.stop!.at }))
  }
  static async validateModels(ctx: Context, value: ProjectConfig): Promise<void> {
    try { await Promise.all([value.routerModel, value.workerModel].map(model => model ? resolveRoleModel(ctx, model) : Promise.resolve())) }
    catch (error) { throw new RelayError(400, 'model_unavailable', `模型配置不可用：${String(error)}`) }
  }
  validateDefaults(value: ProjectConfig): void {
    const { routerModel: _oldRouter, workerModel: _oldWorker, github: oldGithub, ...bound } = this.config
    const { routerModel: _router, workerModel: _worker, github, ...next } = value
    if (JSON.stringify(bound) !== JSON.stringify(next)) throw new RelayError(409, 'project_active', '节点、目录及成员绑定变更需要先完成项目运行切换。')
    if (JSON.stringify(oldGithub ?? null) !== JSON.stringify(github ?? null) && (this.store.tickets.open().length || this.github.pending())) {
      throw new RelayError(409, 'github_active', '仍有活动任务或未核对的 GitHub 操作，不能更换仓库或执行账号入口。')
    }
  }
  updateDefaults(value: ProjectConfig): void {
    this.assertOpen()
    const settings = this.store.settings()
    this.store.atomic(() => {
      this.store.set(record<ProjectConfig>('relay:project'), value)
      this.store.saveSettings({ ...settings, eval: { ...settings.eval, model: value.routerModel }, executor: { ...settings.executor, model: value.workerModel } })
    })
    Object.assign(this.config, { routerModel: value.routerModel, workerModel: value.workerModel, github: value.github })
    this.prompts.githubEnabled = !!value.github
  }
  receive(input: Input, actor: Actor, planDecision = false) {
    this.assertOpen()
    if(input.targetInputId&&!input.ticketId){
      const name=record<PendingDiscussion>(`relay:pending-discussion:${input.id}`),prior=this.store.get(name),value={input,actor,acceptedAt:new Date().toISOString()}
      if(prior&&JSON.stringify({input:prior.input,actor:prior.actor})!==JSON.stringify({input,actor}))throw new RelayError(409,'input_id_conflict','同一讨论输入标识已有不同内容。')
      if(!prior)this.store.atomic(()=>{this.store.set(name,value);this.effects.enqueue('discussion',input.id,value)})
      return {id:key('relay',this.config.id,input.id),result:'waiting_worker'}
    }
    const id = key('relay', this.config.id, input.id)
    const prior = this.store.triggers.get(id)
    if (!prior && !input.ticketId) this.admission.assertNewWork()
    if (prior && ((prior.meta.originalText ?? prior.text) !== input.text || prior.actor.id !== actor.id || prior.meta.requestThread !== input.threadId ||
      prior.meta.channel !== input.source || JSON.stringify(prior.meta.attachments??[])!==JSON.stringify(input.attachments??[]) || prior.meta.targetTicket !== input.ticketId)) {
      throw new RelayError(409, 'input_id_conflict', '同一输入标识不能对应不同内容、作者或来源。')
    }
    if (input.ticketId && (!this.store.tickets.get(input.ticketId) ||
      !this.store.threads.get(`relay:${input.threadId}`)?.subscriptions.includes(input.ticketId))) {
      throw new RelayError(409, 'thread_mismatch', '此讨论不属于指定任务，请刷新任务来源。')
    }
    const pause = input.ticketId ? this.pauseState(input.ticketId) : undefined
    if (!prior && pause && (pause.state === 'stopping' || pause.state === 'unknown')) throw new RelayError(409, 'pause_unsettled', '暂停尚未确认，等待原运行收束后再输入。')
    const media = input.attachments?.length ? mediaFor(this.ctx) : undefined
    const attachmentRefs = input.attachments?.length ? media!.references(actor.id,input.attachments) : []
    const inputText = input.text + (attachmentRefs.length ? '\n\n用户附加文件：\n' + attachmentRefs.map(ref=>`${ref.name}: id=${ref.id} (${ref.type})；使用 relay_attachment_read 阅读，必要时经 relay_attachment_save 写入当前节点。`).join('\n') : '')
    const trigger: Trigger = { id, source: 'relay', threads: [{ source: 'relay', id: input.threadId }],
      actor: { source: 'relay', id: actor.id }, human: true, addressed: 'direct', at: new Date().toISOString(), text: inputText,
      channel: { source: 'relay', thread: input.threadId, address: { actorId: actor.id, entry: input.source, inputId: input.id, ...(input.originSessionId ? { sessionId: input.originSessionId } : {}) } },
      meta: { ...(planDecision ? { planDecision: true } : {}), attachments: input.attachments??[], originalText: input.text, explicit: true, requestThread: input.threadId, channel: input.source, ...(input.ticketId ? { targetTicket: input.ticketId } : {}) },
    }
    const result = this.store.atomic(() => {
      if (!prior && pause) {
        const current = this.store.tickets.get(input.ticketId!)!
        const parked = pause.state === 'responding' ? pause.parked : [...new Set([...pause.parked, ...current.undelivered])]
        if (pause.state !== 'responding') { current.undelivered = []; this.store.tickets.save(current) }
        this.store.set(record<TaskPause>(`relay:pause:${input.ticketId}`), { ...pause, parked, state: 'responding', wakeInput: input.id })
      }
      return this.passes.receive(prior ?? trigger)
    })
    return { id, result }
  }
  inputReceipts(ids: string[]): (InputReceipt & { inputId: string })[] {
    return ids.map(id=>{
      const receipt={...inputReceipt(this.store,key('relay',this.config.id,id)),inputId:id}
      if(receipt.state!=='unknown')return receipt
      const pending=this.store.get(record<PendingDiscussion>(`relay:pending-discussion:${id}`))
      if(!pending)return receipt
      if(pending.error)return {...receipt,state:'failed',reason:pending.error}
      const origin=inputReceipt(this.store,key('relay',this.config.id,pending.input.targetInputId!))
      return {...receipt,state:origin.state==='failed'?'failed':'waiting_worker',reason:origin.reason,ticketId:origin.ticketId}
    })
  }
  list() { return this.store.tickets.list().map(ticket => ({ ...ticket, engine: 'superagent', plan: this.planning.get(ticket.id), report: latestReport(ticket), nodeId: this.config.nodeId,
    primaryTriggerIds: [...new Set([ticket.origin.triggerId,...ticket.origin.triggerIds])].filter(id=>primaryTicket(this.store,id)?.id===ticket.id),
    queue: this.directories?.view(this.config.id,ticket.id),
    pause: this.pauseState(ticket.id),
    threadId: this.store.triggers.get(ticket.origin.triggerId)?.meta.requestThread,
    sessionId: workerSessionId(ticket.id),
    executionStop: ticket.ended ? this.store.get(record<ExecutionStop>(`relay:execution-stop:${ticket.id}`)) : undefined,
    planDecision: this.store.get(record(`relay:approval:${ticket.id}:${this.planning.get(ticket.id)?.version}`)),
    completion: this.store.get(record(`relay:evidence:${ticket.id}`)),
    github: this.github.view(ticket.id),
    replies: this.channel.messages(ticket.id),
    // Answered legacy rows are read-only history, not a second active question
    // owner. Keeping them preserves the source of past human decisions.
    questions: [...this.store.keys(`relay:question:${ticket.id}:`).flatMap(name => this.store.get(record<Question>(name)) ?? []).filter(question => !!question.answer),
      ...ticket.attention ? [{ id: ticket.attention.id, question: ticket.attention.question, affectedSteps: [],
        answer: this.store.get(record(`relay:attention-answer:${ticket.id}:${ticket.attention.id}`)) }] : []] })) }
  pauseState(id: string) { return this.store.get(record<TaskPause>(`relay:pause:${id}`)) }

  private async ordinaryDirectory() {
    const preset=this.config.nodeId==='local'?'dsh-superagent-worker':this.nodes.preset(this.config.nodeId)
    await using lease=await this.ctx.agentPresets.acquireScope(preset)
    const scope=createScope(this.ctx,{}, {parent:lease.key})
    try {
      const fs=this.ctx.agentPresets.serviceFor(scope,'fs') ?? (this.config.nodeId==='local'?this.ctx.fs:undefined)
      if(!fs)throw new RelayError(503,'directory_unavailable','无法核对执行节点的真实目录。')
      const signal=AbortSignal.any([this.lifetime.signal,AbortSignal.timeout(20_000)])
      const root=await fs.resolve(this.config.sourceDirectory??this.config.directory,{signal})
      const marker=await fs.resolve('.git',{cwd:fs.processPath(root),signal})
      if(await fs.stat(marker,signal))return undefined // Original independent Git task workspaces.
      return {key:JSON.stringify([this.config.nodeId,root.targetKey]),directory:fs.processPath(root)}
    } finally { await scope.dispose() }
  }
  private async directorySettled(id:string):Promise<boolean> {
    const stop=this.store.get(record<ExecutionStop>(`relay:execution-stop:${id}`))
    if(stop && stop.state!=='stopped')return false
    const agent=this.ctx.agents.get(workerSessionId(id) as SessionId)
    if(!agent)return stop?.state==='stopped'
    if(agent.status!=='idle'||runningJobs(agent.ctx,agent.id).length)return false
    if(await sessionTreePending(this.ctx,agent.id))return false
    if(!this.isPaused(id) && (this.effects.pending('delivery',id)||this.store.tickets.get(id)?.assignments.some(a=>this.effects.pending('launch',a.id))))return false
    return agent.status==='idle' && !runningJobs(agent.ctx,agent.id).length
  }
  isPaused(id: string) { const value = this.pauseState(id); return !!value && value.state !== 'responding' }
  stopTicket(id: string, actor: Actor): Ticket {
    this.assertOpen()
    return this.store.atomic(() => {
      const prior = this.store.tickets.get(id)
      // Preserve the original end and actor when a response is lost or a
      // different member repeats an already completed stop.
      if (prior?.ended) {
        // A stop whose confirmation was lost (restart, unreachable node) stays
        // "unknown" forever otherwise, which keeps the directory queue and any
        // node-share exit waiting on this ticket. Repeating the stop re-runs
        // the same confirmation; the ticket's end and its actor are untouched.
        if (this.store.get(record<ExecutionStop>(`relay:execution-stop:${id}`))?.state === 'unknown') this.executor.pauseTicket(id)
        return prior
      }
      const pending = prior?.assignments.some(assignment => assignment.state !== 'ended')
      const ticket = this.engine.stopTicket(id, `Stopped by ${actor.id}`)
      const fact = record<ExecutionStop>(`relay:execution-stop:${id}`), previous = this.store.get(fact)
      this.store.set(fact, { ...previous, state: pending ? 'stopping' : previous?.state ?? 'stopped', at: ticket.ended!.at,
        actorId: actor.id, endedAt: ticket.ended!.at })
      // Original executor afterCommit callbacks confirm active work stopping;
      // without any live assignment, preserve an earlier unconfirmed stop.
      return ticket
    })
  }
  pause(id: string, actor: Actor) {
    const ticket = this.store.tickets.get(id)
    if (!ticket || ticket.ended) throw new RelayError(409, 'task_ended', '任务已结束或不存在。')
    const previous = this.pauseState(id)
    if (previous && previous.state !== 'responding') {
      if (previous.state === 'unknown') this.executor.pauseTicket(id)
      return this.pauseState(id)!
    }
    // Pausing again while answering a wake-up must keep what the first pause set aside.
    const value: TaskPause = { state: 'stopping', actorId: actor.id, at: new Date().toISOString(), parked: [...(previous?.parked ?? []), ...ticket.undelivered] }
    this.store.atomic(() => { this.store.set(record<TaskPause>(`relay:pause:${id}`), value); ticket.undelivered = []; this.store.tickets.save(ticket) })
    this.executor.pauseTicket(id); return value
  }
  decidePlan(ticketId: string, version: number, decision: 'approve' | 'reject', actor: Actor, approvalId: string) {
    const ticket = this.store.tickets.get(ticketId)
    if (!ticket || ticket.ended) throw new RelayError(409, 'task_ended', '任务已结束或不存在。')
    return this.store.atomic(() => {
      const plan = this.planning.get(ticketId)
      if (!plan || plan.version !== version) throw new RelayError(409, 'stale_plan', '方案版本已变化。')
      const fact = record<{ id: string; actorId: string; decision: string; version: number }>(`relay:approval:${ticketId}:${version}`)
      const prior = this.store.get(fact)
      if (prior) {
        if (prior.decision !== decision || prior.id !== approvalId || prior.actorId !== actor.id) {
          throw new RelayError(409, 'approval_conflict', '此版本已有不同的人工决定。')
        }
        return { plan: this.planning.get(ticketId), reused: true }
      }
      const value = decision === 'approve' ? this.planning.approve(ticketId, version, actor) : plan
      this.store.set(fact, { id: approvalId, actorId: actor.id, decision, version })
      const text = decision === 'approve' ? `Relay 平台已记录人工批准，方案版本 ${version}。仅按该目标、范围和交付条件继续。` : `人工拒绝了方案版本 ${version}。保持调查权限，修订方案后再次等待批准。`
      // DSH deliberately holds ordinary notes after a blocked report. A
      // versioned human decision belongs to this ticket only. Do not wake a
      // separately paused ticket or let the decision enter project routing.
      if (waitsForPerson(ticket) && !this.pauseState(ticketId)) {
        const origin = this.store.triggers.get(ticket.origin.triggerId)
        const threadId = origin?.meta.requestThread
        if (!origin || origin.source !== 'relay' || typeof threadId !== 'string') {
          throw new RelayError(409, 'decision_source_missing', '未找到方案对应的原始讨论，无法送达决定。')
        }
        this.receive({ id: key('plan-decision', ticketId, approvalId), threadId, ticketId,
          explicit: true, source: 'web', text }, actor, true)
      } else {
        this.engine.note(ticketId, text)
      }
      return { plan: value, reused: false }
    })
  }
  answer(ticketId: string, questionId: string, text: string, actor: Actor, source: 'web' | 'im' = 'web', inputId = key('answer', ticketId, questionId)) {
    return this.store.atomic(() => {
      const name = record<{ text: string; actorId: string; at: string }>(`relay:attention-answer:${ticketId}:${questionId}`)
      const previous = this.store.get(name)
      if (previous) {
        if (previous.text === text && previous.actorId === actor.id) return { answer: previous, reused: true }
        throw new RelayError(409, 'question_answered', '此问题已有有效回答，请通过任务输入补充新要求。')
      }
      const ticket = this.store.tickets.get(ticketId)
      if (!ticket || ticket.ended) throw new RelayError(409, 'task_ended', '任务已结束或不存在。')
      const question = ticket.attention
      if (!question || question.id !== questionId) throw new RelayError(409, 'question_replaced', '问题已更新或撤回，请查看当前问题。')
      const trigger = this.store.triggers.get(question.triggerId ?? ticket.origin.triggerId)
      if (!trigger || typeof trigger.meta.requestThread !== 'string') throw new RelayError(409, 'question_source_missing', '无法定位问题的原始讨论。')
      const answered = { text, actorId: actor.id, at: new Date().toISOString() }
      this.store.set(name, answered)
      this.receive({ id: inputId, threadId: trigger.meta.requestThread, ticketId,
        explicit: true, source, text: `回答问题（${question.question}）：${text}` }, actor)
      return { answer: answered, reused: false }
    })
  }
  private async inspection(sessionId: string) {
    let current: string | undefined = sessionId
    let inspection: Awaited<ReturnType<typeof this.ctx.sessionController.inspect>> | undefined
    for (let depth = 0; current && depth < 32; depth++) {
      let parent
      try { parent = await this.ctx.sessionController.inspect(current as SessionId) }
      catch { break }
      inspection ??= parent
      const ticketId = ticketOfSession(current)
      if (current === this.masterId || ticketId && this.store.tickets.get(ticketId)) {
        return { inspection, ticketId }
      }
      current = parent.meta.parentSession
    }
    throw new RelayError(404, 'session_not_found', '会话不存在。')
  }
  async sessionAccess(sessionId:string){
    let current:string|undefined=sessionId
    for(let depth=0;current&&depth<32;depth++){
      const ticketId=ticketOfSession(current)
      if(current===this.masterId||ticketId&&this.store.tickets.get(ticketId))return {ticketId}
      current=(await this.ctx.sessionPersistence.stat(current as SessionId))?.header.parentSession
    }
    throw new RelayError(404,'session_not_found','会话不存在。')
  }
  async inspect(sessionId: string, after = -1, limit = 100) {
    const {ticketId}=await this.sessionAccess(sessionId)
    if (sessionId === this.masterId && this.openingRouter) await this.openingRouter
    const meta=await this.ctx.sessionPersistence.stat(sessionId as SessionId)
    const page=meta?await projectSessionPage(this.ctx, this.masterId, sessionId, after, limit):{events:[],hasMore:false,nextAfter:after}
    const calls = new Set(page.events.flatMap(event => 'callId' in event.data ? [event.data.callId] : []))
    return { sessionId, parentSessionId: meta?.header.parentSession, running:this.ctx.agents.get(sessionId as SessionId)?.status==='running', model: meta?await sessionModel(this.ctx, sessionId):{lastUsed:null,next:(await this.ctx.sessionController.modelCatalog()).default},
      projections: meta ? await sessionProjections(this.ctx, sessionId) : undefined,
      children: meta?await sessionChildren(this.ctx, sessionId):[], ...page,
      facts: ticketId ? toolFacts(this.store, ticketId).filter(fact => fact.sessionId === sessionId && calls.has(fact.callId)) : [] }
  }
  async requireSelectableSession(sessionId: string) {
    const { inspection, ticketId } = await this.inspection(sessionId)
    if (inspection.meta.parentSession) throw new RelayError(409, 'child_model_owned', '子会话模型由所属 Worker 管理。')
    if (ticketId && this.store.tickets.get(ticketId)?.ended?.by === 'human') {
      throw new RelayError(409, 'task_stopped', '任务已终止。要继续，请在项目里新建一件事项。')
    }
  }
  async eventText(sessionId: string, seq: number, offset: number, limit: number) {
    await this.sessionAccess(sessionId)
    return sessionEventText(this.ctx,sessionId,seq,offset,limit)
  }
  async files(ticketId: string, path: string, offset: number, version: string | undefined, download: boolean) {
    return this.readTaskScope(ticketId, async (ctx, fs, sessionId, directory) => ({ nodeId: this.config.nodeId,
      ...await taskFiles(fs, ctx.extend({ fs }).workspaceFiles, sessionId, directory, path, offset, version, download, AbortSignal.timeout(30_000)) }))
  }
  async code(ticketId: string, path: string) {
    if (!this.store.tickets.get(ticketId)) throw new RelayError(404, 'task_not_found', '任务不存在。')
    const plan = this.planning.get(ticketId)
    if (!plan?.codeBase) throw new RelayError(409, 'code_base_unavailable', '此任务尚无方案绑定的代码来源版本。')
    return this.readTaskScope(ticketId, async (ctx, fs, _sessionId, directory) => {
      const subprocess = this.ctx.agentPresets.serviceFor({ ctx }, 'subprocess') ?? (this.config.nodeId === 'local' ? this.ctx.subprocess : undefined)
      if (!subprocess) throw new RelayError(503, 'node_unavailable', '无法读取任务节点的代码版本。')
      const signal = AbortSignal.any([this.lifetime.signal, AbortSignal.timeout(30_000)])
      const { target } = await taskPath(fs, directory, path, signal)
      const cwd = fs.processPath(target)
      await requireWorktree(fs, subprocess, cwd, signal)
      return { taskId: ticketId, projectId: this.config.id, nodeId: this.config.nodeId, directory: cwd,
        baseCommit: plan.codeBase!.commit, candidateCommit: await codeCommit(subprocess, cwd, signal), planVersion: plan.version }
    })
  }
  private async completionCode(ticketId: string, plan: Plan, directory: string | undefined, signal: AbortSignal) {
    try {
      return await this.readTaskScope(ticketId, async (ctx, fs, _sessionId, root) => {
        const boundary = await fs.resolve(root, { signal }), target = await fs.resolve(directory ?? root, { signal })
        if (!fs.contains(boundary, target)) throw new RelayError(403, 'path_outside_task', '代码来源必须属于此任务。')
        const subprocess = this.ctx.agentPresets.serviceFor({ ctx }, 'subprocess') ?? (this.config.nodeId === 'local' ? this.ctx.subprocess : undefined)
        if (!subprocess) throw new RelayError(503, 'node_unavailable', '节点代码来源不可用。')
        return { planVersion: plan.version, baseCommit: plan.codeBase!.commit,
          ...await codeSnapshot(fs, subprocess, fs.processPath(target), plan.codeBase!.commit, AbortSignal.any([signal, this.lifetime.signal, AbortSignal.timeout(30_000)])) }
      })
    } catch (error) {
      if (signal.aborted || this.lifetime.signal.aborted) throw error
      // Do not invent a candidate or turn a completed non-code deliverable
      // into a failure merely because its directory is not a Git worktree.
      return undefined
    }
  }
  private async readTaskScope<T>(ticketId: string, read: (ctx: Context, fs: FileSystem, sessionId: SessionId, directory: string) => Promise<T>) {
    const ticket = this.store.tickets.get(ticketId)
    if (!ticket?.execution?.directory) throw new RelayError(404, 'task_files_unavailable', '任务尚无执行目录。')
    const sessionId = workerSessionId(ticketId) as SessionId
    const { inspection } = await this.inspection(sessionId)
    // A cold read retains only the existing preset's services. Resolving an
    // Agent here would resume its Loop and could consume persisted input.
    await using lease = await this.ctx.agentPresets.acquireScope(inspection.meta.agentPreset)
    const scope = createScope(this.ctx, {}, { parent: lease.key })
    try {
      const fs = this.ctx.agentPresets.serviceFor(scope, 'fs') ?? (this.config.nodeId === 'local' ? this.ctx.fs : undefined)
      if (!fs) throw new RelayError(503, 'node_unavailable', '任务文件服务不可用，不能回退其他节点。')
      return await read(scope.ctx, fs, sessionId, ticket.execution.directory)
    } finally { await scope.dispose() }
  }
  stop(): Promise<void> { return this.stopping ??= this.shutdown() }
  private async shutdown(): Promise<void> {
    this.closing = true
    this.lifetime.abort()
    await this.githubWatching
    this.assessor.stop()
    await this.passes.stop()
    this.ctx.agents.get(this.masterId as SessionId)?.cancel({ kind: 'user' }, { keepInbox: true })
    await this.executor.shutdown()
    await this.effects.drain()
    this.executor.dispose()
    this.sessions.dispose()
    for (const dispose of this.disposeListeners) dispose()
    for (const dispose of this.guards.values()) dispose()
    this.store.close()
  }
}
