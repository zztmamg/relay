import test from 'node:test'
import assert from 'node:assert/strict'
import type { Context } from '@deepseek-ai/cordis'
import { sessionCatalog, sessionTreePending } from '../src/session-children.ts'

test('cold descendant jobs need original producer acknowledgements and catalog failures remain pending', async () => {
  let events: object[] = [], inherited = 0, unavailable = false, diagnostic = false
  let observations = 0, releases = 0
  const ctx = {
    get: () => ({ list: () => [] }),
    agents: { get: () => undefined },
    subagents: { listDescendants: async () => [
      { kind: 'child', id: 'child', parentId: 'root', mode: 'continuable' },
      diagnostic ? { kind: 'diagnostic', id: 'grandchild', parentId: 'child', reason: 'unavailable' }
        : { kind: 'child', id: 'grandchild', parentId: 'child', mode: 'continuable' },
    ] },
    sessionQuery: { observeSession: async (id: string) => {
      if (unavailable && id === 'grandchild') throw new Error('storage unavailable')
      observations++
      return { events: id === 'grandchild' ? events : [], inheritedEventCount: id === 'grandchild' ? inherited : 0,
        projections: { values: { subagentTiming: { lastTurnCompleted: true } } },
        [Symbol.dispose]() { releases++ },
      }
    } },
  } as unknown as Context
  const registered = { type: 'job/registered', data: { jobId: 'original-job', owner: 'grandchild' } }
  const settled = (producerReported: boolean) => ({ type: 'job/settled', data: { ...registered.data, status: 'failed', producerReported } })
  assert.equal(await sessionTreePending(ctx, 'root'), false)
  events = [registered]
  assert.equal(await sessionTreePending(ctx, 'root'), true, 'losing the live registry does not prove the job stopped')
  events = [registered, settled(false)]
  assert.equal(await sessionTreePending(ctx, 'root'), true, 'a force-failed record does not confirm producer cleanup')
  events = [registered, settled(true)]
  assert.equal(await sessionTreePending(ctx, 'root'), false)
  events = [{ ...registered, data: { ...registered.data, owner: 'unrelated-session' } }]
  assert.equal(await sessionTreePending(ctx, 'root'), false, 'copied events do not transfer job ownership')
  events = [registered]; inherited = 1
  assert.equal(await sessionTreePending(ctx, 'root'), false, 'inherited source events are not new child work')
  inherited = 0; unavailable = true
  assert.equal(await sessionTreePending(ctx, 'root'), true)
  unavailable = false; diagnostic = true
  const rows = await sessionCatalog(ctx, [{ sessionId: 'root', role: 'chat' }])
  assert.equal(rows.find(row => row.sessionId === 'grandchild')?.activity, 'unavailable')
  assert.equal(await sessionTreePending(ctx, 'root'), true)
  assert.equal(observations, releases, 'every native observation is released without resolving or waking an Agent')
})
