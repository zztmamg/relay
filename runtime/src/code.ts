import type { FileSystem } from '@deepseek-ai/dsh-fs'
import type { SubprocessRuntime } from '@deepseek-ai/dsh-subprocess'
import { runAsWorker } from '../vendor/superagent/src/infra/environment.ts'
import { RelayError } from './contracts.ts'

export type CodeBase = { sourceDirectory: string; commit: string }
const gitOptions = ['git', '-c', 'core.hooksPath=/dev/null', '-c', 'core.fsmonitor=false']
const gitEnvironment = { GIT_OPTIONAL_LOCKS: '0', GIT_TERMINAL_PROMPT: '0', GIT_CONFIG_COUNT: '0',
  GIT_CONFIG_GLOBAL: '/dev/null', GIT_CONFIG_SYSTEM: '/dev/null', GIT_CONFIG_NOSYSTEM: '1' }

// These are fixed read queries, not a general command tool or repository setup.
export async function codeCommit(subprocess: SubprocessRuntime, directory: string, signal: AbortSignal) {
  const commit = (await runAsWorker(subprocess, [...gitOptions, 'rev-parse', '--verify', 'HEAD^{commit}'], directory, signal, gitEnvironment)).trim()
  if (!/^[a-f0-9]{40}(?:[a-f0-9]{24})?$/.test(commit)) throw new RelayError(409, 'code_revision_unavailable', '无法读取仓库的固定提交版本。')
  return commit
}

// A HEAD alone does not describe uncommitted files. Preserve that distinction
// in completion evidence instead of labelling a dirty result as a commit.
export async function codeSnapshot(fs: FileSystem, subprocess: SubprocessRuntime, directory: string, baseCommit: string, signal: AbortSignal) {
  await requireWorktree(fs, subprocess, directory, signal)
  const commit = await codeCommit(subprocess, directory, signal)
  // A contained child directory can be an unrelated Git repository. Its HEAD
  // must actually descend from the plan's baseline before we bind the two.
  await runAsWorker(subprocess, [...gitOptions, 'merge-base', '--is-ancestor', baseCommit, commit], directory, signal, gitEnvironment)
  const status = await runAsWorker(subprocess, [...gitOptions, 'status', '--porcelain', '--untracked-files=normal'], directory, signal, gitEnvironment)
  if (commit !== await codeCommit(subprocess, directory, signal)) throw new RelayError(409, 'code_revision_changed', '读取期间代码提交已变化。')
  return { candidateCommit: commit, dirty: !!status.trim() }
}

export async function sourceCodeBase(fs: FileSystem, subprocess: SubprocessRuntime, directory: string, signal: AbortSignal): Promise<CodeBase | undefined> {
  const root = await fs.resolve(directory, { signal })
  const marker = await fs.resolve('.git', { cwd: fs.processPath(root), signal })
  if (!await fs.stat(marker, signal)) return
  await requireWorktree(fs, subprocess, fs.processPath(root), signal)
  return { sourceDirectory: fs.processPath(root), commit: await codeCommit(subprocess, fs.processPath(root), signal) }
}

export async function requireWorktree(fs: FileSystem, subprocess: SubprocessRuntime, directory: string, signal: AbortSignal) {
  const root = await fs.resolve(directory, { signal })
  const marker = await fs.resolve('.git', { cwd: fs.processPath(root), signal })
  if (!await fs.stat(marker, signal)) throw new RelayError(409, 'worktree_unavailable', '请选择任务内已建立的 Git 工作目录。')
  const top = (await runAsWorker(subprocess, [...gitOptions, 'rev-parse', '--show-toplevel'], directory, signal, gitEnvironment)).trim()
  const actual = await fs.resolve(top, { signal })
  if (!fs.contains(root, actual) || !fs.contains(actual, root)) throw new RelayError(409, 'worktree_mismatch', '所选目录不是此 Git 工作区的根目录。')
}
