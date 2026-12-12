import { z } from 'zod'
import { CliError, commandError, Commands } from '../vendor/superagent/src/infra/commands.ts'
import { credentialHelper } from '../vendor/superagent/src/infra/environment.ts'
import { resolveDeployment, type Deployment } from '../vendor/superagent/src/deployment.ts'
import { agentPull, claimPull, readPull, ticketBranch, type Pull } from '../vendor/superagent/src/sources/github-pull.ts'
import type { SourceContext } from '../vendor/superagent/src/sources/host.ts'
import { tool, type Tool } from '../vendor/superagent/src/app/tools/tool.ts'
import type { Store } from '../vendor/superagent/src/app/store.ts'
import { record } from '../vendor/superagent/src/kv.ts'
import { RelayError, type ProjectConfig } from './contracts.ts'
import type { Plan, Planning } from './planning.ts'

export type GithubRun = (argv: string[], cwd: string | undefined, signal: AbortSignal) => Promise<string>
export type PullFact = { repository: string; number: number; url: string; head: string; branch: string; baseBranch: string; state: string; merged: boolean }
type Creation = { planVersion: number; repository: string; head: string; base: string; state: 'running' | 'unknown' | 'completed'; number?: number }
type Push = { state: 'running' | 'unknown' | 'completed'; commit: string; branch: string; repository?: string }

// The original Commands retains path validation, API schemas and pagination.
// Every signal clone retains this project's execution world.
export class NodeGithubCommands extends Commands {
  constructor(private readonly setup: () => Deployment, private readonly invoke: GithubRun, private readonly lifetime: AbortSignal) {
    super(setup, {}, lifetime)
  }
  override withSignal(signal?: AbortSignal): Commands {
    return signal ? new NodeGithubCommands(this.setup, this.invoke, AbortSignal.any([this.lifetime, signal])) : this
  }
  override run(program: string, args: string[], cwd?: string): Promise<string> {
    return this.invoke([program, ...args], cwd, AbortSignal.any([this.lifetime, AbortSignal.timeout(90_000)]))
      .catch(error => { throw error instanceof CliError ? commandError({ stderr: error.message, code: error.exitCode }, program) : error })
  }
}

export class Github {
  readonly commands: Commands
  private deployment?: Deployment
  private checkedConfig?: string
  context!: SourceContext
  constructor(private readonly config: ProjectConfig, private readonly stateDir: string, private readonly store: Store,
    private readonly planning: Planning, private readonly run: GithubRun, private readonly lifetime: AbortSignal,
    private readonly revision: (ticketId: string, directory: string, signal: AbortSignal) => Promise<string>) {
    this.commands = new NodeGithubCommands(() => this.setup(), async (argv, cwd, signal) => {
      await this.check(signal)
      return this.run(argv, cwd, signal)
    }, lifetime)
    // A interrupted POST is never replayed on startup. Only a later read may
    // reconcile it with the remote object; ordinary independent work continues.
    for (const key of store.keys('relay:github-create:')) {
      const value = store.get(record<Creation>(key))
      if (value?.state === 'running') store.set(record<Creation>(key), { ...value, state: 'unknown' })
    }
    for (const key of store.keys('relay:github-push:')) {
      const value = store.get(record<{ state: string; commit: string; branch: string }>(key))
      if (value?.state === 'running') store.set(record(key), { ...value, state: 'unknown' })
    }
  }
  setup(): Deployment {
    if (!this.config.github) throw new RelayError(409, 'github_unconfigured', '此项目未配置 GitHub 仓库和节点 CLI。')
    return this.checkedConfig === JSON.stringify(this.config.github) && this.deployment ? this.deployment : { stateDir: this.stateDir, promptMaxChars: { get: () => 100000 }, admissionContextMaxPages: { get: () => 10 },
      admissionContextTimeoutMs: { get: () => 15000 }, repository: this.config.github.repository,
      github: { cli: this.config.github.cli, login: '', noreply: '' } }
  }
  async check(signal = this.lifetime) {
    const github = this.config.github
    if (!github) throw new RelayError(409, 'github_unconfigured', '此项目未配置 GitHub 仓库和节点 CLI。')
    const invoke = (argv: string[]) => this.run(argv, undefined, AbortSignal.any([signal, this.lifetime, AbortSignal.timeout(60_000)]))
    const deployment = await resolveDeployment(this.setup(), github, invoke, '', async name => {
      // CLI resolution must happen on the configured node, never on the host.
      await invoke(['test', '-x', name]); return name
    })
    if (deployment.repository.toLowerCase() !== github.repository.toLowerCase()) {
      throw new RelayError(409, 'github_repository_changed', '远端仓库已更名，请核对并更新项目配置。')
    }
    this.deployment = deployment
    this.checkedConfig = JSON.stringify(github)
    return { repository: deployment.repository, login: deployment.github.login, nodeId: this.config.nodeId, state: 'ready' as const }
  }
  claim(ticketId: string, pull: Pull): string | undefined {
    const refused = claimPull(this.context, ticketId, pull, false)
    if (refused) return refused
    const other = this.store.tickets.open().find(ticket => {
      const fact = this.store.get(record<PullFact>(`relay:github-pull:${ticket.id}`))
      return ticket.id !== ticketId && fact?.number === pull.number && fact.repository.toLowerCase() === this.setup().repository.toLowerCase()
    })
    return other ? 'PR 已关联另一项活动任务。' : undefined
  }
  private fact(pull: Pull): PullFact {
    const base = z.object({ ref: z.string(), repo: z.object({ full_name: z.string() }) }).parse(pull.base)
    if (base.repo.full_name.toLowerCase() !== this.setup().repository.toLowerCase()) throw new RelayError(409, 'github_repository_mismatch', 'PR 目标仓库与项目配置不符。')
    if (pull.html_url.toLowerCase() !== `https://github.com/${this.setup().repository}/pull/${pull.number}`.toLowerCase()) throw new RelayError(409, 'github_url_mismatch', 'PR 地址与当前仓库不符。')
    return { repository: this.setup().repository, number: pull.number, url: pull.html_url, head: pull.head.sha,
      branch: pull.head.ref, baseBranch: base.ref, state: pull.state, merged: pull.merged === true }
  }
  private current(ticketId: string, plan: Plan) {
    if (!plan.approval || this.store.tickets.get(ticketId)?.ended || this.planning.get(ticketId)?.version !== plan.version) {
      throw new RelayError(409, 'stale_plan', '任务或批准版本已变化，请核对当前方案。')
    }
    const target = plan.pullRequestTarget
    if (!target || target.repository.toLowerCase() !== this.setup().repository.toLowerCase()) {
      throw new RelayError(409, 'github_target_required', '方案须声明当前仓库的 PR 交付目标。')
    }
    return target
  }
  async read(number: number, signal: AbortSignal) {
    const pull = await readPull(this.context, number, signal)
    return { pull, fact: this.fact(pull) }
  }
  pending(): boolean {
    return this.store.keys('relay:github-create:').concat(this.store.keys('relay:github-push:')).some(key => {
      const value = this.store.get(record<{ state: string }>(key))
      return value?.state === 'running' || value?.state === 'unknown'
    })
  }
  view(ticketId: string) {
    return { pull: this.store.get(record<PullFact>(`relay:github-pull:${ticketId}`)),
      operations: [...this.store.keys(`relay:github-create:${ticketId}:`), ...this.store.keys(`relay:github-push:${ticketId}`).filter(key => key === `relay:github-push:${ticketId}`)]
        .map(key => ({ kind: key.startsWith('relay:github-create:') ? 'create' : 'push', ...this.store.get(record<{ state: string; number?: number }>(key)) })) }
  }
  private settle(ticketId: string, fact: PullFact) {
    for (const key of this.store.keys(`relay:github-create:${ticketId}:`)) {
      const value = this.store.get(record<Creation>(key))
      if (value?.repository === fact.repository && value.head === fact.branch && value.base === fact.baseBranch) {
        this.store.set(record<Creation>(key), { ...value, state: 'completed', number: fact.number })
      }
    }
    const key = record<{ state: string; commit: string; branch: string }>(`relay:github-push:${ticketId}`)
    const value = this.store.get(key)
    if (value?.commit === fact.head && value.branch === fact.branch) this.store.set(key, { ...value, state: 'completed' })
  }
  // Human read remains available after a stop. It observes the external object
  // without resuming an Agent or changing the Ticket's lifecycle or approval.
  async inspect(ticketId: string, number: number, signal: AbortSignal) {
    const ticket = this.store.tickets.get(ticketId)
    if (!ticket) throw new RelayError(404, 'task_not_found', '任务不存在。')
    const { pull, fact } = await this.read(number, signal)
    if (!pull.user || !agentPull(pull as Pull & { user: { login: string } }, this.setup()) || !ticketBranch(ticket, pull.head.ref)) {
      throw new RelayError(409, 'github_claim_refused', 'PR 不属于此任务的账号与分支，不能代替原操作核对。')
    }
    this.store.atomic(() => {
      this.settle(ticketId, fact)
      this.store.set(record<PullFact>(`relay:github-pull:${ticketId}`), fact)
    })
    return this.view(ticketId)
  }
  async inspectPush(ticketId: string, signal: AbortSignal) {
    const ticket = this.store.tickets.get(ticketId)
    if (!ticket) throw new RelayError(404, 'task_not_found', '任务不存在。')
    const key = record<Push>(`relay:github-push:${ticketId}`), previous = this.store.get(key)
    if (!previous) throw new RelayError(409, 'github_push_missing', '此任务没有可核对的推送记录。')
    if (!ticketBranch(ticket, previous.branch) || previous.repository && previous.repository !== this.setup().repository) {
      throw new RelayError(409, 'github_branch_mismatch', '已存推送的仓库或分支与任务不符。')
    }
    const actual = await this.commands.withSignal(signal).api(z.object({ object: z.object({ sha: z.string() }) }),
      `git/ref/heads/${encodeURIComponent(previous.branch)}`)
    if (actual.object.sha !== previous.commit) throw new RelayError(409, 'github_push_unknown', '远端分支提交与已存推送不符，结果仍待核对。')
    this.store.atomic(() => {
      if (JSON.stringify(this.store.get(key)) !== JSON.stringify(previous)) throw new RelayError(409, 'github_push_changed', '核对期间推送记录已变化，请重新读取。')
      this.store.set(key, { ...previous, state: 'completed' })
    })
    return this.view(ticketId)
  }
  async verify(ticketId: string, plan: Plan, number: number | undefined | null, directory: string | undefined, signal: AbortSignal) {
    const target = this.current(ticketId, plan)
    if (!number || !directory) throw new RelayError(409, 'github_evidence_required', 'PR 交付须提供实际 PR 编号与任务内 Git 工作目录。')
    const { pull, fact } = await this.read(number, signal)
    const refused = this.claim(ticketId, pull)
    if (refused) throw new RelayError(409, 'github_claim_refused', refused)
    const commit = await this.revision(ticketId, directory, signal)
    this.current(ticketId, plan)
    if (fact.head !== commit || fact.baseBranch !== target.baseBranch ||
      (target.stage === 'merged' ? !fact.merged : fact.state !== 'open' && !fact.merged)) {
      throw new RelayError(409, 'github_target_unmet', 'PR 的实际提交、目标分支或合并状态未达到已批准交付目标。关闭但未合并不能作为成功交付。')
    }
    this.store.atomic(() => {
      this.settle(ticketId, fact)
      this.store.set(record<PullFact>(`relay:github-pull:${ticketId}`), fact)
    })
    return fact
  }
  tools(ticketId: string): Tool[] {
    return [tool({ name: 'relay_github_read', description: '读取项目 GitHub PR 的真实版本和状态；不创建、合并或发布。',
      schema: z.object({ number: z.number().int().positive() }).strict(),
      execute: async ({ number }, signal) => ({ pull: (await this.read(number, signal)).fact }) }),
    tool({ name: 'relay_github_push', description: '将任务 worktree 当前提交推送到项目 GitHub 的本任务分支；使用已配置 CLI 凭据，不强制推送、不合并。未知结果只查询核对。',
      schema: z.object({ directory: z.string().startsWith('/') }).strict(),
      execute: async ({ directory }, signal) => {
        const plan = this.planning.get(ticketId)
        if (!plan) throw new RelayError(409, 'approval_required', '需要有效方案批准。')
        this.current(ticketId, plan)
        const commit = await this.revision(ticketId, directory, signal)
        const branch = (await this.run(['git', '-c', 'core.fsmonitor=false', 'branch', '--show-current'], directory, signal)).trim()
        if (!ticketBranch(this.store.tickets.get(ticketId)!, branch)) throw new RelayError(409, 'github_branch_mismatch', '只允许推送本任务分支。')
        await this.check(signal)
        let remote: string | undefined
        try { remote = (await this.commands.withSignal(signal).api(z.object({ object: z.object({ sha: z.string() }) }), `git/ref/heads/${encodeURIComponent(branch)}`)).object.sha }
        catch (error) { if (!(error instanceof CliError && error.code === 404)) throw error }
        const key = record<Push>(`relay:github-push:${ticketId}`)
        const repository = this.setup().repository
        const previous = this.store.get(key)
        if (previous && previous.state !== 'completed' && (previous.commit !== commit || previous.branch !== branch || previous.repository && previous.repository !== repository)) {
          throw new RelayError(409, 'github_push_unknown', '先前推送的分支或提交仍待核对，不能用新版本覆盖未知记录。')
        }
        if (remote === commit) { this.store.set(key, { state: 'completed', commit, branch, repository }); return { commit, branch, confirmed: true } }
        if (previous && previous.state !== 'completed') throw new RelayError(409, 'github_push_unknown', '上次推送结果待核对，不能盲重发。')
        this.current(ticketId, plan)
        this.store.set(key, { state: 'running', commit, branch, repository })
        try {
          await this.run(['git', '-c', 'core.hooksPath=/dev/null', '-c', 'core.fsmonitor=false', '-c', 'credential.helper=',
            '-c', `credential.https://github.com.helper=${credentialHelper(this.setup().github.cli)}`,
            'push', `https://github.com/${this.setup().repository}.git`, `${commit}:refs/heads/${branch}`], directory, signal)
          const actual = await this.commands.withSignal(signal).api(z.object({ object: z.object({ sha: z.string() }) }), `git/ref/heads/${encodeURIComponent(branch)}`)
          if (actual.object.sha !== commit) throw new RelayError(409, 'github_push_unknown', '远端提交尚未对应本次推送。')
          this.store.set(key, { state: 'completed', commit, branch, repository })
          return { commit, branch, confirmed: true }
        } catch (error) { this.store.set(key, { state: 'unknown', commit, branch, repository }); throw error }
      } }),
    tool({ name: 'relay_github_create', description: '按已批准方案在项目仓库创建 PR。先在任务 worktree 提交并推送自己的分支。未知创建只查询核对，不重复发送。合并和发布不由此工具执行。',
      schema: z.object({ directory: z.string().startsWith('/'), title: z.string().trim().min(1).max(256), body: z.string().max(65000) }).strict(),
      execute: async ({ directory, title, body }, signal) => {
        const plan = this.planning.get(ticketId)
        if (!plan) throw new RelayError(409, 'approval_required', '需要有效方案批准。')
        const target = this.current(ticketId, plan)
        const commit = await this.revision(ticketId, directory, signal)
        const branch = (await this.run(['git', '-c', 'core.fsmonitor=false', 'branch', '--show-current'], directory, signal)).trim()
        if (!ticketBranch(this.store.tickets.get(ticketId)!, branch)) throw new RelayError(409, 'github_branch_mismatch', '使用本任务分支，最后一段须等于 DSH_SUPERAGENT_NAME。')
        const remote = await this.commands.withSignal(signal).api(z.object({ object: z.object({ sha: z.string() }) }), `git/ref/heads/${encodeURIComponent(branch)}`)
        if (remote.object.sha !== commit) throw new RelayError(409, 'github_push_required', '远端分支尚未对应任务的当前提交。')
        const key = record<Creation>(`relay:github-create:${ticketId}:${branch}`)
        const prior = this.store.get(key)
        const owner = this.setup().repository.split('/')[0]!
        const listed = await this.commands.withSignal(signal).api(z.array(z.object({ number: z.number().int().positive() })),
          `pulls?state=all&head=${encodeURIComponent(`${owner}:${branch}`)}&base=${encodeURIComponent(target.baseBranch)}`)
        if (listed.length > 1) throw new RelayError(409, 'github_ambiguous', '同分支存在多个 PR，请读取并核对具体对象。')
        if (listed.length === 1) {
          const result = await this.read(listed[0]!.number, signal)
          const refused = this.claim(ticketId, result.pull)
          if (refused) throw new RelayError(409, 'github_claim_refused', refused)
          this.current(ticketId, plan)
          this.store.set(key, { planVersion: plan.version, repository: this.setup().repository, head: branch, base: target.baseBranch, state: 'completed', number: result.fact.number })
          return { pull: result.fact, existing: true }
        }
        if (prior) throw new RelayError(409, 'github_creation_unknown', '先前创建结果仍待核对；未查到 PR 不足以安全重发。')
        this.current(ticketId, plan)
        const creation: Creation = { planVersion: plan.version, repository: this.setup().repository, head: branch, base: target.baseBranch, state: 'running' }
        // Persist before POST. CLI/network failure may follow remote success.
        this.store.atomic(() => {
          const unresolved = this.store.keys(`relay:github-create:${ticketId}:`).some(key => this.store.get(record<Creation>(key))?.state !== 'completed')
          if (this.store.get(key) || unresolved) throw new RelayError(409, 'github_creation_unknown', '此任务已有创建记录待核对，不能通过更换分支重复创建。')
          this.store.set(key, creation)
        })
        try {
          const created = await this.commands.withSignal(signal).api(z.object({ number: z.number().int().positive() }), 'pulls',
            '--method', 'POST', '-f', `title=${title}`, '-f', `body=${body}`, '-f', `head=${branch}`, '-f', `base=${target.baseBranch}`)
          this.store.set(key, { ...creation, state: 'completed', number: created.number })
          return { pull: (await this.read(created.number, signal)).fact, existing: false }
        } catch (error) {
          this.store.set(key, { ...creation, state: 'unknown' })
          throw error
        }
      } })]
  }
}
