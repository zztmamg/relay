import assert from 'node:assert/strict'

type Reply = { status: number; body: any }
type Http = (method: string, path: string, data?: unknown, actor?: string) => Promise<Reply>
export async function verifyRouting(http: Http, eventually: <T>(read: () => Promise<T>, accept: (value: T) => boolean) => Promise<T>,
  project: object, foreignTicket: string) {
  const root = '/v1/projects/routing'
  assert.equal((await http('PUT', root, { ...project, id: 'routing' })).status, 200)
  const input = (id: string, threadId: string, text: string, actor = 'owner') => http('POST', `${root}/inputs`, { id, threadId, text, explicit: true, source: 'web' }, actor)
  const tasks = async () => (await http('GET', `${root}/tasks`)).body.tasks
  const history = async (id: string) => {
    const events: any[] = []
    let after = -1
    for (;;) {
      const page = await http('GET', `${root}/sessions/${id}?after=${after}`)
      if (page.status === 404 && after === -1) return []
      assert.equal(page.status, 200,JSON.stringify(page.body))
      events.push(...page.body.events)
      if (!page.body.hasMore) return events
      after = page.body.nextAfter
    }
  }
  await input('context-seed', 'context-thread', 'ROUTE_CONTEXT_SEED')
  await eventually(() => history('relay-router-routing'), events => events.some(event => event.type === 'tool/result'))
  const source = `ROUTE_PROBE DENY_TICKET ${foreignTicket} ` + '分页来源。'.repeat(450) + 'END_OF_ORIGINAL_SOURCE'
  const initial = await input('probe', 'probe-thread', source)
  assert.equal(initial.status, 202)
  const base = (await eventually(tasks, rows => rows.length === 1 && rows[0].plan))[0]
  const original = await history(base.sessionId)
  const pages = original.filter(event => event.type === 'tool/result' && event.data.callId.startsWith('probe-read-'))
    .map(event => JSON.parse(event.data.content[0].text)).sort((a, b) => a.offset - b.offset)
  assert.ok(pages.length > 1)
  assert.equal(pages.map(page => page.text).join(''), source)
  assert.equal(pages.at(-1).next_offset, null)
  assert.ok(pages.every(page => page.actor === 'owner'))
  assert.ok(original.some(event => event.type === 'tool/result' && event.data.callId === 'probe-denied' && event.data.isError))
  const router = await history('relay-router-routing')
  assert.ok(router.some(event => event.type === 'tool/result' && JSON.stringify(event.data).includes('END_OF_ORIGINAL_SOURCE')))
  assert.equal((await input('probe', 'probe-thread', source)).body.result, 'duplicate')
  assert.equal((await http('POST', `${root}/inputs`, { id: 'probe', threadId: 'probe-thread', text: source, explicit: true, source: 'im' })).status, 409)

  const context = await input('context-update', 'context-thread', 'ROUTE_CONTEXT_UPDATE', 'member')
  const withContext = await eventually(tasks, rows => rows.length === 2 && rows.every((row: any) => row.plan))
  assert.equal(withContext.find((row: any) => row.id === base.id).plan.version, 1)
  const contextEvent = (await eventually(() => history(base.sessionId), events => events.some(event => event.type === 'user/message' && JSON.stringify(event.data).includes('ROUTE_CONTEXT_UPDATE'))))
    .find(event => event.type === 'user/message' && JSON.stringify(event.data).includes('ROUTE_CONTEXT_UPDATE'))
  const contextMessage = JSON.parse(contextEvent.data.content[0].text)
  assert.equal(contextMessage.context, true)
  assert.equal(contextMessage.from, 'member')
  assert.equal(contextMessage.trigger_id, context.body.id)

  const attached = await input('attach', 'another-thread', `ROUTE_ATTACH ${base.id}`)
  await eventually(() => history(base.sessionId), events => events.some(event => event.type === 'user/message' && JSON.stringify(event.data).includes(attached.body.id)))
  assert.equal((await tasks()).length, 2)
  const outside = await input('outside', 'probe-thread', 'ROUTE_OTHER', 'member')
  const handedBack = await eventually(tasks, rows => rows.length === 3 && rows.some((row: any) => row.origin.triggerIds.includes(outside.body.id) && row.plan))
  const other = handedBack.find((row: any) => row.origin.triggerIds.includes(outside.body.id))
  assert.notEqual(other.id, base.id)
  assert.equal(other.plan.approval, undefined)
  const routed = await history('relay-router-routing')
  assert.ok(routed.some(event => event.type === 'user/message' && JSON.stringify(event.data).includes('handed_back') && JSON.stringify(event.data).includes(outside.body.id)))
  const shared = await input('shared', 'probe-thread', 'ROUTE_SHARED', 'member')
  for (const target of [base, other]) {
    const events = await eventually(() => history(target.sessionId), events => events.some(event => event.type === 'user/message' && JSON.stringify(event.data).includes(shared.body.id)))
    assert.equal(events.filter(event => event.type === 'user/message' && JSON.stringify(event.data).includes(shared.body.id)).length, 1)
  }
  assert.equal((await tasks()).length, 3)
  assert.equal((await input('shared', 'probe-thread', 'ROUTE_SHARED', 'member')).body.result, 'duplicate')

  const targetedInput = { id: 'targeted', threadId: 'probe-thread', ticketId: base.id, text: 'ROUTE_TARGETED', explicit: true, source: 'web' }
  const targeted = await http('POST', `${root}/inputs`, targetedInput, 'member')
  assert.equal(targeted.status, 202)
  const targetedEvents = await eventually(() => history(base.sessionId), events => events.some(event => event.type === 'user/message' && JSON.stringify(event.data).includes(targeted.body.id)) && events.at(-1)?.type === 'turn/end')
  assert.equal(targetedEvents.filter(event => event.type === 'user/message' && JSON.stringify(event.data).includes(targeted.body.id)).length, 1)
  assert.ok(!(await history(other.sessionId)).some(event => event.type === 'user/message' && JSON.stringify(event.data).includes(targeted.body.id)), 'a targeted discussion must not fan out to another subscribed Worker')
  assert.equal((await http('POST', `${root}/inputs`, targetedInput, 'member')).body.result, 'duplicate')
  assert.equal((await http('POST', `${root}/inputs`, { ...targetedInput, id: 'wrong-target', ticketId: foreignTicket }, 'member')).status, 409)
  assert.equal((await tasks()).length, 3)

  const held = await input('hold', 'batch-thread', 'ROUTE_HOLD')
  await eventually(() => history('relay-router-routing'), events => events.some(event => event.type === 'user/message' && JSON.stringify(event.data).includes(held.body.id)) && events.at(-1)?.type === 'turn/end')
  const first = await input('batch-one', 'batch-thread', 'ROUTE_BATCH 第一个人的原始要求', 'owner')
  const second = await input('batch-two', 'batch-thread', 'ROUTE_BATCH 第二个人的补充约束', 'member')
  await input('release', 'release-thread', 'ROUTE_RELEASE')
  const batched = (await eventually(tasks, rows => rows.some((row: any) => row.origin.triggerIds.includes(first.body.id) && row.plan)))
    .find((row: any) => row.origin.triggerIds.includes(first.body.id))
  assert.deepEqual(new Set(batched.origin.triggerIds), new Set([first.body.id, second.body.id]))
  assert.equal((await tasks()).length, 4)
  const batchEvents = await history(batched.sessionId)
  assert.ok(batchEvents.some(event => event.type === 'user/message' && JSON.stringify(event.data).includes('第一个人的原始要求') && JSON.stringify(event.data).includes('第二个人的补充约束')))
  const batchRouter = await history('relay-router-routing')
  const batchCard = batchRouter.filter(event => event.type === 'user/message').flatMap(event => event.data.content)
    .flatMap(block => { try { return [JSON.parse(block.text)] } catch { return [] } })
    .find(value => value.kind === 'candidate' && value.batch?.some((item: any) => item.trigger_id === first.body.id))
  assert.equal(batchCard.from, 'member')
  assert.equal(batchCard.batch[0].actor, 'owner')

  // The Go discussion may arrive before its original dispatch request reaches
  // the runtime. The original Effects row waits and binds exactly once.
  const pending = { id: 'pending-comment', targetInputId: 'pending-origin', threadId: 'pending-thread', text: 'ROUTE_PENDING_COMMENT', explicit: true, source: 'web' }
  assert.equal((await http('POST', `${root}/inputs`, pending, 'member')).body.result, 'waiting_worker')
  assert.equal((await http('GET', `${root}/inputs?id=pending-comment`)).body.receipts[0].state, 'waiting_worker')
  assert.equal((await http('POST', `${root}/inputs`, { ...pending, text: 'different comment' }, 'member')).status, 409)
  const pendingOrigin = await input('pending-origin', 'pending-thread', 'ROUTE_PENDING_ORIGIN')
  const pendingTask = (await eventually(tasks, rows => rows.some((row: any) => row.origin.triggerIds.includes(pendingOrigin.body.id) && row.plan)))
    .find((row: any) => row.origin.triggerIds.includes(pendingOrigin.body.id))
  const delivered = await eventually(() => http('GET', `${root}/inputs?id=pending-comment`), result => ['delivered', 'processed'].includes(result.body.receipts?.[0]?.state))
  assert.equal(delivered.body.receipts[0].ticketId, pendingTask.id)
  await http('POST', `${root}/inputs`, pending, 'member')
  assert.equal((await history(pendingTask.sessionId)).filter(event => event.type === 'user/message' && JSON.stringify(event.data).includes('ROUTE_PENDING_COMMENT')).length, 1)
  assert.equal((await tasks()).length, 5)

  const declined = { ...pending, id: 'declined-comment', targetInputId: 'declined-origin', threadId: 'declined-thread', text: 'ROUTE_DECLINED_COMMENT' }
  assert.equal((await http('POST', `${root}/inputs`, declined, 'member')).status, 202)
  await input('declined-origin', 'declined-thread', 'ROUTE_IGNORE')
  const declinedReceipt = await eventually(() => http('GET', `${root}/inputs?id=declined-comment`), result => result.body.receipts?.[0]?.state === 'failed')
  assert.match(declinedReceipt.body.receipts[0].reason, /未将本条消息建立为任务/)
  assert.equal((await tasks()).length, 5, 'declined discussion cannot create an independent task')

  assert.equal((await http('POST', `${root}/tasks/${pendingTask.id}/stop`, {})).status, 200)
  const stopped = { ...pending, id: 'stopped-comment', text: 'ROUTE_STOPPED_COMMENT' }
  assert.equal((await http('POST', `${root}/inputs`, stopped, 'member')).status, 202)
  const stoppedReceipt = await eventually(() => http('GET', `${root}/inputs?id=stopped-comment`), result => result.body.receipts?.[0]?.state === 'failed')
  assert.match(stoppedReceipt.body.receipts[0].reason, /明确终止/)
  assert.ok(!(await history(pendingTask.sessionId)).some(event => event.type === 'user/message' && JSON.stringify(event.data).includes('ROUTE_STOPPED_COMMENT')))
  assert.equal((await tasks()).length, 5)
  const sourceEvent = original.find(event => event.type === 'tool/result' && JSON.stringify(event.data).includes('END_OF_ORIGINAL_SOURCE'))
  assert.ok(sourceEvent)
  return { worker: base.sessionId as string, resource: `ticket/${base.id}/message/${sourceEvent.seq}`, source,
    settledDiscussions: [pending.id, declined.id, stopped.id] }
}
