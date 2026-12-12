import type { Context } from '@deepseek-ai/cordis'
import type { Agent, AgentHandle } from '@deepseek-ai/dsh-agent'
import type { SessionId } from '@deepseek-ai/dsh-session'
import type { PresetDefinition } from '@deepseek-ai/dsh-agent-preset-registry'
import { readFile } from 'node:fs/promises'
import { fileURLToPath } from 'node:url'
import { parse } from 'yaml'
import { z } from 'zod'
import { Id, RelayError, type ProjectConfig } from './contracts.ts'
import { runAsWorker } from '../vendor/superagent/src/infra/environment.ts'
import { resolveRoleModel } from '../vendor/superagent/src/app/role-models.ts'
import '@deepseek-ai/dsh-agent-preset-registry'
import '@deepseek-ai/dsh-ssh'
import '@deepseek-ai/dsh-working-directory'
import '@deepseek-ai/dsh-agent-default-model'
import type { PtcRuntime, PtcRunSpec } from '@deepseek-ai/dsh-ptc-runtime'
import { createScope, scopeParentOf } from '@deepseek-ai/dsh-scope'
import { pathInfoSchema } from '@deepseek-ai/dsh-ssh/schemas'

export const NodeSchema = z.object({ id: Id,
  skillDirectories: z.array(z.string().startsWith('/')).default([]),
  lsp: z.object({ servers: z.record(z.string().min(1), z.object({
    command: z.string().startsWith('/'), args: z.array(z.string()).default([]),
    extensionToLanguage: z.record(z.string().startsWith('.'), z.string().min(1)),
    initializationOptions: z.json().optional(), configuration: z.json().optional(),
  }).strict()) }).strict().optional(),
  mcp: z.array(z.object({ serverName: z.string().regex(/^[A-Za-z0-9_-]{1,32}$/),
    command: z.string().startsWith('/'), args: z.array(z.string()).default([]),
  }).strict()).default([]),
  ptc: z.object({ executable: z.string().startsWith('/'), bootstrapPath: z.string().startsWith('/') }).strict().optional(),
  ssh: z.object({
  host: z.string().regex(/^(?:[a-zA-Z0-9_][a-zA-Z0-9_.-]*@)?[a-zA-Z0-9][a-zA-Z0-9_.-]*$/), workspace: z.string().startsWith('/'), helper: z.string().startsWith('/'),
  helperHash: z.string().regex(/^[a-f0-9]{64}$/),
  launch: z.union([z.object({ kind: z.literal('executable') }).strict(), z.object({ kind: z.literal('node-script'), node: z.string().startsWith('/'),
    bootstrapPath: z.string().optional(), bootstrapHash: z.string().optional() }).strict()]),
}).strict() }).strict()
export type NodeConfig = z.infer<typeof NodeSchema>
type Row = PresetDefinition['plugins'][number]
const shellQuote = (value: string) => "'" + value.replaceAll("'", "'\\''") + "'"
// An explicit user remains an operator choice. Otherwise override any old
// non-root User in the SSH alias; authentication failure must not downgrade.
export const nodeSSHHost = (host: string) => host.includes('@') ? host : `root@${host}`

// Recompose the fixed presets with the official same-world providers. The
// application does not implement an SSH protocol, a shell or a second loop.
export class Nodes {
  private readonly disposers: (() => Promise<void>)[] = []
  private readonly handles = new Map<string, AgentHandle>()
  private readonly additions = new Map<string, Promise<void>>()
  private readonly nodeDisposers = new Map<string, (() => Promise<void>)[]>()
  private readonly removed = new Set<string>()
  constructor(private readonly ctx: Context, readonly configs: NodeConfig[]) {}
  get(id: string) { return this.configs.find(node => node.id === id) }
  registered(id: string, host: string) {
    const node = this.get(id)
    return !!node && this.nodeDisposers.has(id) && !this.additions.has(id) &&
      !this.removed.has(id) && nodeSSHHost(node.ssh.host) === nodeSSHHost(host)
  }
  workTools(agent: Agent, id: string): string[] {
    const node = this.get(id)
    if (!node) return []
    return agent.ctx.tools.schemas(scopeParentOf(agent)).map(tool => tool.name).filter(name =>
      (name === 'lsp' && !!node.lsp) || node.mcp.some(server => name.startsWith(`mcp__${server.serverName}__`)))
  }
  preset(id: string, role = 'worker') { return `relay-${role}-${id}` }
  async add(node: NodeConfig): Promise<void> {
    if (this.removed.has(node.id)) throw new RelayError(409, 'node_removed', '节点已删除，请重新接入。')
    const pending = this.additions.get(node.id)
    if (pending) { await pending; return this.add(node) }
    const previous = this.get(node.id)
    const operation = (async () => {
      if (previous) {
        let available = false
        try { await this.confirmAvailable(node.id); await this.confirmAvailable(node.id, 'standard'); available = true } catch {}
        if (available) {
          if (JSON.stringify(previous) !== JSON.stringify(node)) throw new RelayError(409, 'node_already_configured', '节点已有可用执行环境，运行中不替换环境。')
          return
        }
        if (previous.ssh.host !== node.ssh.host || previous.ssh.workspace !== node.ssh.workspace) throw new RelayError(409, 'node_target_changed', '修复接入不能改变原节点连接目标或目录。')
        // Native unregistration retires a broken preset generation; it does
        // not recreate sessions, replay work or replace the provider runtime.
        for (const dispose of (this.nodeDisposers.get(node.id) || []).toReversed()) await dispose()
        this.nodeDisposers.delete(node.id)
      }
      const disposers = await this.registerPresets([node])
      if (previous) this.configs[this.configs.indexOf(previous)] = node
      else this.configs.push(node)
      try {
        await this.confirmAvailable(node.id)
        await this.confirmAvailable(node.id, 'standard')
        this.nodeDisposers.set(node.id, disposers)
      } catch (error) {
        if (previous) this.configs[this.configs.indexOf(node)] = previous
        else this.configs.splice(this.configs.indexOf(node), 1)
        await Promise.allSettled(disposers.map(dispose => dispose()))
        throw error
      }
    })()
    this.additions.set(node.id, operation)
    try { await operation } finally { this.additions.delete(node.id) }
  }
  async remove(id: string): Promise<void> {
    if (id === 'local') throw new RelayError(409, 'control_node', '控制主机不能删除。')
    this.removed.add(id)
    const pending = this.additions.get(id)
    if (pending) { try { await pending } catch {} }
    for (const dispose of (this.nodeDisposers.get(id) || []).toReversed()) await dispose()
    this.nodeDisposers.delete(id)
    const index = this.configs.findIndex(node => node.id === id)
    if (index >= 0) this.configs.splice(index, 1)
  }
  async install(): Promise<void> {
    // rc.3's global prompt hook and subagent host call the host workingDirectory
    // service even when tools use a preset's execution world. Delegate those
    // calls to the same upstream service mounted in that preset. No directory
    // validation, recovery or persistence algorithm is replaced here.
    const hostDirectory = this.ctx.workingDirectory
    const originalEnsure = hostDirectory.ensure
    const originalSet = hostDirectory.set
    hostDirectory.ensure = (agent, signal) => {
      const scoped = this.ctx.agentPresets.serviceFor(agent, 'workingDirectory')
      return scoped && scoped !== hostDirectory ? scoped.ensure(agent, signal) : originalEnsure.call(hostDirectory, agent, signal)
    }
    hostDirectory.set = (agent, path, signal) => {
      const scoped = this.ctx.agentPresets.serviceFor(agent, 'workingDirectory')
      return scoped && scoped !== hostDirectory ? scoped.set(agent, path, signal) : originalSet.call(hostDirectory, agent, path, signal)
    }
    this.disposers.push(async () => { hostDirectory.ensure = originalEnsure; hostDirectory.set = originalSet })
    // The fixed ToolRuntime owns a host PTC transport. Its stateOwner is the
    // actual Agent; resolve/run/release remain the original provider methods.
    const hostPtc = this.ctx.ptcRuntime
    const resolvePtc = hostPtc.resolve, runPtc = hostPtc.run, releasePtc = hostPtc.release
    const specs = new WeakMap<PtcRunSpec, PtcRuntime>()
    const owners = new WeakMap<object, PtcRuntime>()
    hostPtc.resolve = request => {
      const agent = request.stateOwner as Agent | undefined
      const scoped = agent?.session ? this.ctx.agentPresets.serviceFor(agent, 'ptcRuntime') : undefined
      if (scoped && scoped !== hostPtc) {
        const spec = scoped.resolve(request)
        specs.set(spec, scoped); owners.set(agent!, scoped)
        return spec
      }
      // A remote owner without its declared PTC carrier must never fall back
      // to launching a program on the control host.
      if (agent?.session && this.ctx.agentPresets.serviceFor(agent, 'ssh')) throw new RelayError(409, 'node_ptc_unconfigured', '此节点尚未装配 PTC 执行器。')
      return resolvePtc.call(hostPtc, request)
    }
    hostPtc.run = spec => specs.get(spec)?.run(spec) ?? runPtc.call(hostPtc, spec)
    hostPtc.release = owner => owners.get(owner)?.release(owner) ?? releasePtc.call(hostPtc, owner)
    this.disposers.push(async () => { hostPtc.resolve = resolvePtc; hostPtc.run = runPtc; hostPtc.release = releasePtc })
    const registrations = await Promise.allSettled(this.configs.map(async node => {
      this.nodeDisposers.set(node.id, await this.registerPresets([node]))
    }))
    const failures = registrations.flatMap(result => result.status === 'rejected' ? [result.reason] : [])
    if (failures.length) throw new AggregateError(failures, 'Node preset registration failed')
  }
  private async registerPresets(configs: NodeConfig[]): Promise<(() => Promise<void>)[]> {
    if (!configs.length) return []
    const root = fileURLToPath(new URL('../', import.meta.url))
    const load = async (path: string) => parse(await readFile(path, 'utf8'), {
      customTags: [{ tag: 'tag:yaml.org,2002:js', resolve: (value: string) => ({ __jsExpr: value }) }],
    })[0].insert as { config: PresetDefinition }[]
    const worker = (await load(`${root}vendor/superagent/cordis.patch.yml`)).find(row => row.config?.id === 'dsh-superagent-worker')!.config
    const standard = (await load(`${root}node_modules/@deepseek-ai/dsh-web-app/presets/standard.patch.yml`))[0]!.config
    const registrations: Promise<() => Promise<void>>[] = []
    for (const node of configs) {
      const ssh = { ...node.ssh, host: nodeSSHHost(node.ssh.host) }
      for (const [role, source] of [['standard', standard], ['worker', worker]] as const) {
        const plugins = structuredClone(source.plugins) as Row[]
        const bindChildren = (rows: Row[]) => rows.forEach(row => {
          // rc.3 skill discovery honors ctx.fs, but its watcher uses host fs.
          // SSH has no watch capability; retain on-demand catalog/body reads.
          if (row.name === '@deepseek-ai/dsh-skill-filesystem') row.config = { ...row.config, watch: false, customSkillDirs: node.skillDirectories }
          if (row.name === '@deepseek-ai/dsh-tool-subagent' && (row.config as { provider?: string })?.provider === 'spawn') {
            Object.assign(row.config!, { agentPreset: this.preset(node.id, 'standard') })
          }
          if (row.group && Array.isArray(row.config)) bindChildren(row.config)
        })
        bindChildren(plugins)
        registrations.push(this.ctx.agentPresets.register({ ...source, id: this.preset(node.id, role), plugins: [{
          id: 'node-world', name: 'cordis:group', group: true,
          isolate: { ssh: true, fs: true, subprocess: true, sandbox: true, shell: true, workingDirectory: true, ...(node.ptc ? { ptcRuntime: true } : {}), ...(node.lsp ? { lsp: true } : {}) },
          config: [
            { id: 'ssh', name: fileURLToPath(import.meta.resolve('@deepseek-ai/dsh-ssh')), config: ssh },
            { id: 'fs', name: fileURLToPath(import.meta.resolve('@deepseek-ai/dsh-fs-ssh')) },
            { id: 'subprocess', name: fileURLToPath(import.meta.resolve('@deepseek-ai/dsh-subprocess-ssh')) },
            { id: 'sandbox', name: fileURLToPath(import.meta.resolve('@deepseek-ai/dsh-sandbox-ssh')) },
            { id: 'working-directory', name: '@deepseek-ai/dsh-working-directory', config: { defaultDirectory: node.ssh.workspace } },
            { id: 'node-shell', name: '@deepseek-ai/dsh-bash-sandbox' },
            ...(node.ptc ? [{ id: 'node-ptc', name: '@deepseek-ai/dsh-ptc-runtime-node', config: {
              launch: { kind: 'node-script', ...node.ptc },
            } }] : []),
            ...(node.lsp ? [
              { id: 'node-lsp', name: fileURLToPath(import.meta.resolve('@deepseek-ai/dsh-lsp')) },
              { id: 'node-lsp-stdio', name: fileURLToPath(import.meta.resolve('@deepseek-ai/dsh-lsp-stdio')), config: node.lsp },
              { id: 'node-tool-lsp', name: fileURLToPath(import.meta.resolve('@deepseek-ai/dsh-tool-lsp')) },
            ] : []),
            // The rc.3 MCP SDK spawns directly. SSH supplies only its byte
            // transport; discovery, calls, reconnect and teardown stay native.
            ...node.mcp.map(server => ({ id: `node-mcp-${server.serverName}`,
              name: '@deepseek-ai/dsh-mcp-client', config: { transport: 'stdio', serverName: server.serverName,
                command: '/usr/bin/ssh', args: ['-T', '-o', 'BatchMode=yes', '-o', 'StrictHostKeyChecking=yes',
                  '-o', 'ConnectTimeout=15', '-o', 'ForwardAgent=no', '--', ssh.host,
                  `cd -- ${shellQuote(node.ssh.workspace)} && exec ${[server.command, ...server.args].map(shellQuote).join(' ')}`],
                // An offline node must not prevent the shared runtime from
                // starting. Native MCP leaves its tools unavailable and owns
                // bounded reconnects; no execution falls back to the host.
                failOnStartupError: false,
              } })),
            ...plugins,
          ],
        }] }))
      }
    }
    // Native registration eagerly connects each execution world. Register
    // independent worlds together so their SSH deadlines do not accumulate
    // beyond the SDK's initialization deadline when one node is offline.
    const results = await Promise.allSettled(registrations)
    const failures: unknown[] = []
    for (const result of results) if (result.status === 'rejected') failures.push(result.reason)
    if (failures.length) {
      await Promise.allSettled(results.flatMap(result => result.status === 'fulfilled' ? [result.value()] : []))
      throw new AggregateError(failures, 'Node preset registration failed')
    }
    return results.flatMap(result => result.status === 'fulfilled' ? [result.value] : [])
  }
  async create(id: string, cwd: string, nodeId: string, model: ProjectConfig['workerModel'], role = 'worker'): Promise<void> {
    if (!this.get(nodeId)) throw new RelayError(409, 'node_unconfigured', '节点尚未装配 DSH 执行环境。')
    const preset = this.preset(nodeId, role)
    // rc.3's controller always mkdirs on the host, even with an explicit cwd.
    // Use its underlying factory and the same default/role model options.
    // Cold resume still runs through the official controller and preset log.
    const selection = model ? await resolveRoleModel(this.ctx, model) : this.ctx.agentDefaultModel.currentSelection()
    const handle = await this.ctx.agents.create({ sessionId: id as SessionId, meta: { cwd, agentPreset: preset }, agentOptions: selection,
      setup: async ctx => { await this.ctx.agentPresets.mount(ctx, preset) } })
    this.handles.set(id, handle)
  }
  async prepare(agent: Agent, directory: string, nodeId: string, signal: AbortSignal): Promise<void> {
    const node = this.get(nodeId)
    const subprocess = this.ctx.agentPresets.serviceFor(agent, 'subprocess')
    if (!node || !subprocess) throw new RelayError(409, 'node_unavailable', '绑定节点的进程服务不可用，不能回退本机。')
    // Only platform workspace metadata is prepared here. Repository checkout,
    // dependency installation and tests remain behind the Worker plan gate.
    await runAsWorker(subprocess, ['mkdir', '-p', '--', directory], node.ssh.workspace, signal)
    await runAsWorker(subprocess, ['test', '-d', directory], node.ssh.workspace, signal)
  }
  async confirmStopConnection(agent: Agent | undefined, nodeId: string): Promise<void> {
    if (nodeId === 'local') return
    const peer = agent && this.ctx.agentPresets.serviceFor(agent, 'ssh')
    const node = this.get(nodeId)
    if (!peer || !node) throw new RelayError(409, 'node_stop_unknown', '原节点执行连接不可用，无法确认停止结果。')
    // Local job settlement can follow a lost remote result. The original
    // non-reconnecting peer must still acknowledge a read-only roundtrip;
    // creating a new peer would say nothing about the old helper's cleanup.
    // rc.3 reserves one heartbeat slot for its own timer, whose failure closes
    // the connection. An ordinary lstat must not compete for that lease slot.
    await peer.request('fs.lstat', { path: node.ssh.workspace }, pathInfoSchema.nullable())
  }
  async confirmAvailable(nodeId: string, role = 'worker'): Promise<void> {
    if (nodeId === 'local') return
    const node=this.get(nodeId)
    if(!node)throw new RelayError(409,'node_unconfigured','共享节点未装配，无法核对收尾。')
    await using lease=await this.ctx.agentPresets.acquireScope(this.preset(nodeId, role))
    const scope=createScope(this.ctx,{}, {parent:lease.key})
    try {
      const fs=this.ctx.agentPresets.serviceFor(scope,'fs'), signal=AbortSignal.timeout(5000)
      if(!fs||!await fs.stat(await fs.resolve(node.ssh.workspace,{signal}),signal))throw new RelayError(409,'node_unavailable','共享节点目录不可用，继续等待收尾核对。')
    } finally {await scope.dispose()}
  }
  async stop(): Promise<void> {
    await Promise.allSettled([...this.handles.values()].map(handle => handle.dispose()))
    this.disposers.push(...[...this.nodeDisposers.values()].flat())
    this.nodeDisposers.clear()
    const failures: unknown[] = []
    for (const dispose of this.disposers.splice(0).reverse()) {
      try { await dispose() } catch (error) { failures.push(error) }
    }
    if (failures.length) throw new AggregateError(failures, 'Node providers failed to stop')
  }
}
