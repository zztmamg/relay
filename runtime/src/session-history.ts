import type { Context } from '@deepseek-ai/cordis'
import type { SessionEvent, SessionId } from '@deepseek-ai/dsh-session'
import { SessionPersistenceNotFoundError } from '@deepseek-ai/dsh-session-persistence'
import { publicEventPage, publicEventText } from './transcript.ts'

// A pending DSH header may be visible before its first JSONL log. Reconcile
// that live Router only, once, retaining the caller's cursor. A missing log
// must never look like an empty conversation or cause redelivery of a prompt.
export async function projectSessionPage(ctx: Context, router: string, id: string, after: number, limit: number) {
  try { return await sessionPage(ctx, id, after, limit) }
  catch (error) {
    if (!(error instanceof SessionPersistenceNotFoundError) || error.sessionId !== id ||
        id !== router || !ctx.agents.get(id as SessionId)) throw error
    await ctx.sessionPersistence.flush()
    return sessionPage(ctx, id, after, limit)
  }
}

// Read forward from the durable cursor. Opening a conversation or expanding
// a tool result must not deserialize its entire session on every request.
export async function sessionPage(
  ctx: Context,
  id: string,
  after = -1,
  limit = 100,
) {
  const signal = AbortSignal.timeout(10000)
  await using handle = await ctx.sessionPersistence.open(
    id as SessionId,
    'read',
    { signal },
  )
  let cursor = after
  const events: SessionEvent[] = []
  while (true) {
    const chunk = await handle.read(cursor + 1, 128, { signal })
    if (!chunk.events.length)
      return { ...publicEventPage(events, after, limit), nextAfter: cursor }
    cursor = chunk.events.at(-1)!.seq
    events.push(
      ...chunk.events.filter(
        (event) =>
          [
            'user/message',
            'assistant/message',
            'tool/call',
            'tool/result',
            'tool/ptc-dispatch-start',
            'tool/ptc-dispatch',
            'subagent/catalog',
            'job/registered',
            'job/settled',
            'turn/start',
            'turn/end',
            'session/end-seed',
            'llm/retry',
            'llm/retry-started',
          ].includes(event.type) ||
          String(event.type).startsWith('compaction/'),
      ),
    )
    const page = publicEventPage(events, after, limit)
    if (page.hasMore) return page
    if (chunk.events.length < 128)
      return { ...page, nextAfter: page.hasMore ? page.nextAfter : cursor }
  }
}
export async function sessionEventText(
  ctx: Context,
  id: string,
  seq: number,
  offset: number,
  limit: number,
) {
  await using handle = await ctx.sessionPersistence.open(
    id as SessionId,
    'read',
  )
  return publicEventText((await handle.read(seq, 1)).events, seq, offset, limit)
}
