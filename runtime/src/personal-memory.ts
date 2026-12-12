import { mkdirSync, readFileSync, writeFileSync, renameSync, existsSync, openSync, closeSync, fsyncSync } from 'node:fs'
import { join } from 'node:path'
import { randomUUID } from 'node:crypto'
import { z } from 'zod'
import type { Store } from '../vendor/superagent/src/app/store.ts'
import { record } from '../vendor/superagent/src/kv.ts'
import { Id, RelayError } from './contracts.ts'

// Hermes 4e58c72: bounded USER/MEMORY files, § entries, unique-span patches,
// explicit capacity failures. DSH remains the only conversation runtime.
export const MemoryOperation = z.object({ id: Id, expectedVersion: z.number().int().nonnegative(),
  target: z.enum(['user', 'memory']), action: z.enum(['add', 'patch', 'remove']),
  content: z.string().max(10_000).default(''), oldText: z.string().max(10_000).default(''),
}).strict()
type Snapshot = { version: number; user: string; memory: string }
type Intent = { input: z.infer<typeof MemoryOperation>; before: Snapshot; after: Snapshot; committed: boolean }
const delimiter = '\n§\n'
export class PersonalMemory {
  constructor(private readonly store: Store, readonly directory: string, readonly scope: string) {
    mkdirSync(directory, { recursive: true, mode: 0o700 })
    this.reconcile()
  }
  private key(name: string) { return `relay:memory:${this.scope}:${name}` }
  private path(target: 'user' | 'memory') { return join(this.directory, target === 'user' ? 'USER.md' : 'MEMORY.md') }
  private files(): Omit<Snapshot, 'version'> {
    const read = (target: 'user' | 'memory') => existsSync(this.path(target)) ? readFileSync(this.path(target), 'utf8') : ''
    return { user: read('user'), memory: read('memory') }
  }
  read(): Snapshot & { limits: { user: number; memory: number } } {
    this.reconcile()
    const files = this.files(), key = record<Snapshot>(this.key('current'))
    let value = this.store.get(key)
    if (!value || value.user !== files.user || value.memory !== files.memory) {
      value = { ...files, version: (value?.version ?? 0) + 1 }; this.store.set(key, value)
    }
    return { ...value, limits: { user: 1375, memory: 2200 } }
  }
  frozen(sessionId: string): Snapshot {
    const key = record<Snapshot>(this.key(`snapshot:${sessionId}`))
    const prior = this.store.get(key)
    if (prior) return prior
    const { limits: _, ...snapshot } = this.read(); this.store.set(key, snapshot); return snapshot
  }
  private publish(intent: Intent) {
    const target = intent.input.target, path = this.path(target), pending = `${path}.${randomUUID()}.tmp`
    writeFileSync(pending, intent.after[target], { mode: 0o600, flag: 'wx', flush: true }); renameSync(pending, path)
    const directory = openSync(this.directory, 'r')
    try { fsyncSync(directory) } finally { closeSync(directory) }
    this.store.atomic(() => { this.store.set(record(this.key('current')), intent.after)
      this.store.set(record(this.key(`operation:${intent.input.id}`)), { ...intent, committed: true }) })
  }
  private reconcile() {
    for (const key of this.store.keys(this.key('operation:'))) {
      const intent = this.store.get(record<Intent>(key))!
      if (intent.committed) continue
      const current = this.files(), target = intent.input.target
      if (current[target] !== intent.before[target] && current[target] !== intent.after[target]) {
        throw new RelayError(409, 'memory_external_conflict', '记忆写入回执未完成且正文已被外部修改，须核对。')
      }
      if (current[target] === intent.after[target]) this.store.atomic(() => {
        this.store.set(record(this.key('current')), intent.after); this.store.set(record(key), { ...intent, committed: true })
      }); else this.publish(intent)
    }
  }
  apply(input: z.infer<typeof MemoryOperation>) {
    const key = record<Intent>(this.key(`operation:${input.id}`)), prior = this.store.get(key)
    if (prior) {
      if (JSON.stringify(prior.input) !== JSON.stringify(input)) throw new RelayError(409, 'memory_id_conflict', '同一记忆操作标识已有不同内容。')
      this.reconcile(); return { id: input.id, version: prior.after.version, reused: true, current: this.read() }
    }
    const { limits, ...before } = this.read()
    if (input.expectedVersion !== before.version) throw new RelayError(409, 'memory_version_conflict', '记忆版本已变化，请读取当前内容后修改。')
    const entries = before[input.target] ? before[input.target].split(delimiter) : []
    if (input.action === 'add') {
      if (!input.content.trim() || input.content.includes(delimiter)) throw new RelayError(400, 'memory_content', '每次新增一条非空记忆。')
      if (entries.includes(input.content)) {
        this.store.set(key, { input, before, after: before, committed: true })
        return { id: input.id, version: before.version, unchanged: true, current: this.read() }
      }
      entries.push(input.content)
    } else {
      if (!input.oldText) throw new RelayError(400, 'memory_old_text', '修改和删除须指定精确旧片段。')
      const exact = entries.flatMap((entry, i) => entry === input.oldText ? [i] : [])
      const matches = exact.length ? exact : entries.flatMap((entry, i) => entry.includes(input.oldText) ? [i] : [])
      if (matches.length !== 1) throw new RelayError(409, 'memory_ambiguous', '旧片段必须唯一匹配一条记忆。')
      const index = matches[0]!, old = entries[index]!
      if (input.action === 'remove') entries.splice(index, 1)
      else {
        if (!input.content.trim() || old.split(input.oldText).length !== 2 || input.content.includes(delimiter)) throw new RelayError(409, 'memory_patch_ambiguous', '补丁须为唯一片段及非空替换。')
        entries[index] = old.replace(input.oldText, () => input.content)
      }
    }
    const text = entries.join(delimiter)
    if ([...text].length > limits[input.target]) throw new RelayError(409, 'memory_capacity', `记忆超过 ${limits[input.target]} 字符；请精简后重试，不会删除其他条目。`)
    const after = { ...before, [input.target]: text, version: before.version + 1 }
    const intent = { input, before, after, committed: false }
    this.store.set(key, intent); this.publish(intent)
    return { id: input.id, version: after.version, reused: false, current: this.read() }
  }
}
