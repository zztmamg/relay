import test from 'node:test'
import assert from 'node:assert/strict'
import type { SessionEvent } from '@deepseek-ai/dsh-session'
import { publicEventPage, publicEventText } from '../src/transcript.ts'

test('public history pages retain sequence and expose full long records without request headers', () => {
  const body = '很长的公开记录。'.repeat(20_000)
  const events = [
    { type: 'request/header', seq: 0, time: 1, data: { credentials: 'must-stay-private' } },
    { type: 'user/message', seq: 1, time: 2, data: { content: [{ type: 'text', text: body }] } },
    ...Array.from({ length: 60 }, (_, i) => ({ type: 'user/message', seq: i + 2, time: i + 3, data: { content: [{ type: 'text', text: body }] } })),
  ] as unknown as SessionEvent[]
  let after = -1
  const seqs: number[] = []
  while (true) {
    const page = publicEventPage(events, after, 200)
    assert.ok(Buffer.byteLength(JSON.stringify(page)) < 600_000)
    assert.ok(page.events.every(event => event.truncated))
    seqs.push(...page.events.map(event => event.seq))
    after = page.nextAfter
    if (!page.hasMore) break
  }
  assert.deepEqual(seqs, Array.from({ length: 61 }, (_, i) => i + 1))
  assert.equal(publicEventPage(events, after).events.length, 0)
  assert.throws(() => publicEventText(events, 0, 0, 4000), /公开记录不存在/)
  let offset: number | null = 0
  let reconstructed = ''
  while (offset !== null) {
    const page = publicEventText(events, 1, offset, 4000)
    reconstructed += page.text
    offset = page.next_offset
  }
  assert.equal(JSON.parse(reconstructed).data.content[0].text, body)
})

test('background terminal facts remain linked to their creating call and bounded without proving cleanup', () => {
  const shared = { jobId: 'bash-one', owner: 'worker-one', kind: 'bash', label: 'isolated command', startedAt: 1,
    toolCall: { callId: 'inner-call', rootCallId: 'ptc-call' } }
  const events = [
    { type: 'job/registered', seq: 1, time: 1, data: shared },
    { type: 'job/settled', seq: 2, time: 2, data: { ...shared, finishedAt: 2, status: 'failed', cause: 'teardown', producerReported: false, detail: 'remote cleanup unknown '.repeat(1500) } },
  ] as unknown as SessionEvent[]
  const page = publicEventPage(events)
  assert.equal(page.events.length, 2)
  const data = page.events[1]!.data as Record<string, unknown>
  assert.equal(data.callId, 'inner-call')
  assert.equal(data.rootCallId, 'ptc-call')
  assert.equal(data.producerReported, false)
  assert.equal(data.status, 'failed')
  assert.equal(page.events[1]!.truncated, true)
  assert.ok(JSON.stringify(page).length < 17000)
})

test('private node request arguments never enter shared replay or detail text', () => {
  const events = ['tool/call', 'tool/ptc-dispatch-start', 'tool/ptc-dispatch'].map((type,seq) => ({
    seq, type, time:1, data: { name:'relay_node_access', callId:'access', subCallId:'step', content:[],
      arguments:JSON.stringify({triggerId:'private-trigger',reason:'private draft'}) },
  })) as unknown as SessionEvent[]
  const view = publicEventPage(events)
  assert.equal(view.events.length, 3)
  for (const e of view.events) {
    assert.equal(e.data.arguments, '{}')
    assert.doesNotMatch(JSON.stringify(publicEventText(events,e.seq,0,4000)),/private draft|private-trigger/)
  }
})
