import { z } from 'zod'
import type { Context } from '@deepseek-ai/cordis'
import { join } from 'node:path'
import { isDeepStrictEqual } from 'node:util'
import { ActorSchema, Id, RelayError, type Actor } from './contracts.ts'
import type { Store } from '../vendor/superagent/src/app/store.ts'
import { record } from '../vendor/superagent/src/kv.ts'
import { Wss, type ConversationOptions } from './wss.ts'
import type { Nodes } from './nodes.ts'
import type { ProjectRuntime } from './project.ts'
import { PersonalMemory } from './personal-memory.ts'
import { ApiSessionNotFound } from '@deepseek-ai/dsh-api-session-controller'
import { publicEvents } from './transcript.ts'
import type { SessionId } from '@deepseek-ai/dsh-session'
import type { Platform } from './platform.ts'

export const ConversationConfig = z.object({ id: Id, sessionId: z.string().min(1).max(300), kind: z.enum(['assistant', 'chat']), owner: ActorSchema,
  workspaceId: Id.optional(), defaultProjectId: Id.optional(), nodeId: Id.default('local'), cwd: z.string().startsWith('/').optional(), version: z.number().int().positive(),
}).strict()
export type ConversationConfig = z.infer<typeof ConversationConfig>
// Read-only compatibility for receipts written before manual context switching retired.
type LegacyContextChange = { before: ConversationConfig; after: ConversationConfig; state: 'pending' | 'applied' | 'rejected' | 'retired'; phase?: 'preparing' | 'applying' }

export class Conversations {
  readonly values = new Map<string, Wss>()
  private readonly sessionOwners = new Map<string, string>()
  private readonly updates = new Map<string, { conversationId: string; sessionId: string }>()
  private updateTimer?: ReturnType<typeof setTimeout>
  private readonly updateLifetime = new AbortController()
  private readonly disposeUpdates: () => void
  constructor(private readonly ctx: Context, private readonly store: Store, private readonly directory: string, private readonly nodes: Nodes,
    private readonly projects: () => ProjectRuntime[], private readonly access?: (actor: Actor) => Promise<Set<string>>,
    private readonly projectOptions?: (actor: Actor, config: ConversationConfig) => Pick<ConversationOptions,'logicalProjects'|'ensureProject'|'projectSource'|'nodeShare'|'nodeAllowed'|'workspaceProjects'|'createProject'>,
    private readonly platform?: Platform) {
    this.disposeUpdates = ctx.on('session/event', (session, event) => {
      if (!platform || !publicEvents([event]).length && event.type !== 'turn/start') return
      void this.sessionChanged(session.id, session.header.parentSession).catch(() => {})
    })
  }
  private async sessionChanged(sessionId: string, parent?: string) {
    let owner = this.sessionOwners.get(sessionId)
    for (let depth = 0; !owner && parent && depth < 32; depth++) {
      owner = this.sessionOwners.get(parent)
      if (!owner) parent = (await this.ctx.sessionController.inspect(parent as SessionId)).meta.parentSession
    }
    if (!owner || this.updateLifetime.signal.aborted) return
    this.sessionOwners.set(sessionId, owner)
    this.updates.set(sessionId, { conversationId: owner, sessionId })
    if (!this.updateTimer) this.updateTimer = setTimeout(() => void this.flushUpdates(), 200)
  }
  private async flushUpdates() {
    // Hints are bounded and expendable: cursor reads recover a lost notification.
    const updates = [...this.updates.values()]
    this.updates.clear()
    try {
      for (let offset = 0; offset < updates.length; offset += 100)
        await this.platform!.request('/v1/session-updates', this.updateLifetime.signal, { updates: updates.slice(offset, offset + 100) })
    } catch { /* Browser reconciliation covers a temporarily unavailable platform. */ }
    finally {
      this.updateTimer = undefined
      if (this.updates.size && !this.updateLifetime.signal.aborted) this.updateTimer = setTimeout(() => void this.flushUpdates(), 200)
    }
  }
  memory(workspaceId: string) { return new PersonalMemory(this.store, join(this.directory, 'memory', workspaceId), workspaceId) }
  get(id: string) { return this.values.get(id) }
  open(config: ConversationConfig) {
    const key = record<ConversationConfig>(`relay:conversation:${config.id}`), old = this.store.get(key)
    // A personal assistant moved to a newer session (or a different work
    // node) starts over; its earlier session is left as it was.
    const renewed = old && config.kind === 'assistant' && old.kind === 'assistant' && config.version > old.version
    if (renewed) {
      const running = this.values.get(config.id)
      if (running) { this.values.delete(config.id); void running.stop() }
    }
    if (old && !renewed && !isDeepStrictEqual(old, config)) {
      const receipt = this.store.get(record<LegacyContextChange>(`relay:context:${config.id}:${config.version}`))
      if (!receipt || !['applied', 'retired'].includes(receipt.state) || !isDeepStrictEqual(receipt.before, config) || !isDeepStrictEqual(receipt.after, old)) throw new RelayError(409, 'conversation_binding_conflict', '会话的起始配置已保存，不能覆盖已有会话。')
      config = old
    }
    this.sessionOwners.set(config.sessionId, config.id)
    let value = this.values.get(config.id)
    if (value) return value
    if (config.nodeId !== 'local' && !this.nodes.get(config.nodeId)) throw new RelayError(409, 'node_unconfigured', '所选节点尚未装配 DSH 环境。')
    this.store.set(key, config)
    const directory = join(this.directory, 'conversations', config.id)
    value = new Wss(this.ctx, config.owner, directory, this.projects,
      this.access ? () => this.access!(config.owner) : undefined, { sessionId: config.sessionId, chat: config.kind === 'chat', assistant: config.kind === 'assistant', defaultProjectId: config.defaultProjectId,
        nodeId: config.nodeId, cwd: config.cwd, workspaceId: config.workspaceId, nodes: this.nodes, memory: config.workspaceId ? this.memory(config.workspaceId) : undefined,
        history: config.workspaceId ? (query,limit) => this.history(config.owner,config.workspaceId!,query,limit) : undefined,
        ...this.projectOptions?.(config.owner, config) })
    this.values.set(config.id, value); value.start(); return value
  }
  config(id: string) { return this.store.get(record<ConversationConfig>(`relay:conversation:${id}`)) }
  private async retireLegacyContext(config: ConversationConfig) {
    const key = record<LegacyContextChange>(`relay:context:${config.id}:${config.version}`)
    const legacy = this.store.get(key)
    if (config.kind !== 'chat' || legacy?.state !== 'pending') return config
    const settled = { ...config, version: legacy.after.version }
    // After a restart the native Session log owns the actual execution world.
    // Read it without activating an Agent, contacting a node, or replaying a switch.
    if (legacy.phase !== 'preparing') {
      try {
        const session = await this.ctx.sessionController.inspect(config.sessionId as SessionId)
        const preset = session.events.findLast(event => event.type === 'agent-preset/selected')
        if (preset?.type === 'agent-preset/selected') {
          const name = preset.data.agentPreset
          if (name === 'standard') settled.nodeId = 'local'
          else if (name.startsWith('relay-standard-')) settled.nodeId = Id.parse(name.slice('relay-standard-'.length))
          else throw new RelayError(409, 'conversation_binding_conflict', '原会话的执行配置无法识别。')
        }
        const directory = session.events.findLast(event => event.type === 'working-directory/change')
        const cwd = directory?.type === 'working-directory/change' ? directory.data.cwd : session.meta.cwd
        if (cwd) settled.cwd = cwd
      } catch (error) {
        // No persisted Session means no durable execution change to preserve.
        if (!(error instanceof ApiSessionNotFound)) throw error
      }
    }
    this.store.atomic(() => {
      this.store.set(record<ConversationConfig>(`relay:conversation:${config.id}`), settled)
      this.store.set(key, { ...legacy, state: 'retired', after: settled })
    })
    return settled
  }
  async restore() {
    // One unreadable record must not keep every other chat from starting.
    for (const key of this.store.keys('relay:conversation:')) {
      const parsed = ConversationConfig.safeParse(this.store.get(record(key)))
      if (!parsed.success) { this.ctx.logger.error('Skipped unreadable chat record %s: %s', key, parsed.error.message); continue }
      // If an old environment switch cannot be settled (its session is
      // unreadable), the chat opens with its stored settings and the switch
      // record stays as recovery evidence.
      let config = parsed.data
      try { config = await this.retireLegacyContext(config) }
      catch (error) { this.ctx.logger.error('Chat %s kept its stored settings; an earlier environment switch could not be settled: %s', key, String(error)) }
      this.open(config)
    }
  }
  async history(actor: Actor, workspace: string, query: string, limit: number) {
    const configs = this.store.keys('relay:conversation:').flatMap(key => {
      const config = this.store.get(record<ConversationConfig>(key))
      return config?.owner.id === actor.id && config.workspaceId === workspace ? [config] : []
    })
    if (!configs.length || !query.trim()) return { results: [], unavailable: [], complete: true }
    const bySession = new Map(configs.map(config => [config.sessionId, config]))
    const page = await this.ctx.sessionQuery.searchSessions({ query, limit,
      sessionFilters: [{ kind: 'id', values: configs.map(config => config.sessionId as SessionId) }],
      eventFilters: [{ kind: 'type', values: ['user/message', 'assistant/message', 'tool/result'] }],
    }, { signal: AbortSignal.timeout(20_000) })
    return { results: page.items.map(hit => ({ id: `${hit.header.id}:${hit.bestMatch.seq}`, title: bySession.get(hit.header.id)?.id,
      content: hit.bestMatch.snippet, metadata: { sessionId: hit.header.id, conversationId: bySession.get(hit.header.id)?.id, sequence: hit.bestMatch.seq } })), unavailable: [], complete: !page.nextCursor }
  }
  async stop() {
    this.disposeUpdates(); this.updateLifetime.abort(); clearTimeout(this.updateTimer); this.updates.clear()
    await Promise.all([...this.values.values()].map(value => value.stop()))
  }
}
