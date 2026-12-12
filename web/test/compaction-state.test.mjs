import test from 'node:test'
import assert from 'node:assert/strict'
import { mkdtemp } from 'node:fs/promises'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { build } from 'esbuild'

const root = fileURLToPath(new URL('../', import.meta.url))
const dir = await mkdtemp('/tmp/relay-compaction-')
const outfile = join(dir, 'compaction.mjs')
await build({
  entryPoints: [join(root, 'src/compaction.ts')],
  outfile,
  bundle: true,
  format: 'esm',
  platform: 'neutral',
  logLevel: 'silent',
})
const { activeCompaction, compactionReceipts } = await import(outfile)

const event = (seq, type, data = {}) => ({ seq, time: seq, type, data })

test('an unrelated event does not close an open compaction', () => {
  const active = activeCompaction([
    event(1, 'compaction/start', { compactionId: 'c1' }),
    event(2, 'job/settled', { status: 'completed' }),
  ])
  assert.equal(active?.status, 'started')
  assert.equal(active?.seq, 1)
})

test('summary and unrelated events keep the lifecycle open', () => {
  const active = activeCompaction([
    event(1, 'compaction/start', { compactionId: 'c1' }),
    event(2, 'tool/call', { name: 'read' }),
    event(3, 'compaction/summary', { compactionId: 'c1', shadowedItemCount: 3, shadowedTokenCount: 900 }),
    event(4, 'assistant/message', {}),
  ])
  assert.equal(active?.status, 'summarizing')
  assert.equal(active?.shadowedItemCount, 3)
})

test('the matching end closes the lifecycle; later events do not revive it', () => {
  assert.equal(
    activeCompaction([
      event(1, 'compaction/start', { compactionId: 'c1' }),
      event(2, 'compaction/end', { compactionId: 'c1', status: 'failed', error: 'timeout' }),
      event(3, 'assistant/message', {}),
    ]),
    undefined,
  )
  assert.equal(
    activeCompaction([
      event(1, 'compaction/start', { compactionId: 'c1' }),
      event(2, 'compaction/end', { compactionId: 'c1', status: 'failed', error: 'timeout' }),
      event(3, 'compaction/prune', { shadowedItemCount: 1 }),
    ]),
    undefined,
  )
})

test('a restored session boundary closes a compaction interrupted before recovery', () => {
  assert.equal(
    activeCompaction([
      event(1, 'compaction/start', { compactionId: 'crashed' }),
      event(2, 'session/end-seed', {}),
      event(3, 'turn/start', {}),
      event(4, 'assistant/message', {}),
    ]),
    undefined,
  )
})

test('a new turn closes an unmatched compaction from the previous turn', () => {
  assert.equal(
    activeCompaction([
      event(1, 'turn/start', {}),
      event(2, 'compaction/start', { compactionId: 'crashed' }),
      event(3, 'turn/end', { reason: 'aborted' }),
      event(4, 'turn/start', {}),
      event(5, 'assistant/message', {}),
    ]),
    undefined,
  )
})

test('a compaction opened inside the current turn is still active', () => {
  const active = activeCompaction([
    event(1, 'turn/start', {}),
    event(2, 'compaction/start', { compactionId: 'c1' }),
    event(3, 'job/settled', { status: 'completed' }),
  ])
  assert.equal(active?.status, 'started')
})

test('a new start after an earlier end is active again', () => {
  const active = activeCompaction([
    event(1, 'compaction/start', { compactionId: 'c1' }),
    event(2, 'compaction/end', { compactionId: 'c1', status: 'completed' }),
    event(3, 'compaction/start', { compactionId: 'c2' }),
  ])
  assert.equal(active?.status, 'started')
  assert.equal(active?.seq, 3)
})

test('receipts keep failed and completed results with their position and error', () => {
  const receipts = compactionReceipts([
    event(1, 'compaction/start', { compactionId: 'c1' }),
    event(2, 'compaction/end', { compactionId: 'c1', status: 'failed', error: 'provider timeout' }),
    event(3, 'compaction/start', { compactionId: 'c2' }),
    event(4, 'compaction/end', { compactionId: 'c2', status: 'completed' }),
  ])
  assert.equal(receipts.length, 2)
  assert.deepEqual(
    receipts.map((receipt) => [receipt.id, receipt.status, receipt.error]),
    [
      ['c1', 'failed', 'provider timeout'],
      ['c2', 'completed', undefined],
    ],
  )
})
