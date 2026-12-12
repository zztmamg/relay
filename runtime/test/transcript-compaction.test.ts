import test from 'node:test'
import assert from 'node:assert/strict'
import { publicEvents } from '../src/transcript.ts'

const event = (seq: number, type: string, data: any) => ({ seq, time: seq, type, data }) as any
const one = (events: any[]) => publicEvents(events)[0] as any

test('compaction keeps start/summary/end and reports failure instead of completion', () => {
  const start = one([event(1, 'compaction/start', { compactionId: 'c1', turn: null })])
  assert.equal(start.data.status, 'started')
  assert.equal(start.data.compactionId, 'c1')

  const summary = one([
    event(2, 'compaction/summary', {
      compactionId: 'c1',
      shadowedSeqs: [1, 2, 3],
      shadowedTokenCount: 1200,
      provider: 'p',
      model: 'm',
    }),
  ])
  assert.equal(summary.data.status, 'summarizing')
  assert.equal(summary.data.shadowedItemCount, 3)
  assert.equal(summary.data.shadowedTokenCount, 1200)

  const failed = one([
    event(3, 'compaction/end', { compactionId: 'c1', error: 'provider timeout' }),
  ])
  assert.equal(failed.data.status, 'failed')
  assert.equal(failed.data.error, 'provider timeout')

  const completed = one([event(3, 'compaction/end', { compactionId: 'c1' })])
  assert.equal(completed.data.status, 'completed')
  assert.equal(completed.data.error, undefined)

  // A model-free prune is not a completed summarization, and unknown
  // compaction events are not mislabelled as completed.
  assert.equal(one([event(4, 'compaction/prune', { shadowedSeqs: [1], shadowedTokenCount: 10 })]).data.status, 'pruned')
  assert.deepEqual(publicEvents([event(5, 'compaction/mystery', {})]), [])
})

test('session restore boundary is projected for lifecycle detection', () => {
  const boundary = one([event(1, 'session/end-seed', { inherited: true })])
  assert.equal(boundary.type, 'session/end-seed')
  assert.deepEqual(boundary.data, {})
})
