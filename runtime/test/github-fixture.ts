import type { GenerateOptions } from '@deepseek-ai/dsh-llm'

export function githubFixture(options: GenerateOptions): { call?: { id: string; name: string; arguments: object } } | undefined {
  const history = JSON.stringify(options.messages)
  if (options.model !== 'worker-test' || !history.includes('GITHUB_TASK')) return undefined
  const source = history.match(/GITHUB_TASK (\/[A-Za-z0-9_./-]+)/)?.[1]
  if (!source) throw new Error('GitHub fixture source missing')
  const has = (id: string) => options.messages.some(message => message.role === 'tool' && message.toolCallId === id)
  const call = (id: string, name: string, args: object) => ({ call: { id, name, arguments: args } })
  if (!has('github-skill')) return call('github-skill', 'skill', { name: 'dsh-superagent-github' })
  if (!has('github-denied')) return call('github-denied', 'relay_github_create', { directory: source, title: 'Denied', body: '' })
  if (!has('github-plan')) return call('github-plan', 'relay_plan', { goal: 'Create the verified PR', scope: 'Task worktree and project repository',
    acceptance: ['Actual commit is pushed and the corresponding PR exists'], steps: ['Prepare and check commit', 'Push task branch', 'Create PR'],
    completionTarget: 'Created PR; do not wait for merge', pullRequestTarget: { repository: 'acme/widgets', stage: 'created', baseBranch: 'main' } })
  if (!history.includes('Relay 平台已记录人工批准')) return {}
  if (!has('github-code')) return call('github-code', 'bash', { description: 'Prepare and push the isolated task branch to the fixture bare repository',
    command: `git -C '${source}' worktree add -b "agent/\${PWD##*/}" "$PWD/worktree" HEAD && cd worktree && printf 'verified\\n' > result.txt && git add result.txt && git -c user.name=RelayTest -c user.email=test@example.invalid commit -m 'Verified change' && git push '${source}/../remote.git' HEAD && pwd` })
  const message = options.messages.find(message => message.role === 'tool' && message.toolCallId === 'github-code')
  const output = JSON.stringify(message)
  const directory = output.match(/\/[^\s"\\]+\/worktree/g)?.at(-1)
  if (!directory) throw new Error('GitHub fixture worktree path missing: ' + output)
  if (!has('github-create')) return call('github-create', 'relay_github_create', { directory, title: 'Verified change', body: 'Task delivery' })
  if (!has('github-read')) return call('github-read', 'relay_github_read', { number: 7 })
  if (!has('github-ready')) return call('github-ready', 'orchestrator_report', { state: 'ready', summary: 'PR exists for the actual pushed task commit',
    pr_number: 7, code_directory: directory, evidence: [{ criterion: 0, callIds: ['github-code', 'github-create', 'github-read'], explanation: 'Real local Git objects and the configured external CLI agree on the PR head' }] })
  return {}
}
