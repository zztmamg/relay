import type { FileSystem } from '@deepseek-ai/dsh-fs'
import type { WorkspaceFiles } from '@deepseek-ai/dsh-api-workspace-files'
import type { SessionId } from '@deepseek-ai/dsh-session'
import { posix } from 'node:path'
import { RelayError } from './contracts.ts'

const PREVIEW_BYTES = 1_048_576
const DOWNLOAD_PAGE = 65_536

// The execution world owns paths and versions. The browser supplies only a
// relative path under the immutable task directory, never a node or host root.
export async function taskPath(fs: FileSystem, directory: string, path: string, signal: AbortSignal) {
  if (path.includes('\\') || path.includes('\0') || posix.isAbsolute(path) || path.split('/').includes('..')) {
    throw new RelayError(400, 'invalid_path', '只允许任务目录内的相对路径。')
  }
  const root = await fs.resolve(directory, { signal })
  const target = await fs.resolve(path || '.', { cwd: fs.processPath(root), signal })
  if (!fs.contains(root, target)) throw new RelayError(403, 'path_outside_task', '文件链接指向任务目录之外。')
  return { root, target }
}

export async function taskFiles(fs: FileSystem, reader: WorkspaceFiles, sessionId: SessionId, directory: string, path: string, offset: number,
  version: string | undefined, download: boolean, signal: AbortSignal) {
  const { root, target } = await taskPath(fs, directory, path, signal)
  const before = await fs.stat(target, signal)
  if (!before) throw new RelayError(404, 'file_not_found', '文件不存在或已移走。')
  if (version && version !== before.version) throw new RelayError(409, 'file_changed', '文件版本已变化，请重新读取。')
  const base = { path: path || '.', version: before.version, size: before.size, directory }
  if (before.type === 'directory') {
    if (download) throw new RelayError(400, 'directory_download', '请选择具体文件下载。')
    const entries = await fs.listDir(target, signal)
    const end = offset + 200
    const page = entries.slice(offset, end).map(entry => ({ name: entry.name, type: entry.type, size: entry.size,
      path: posix.join(path || '.', entry.name), outside: !fs.contains(root, entry.target) }))
    if ((await fs.stat(target, signal))?.version !== before.version) throw new RelayError(409, 'file_changed', '目录内容已变化，请重新读取。')
    return { ...base, kind: 'directory', entries: page, nextOffset: end < entries.length ? end : null }
  }
  if (before.type !== 'file') throw new RelayError(400, 'not_regular_file', '此对象不是可读取的普通文件。')
  if (!download && (before.size === undefined || before.size > PREVIEW_BYTES)) {
    return { ...base, kind: 'file', preview: 'too_large', message: '文件超过 1 MiB 预览上限，可下载完整文件。' }
  }
  // Use the canonical contained path with the upstream byte reader. Its line
  // reader omits the final newline, so full text previews decode these bytes.
  const content = await reader.readBytes({ sessionId, workspaceRoot: directory }, fs.processPath(target),
    download ? { range: { offset, length: DOWNLOAD_PAGE } } : {}, signal)
  const bytes = content.data
  if (content.version !== before.version) throw new RelayError(409, 'file_changed', '读取期间文件版本已变化，请重新读取。')
  if ((await fs.stat(target, signal))?.version !== before.version) throw new RelayError(409, 'file_changed', '读取期间文件版本已变化，请重新读取。')
  if (download) return { ...base, kind: 'download', offset, bytes: Buffer.from(bytes).toString('base64'),
    nextOffset: content.eof ? null : offset + bytes.length }
  try {
    const text = new TextDecoder('utf-8', { fatal: true }).decode(bytes)
    if (text.includes('\0')) throw new Error('binary')
    return { ...base, kind: 'file', preview: 'text', text }
  } catch { return { ...base, kind: 'file', preview: 'binary', message: '二进制或非 UTF-8 文件，可下载原文件。' } }
}
