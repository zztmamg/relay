import type { Context } from '@deepseek-ai/cordis'
import type { ServerResponse } from 'node:http'
import type { SessionId, SessionEvent } from '@deepseek-ai/dsh-session'
import {
  BlockAssembler,
  expandAssistantStream,
  type AssistantStreamRecord,
  type StreamChunk,
} from '@deepseek-ai/dsh-llm'
import { PartialArguments } from '@deepseek-ai/dsh-util-values'
import { publicEvents, publicContent } from './transcript.ts'
import { sessionChildren } from './session-children.ts'

const visibleProjectionKeys = [
  'modelSelection',
  'contextPressure',
  'contextBreakdown',
  'tokenUsage',
  'inbox',
  'compaction',
  'retry',
  'agentStatus',
]
function project(values: Record<string, unknown>): Record<string, any> {
  const result = Object.fromEntries(
    visibleProjectionKeys
      .filter((key) => values[key] !== undefined)
      .map((key) => [key, values[key]]),
  )
  const inbox = result.inbox as Record<string, any[]> | undefined
  if (inbox)
    result.inbox = Object.fromEntries(
      Object.entries(inbox).map(([key, items]) => [
        key,
        items.filter((item) => {
          try {
            return (
              JSON.parse(
                item.content
                  ?.filter((b: any) => b.type === 'text')
                  .map((b: any) => b.text)
                  .join(''),
              ).kind === 'human_input'
            )
          } catch {
            return false
          }
        }),
      ]),
    )
  return result
}

export const projectSessionValues = project

export async function sessionProjections(ctx: Context, sessionId: string) {
  try {
    const value = await ctx.sessionController.projections(
      { sessionId: sessionId as SessionId },
      AbortSignal.timeout(10_000),
    )
    return project(value?.values ?? {})
  } catch {
    return undefined
  }
}

// Native follow owns snapshots, cursors, reconnect baselines and generation.
// This adapter only removes private headers and formats public presentation.
export async function followSession(
  ctx: Context,
  sessionId: string,
  response: ServerResponse,
  authorize: () => Promise<void>,
  after?: number,
) {
  const abort = new AbortController()
  response.on('close', () => abort.abort())
  let assembler: BlockAssembler | undefined,
    attempt: string | undefined,
    pending = false
  const write = (value: unknown, cursor?: number) => {
    if (!abort.signal.aborted)
      response.write(
        `${cursor === undefined ? '' : `id: ${cursor}\n`}data: ${JSON.stringify(value)}\n\n`,
      )
  }
  const flush = () => {
    if (!pending || !assembler) return
    pending = false
    const blocks = assembler.blocks()
    const reply = blocks.find(
      (block) =>
        block.type === 'tool-call' && block.name === 'orchestrator_reply',
    )
    const partial = new PartialArguments()
    if (reply?.type === 'tool-call') partial.append(reply.arguments)
    const answer = partial.text('text')
    write({
      type: 'stream',
      attempt,
      content: answer
        ? [{ type: 'text', text: answer }]
        : publicContent(blocks),
    })
  }
  const timer = setInterval(flush, 50)
  let reading = false,
    children: Awaited<ReturnType<typeof sessionChildren>> = [],
    childrenAt = 0
  const status = async (refreshChildren = false) => {
    if (reading || abort.signal.aborted) return
    reading = true
    try {
      await authorize()
      const projections = await ctx.sessionController.projections(
        { sessionId: sessionId as SessionId },
        abort.signal,
      )
      if (refreshChildren || Date.now() - childrenAt > 10000) {
        children = await sessionChildren(ctx, sessionId)
        childrenAt = Date.now()
      }
      write({
        type: 'status',
        running: ctx.agents.get(sessionId as SessionId)?.status === 'running',
        projections: project(projections?.values ?? {}),
        children,
      })
    } catch (error) {
      if (!abort.signal.aborted) {
        const statusCode = (error as { status?: number }).status ?? 0
        ctx.logger?.warn?.('follow status failed (%s): %s', sessionId, String(error))
        write({
          type: 'error',
          terminal: [401, 403, 404].includes(statusCode),
          message: '会话状态暂不可读取，请重新连接。',
        })
        abort.abort()
      }
    } finally {
      reading = false
    }
  }
  const statusTimer = setInterval(() => void status(), 2000)
  let headed = false
  try {
    await authorize()
    response.writeHead(200, {
      'Content-Type': 'text/event-stream',
      'Cache-Control': 'no-cache',
      'X-Accel-Buffering': 'no',
    })
    headed = true
    for await (const frame of ctx.sessionController.follow(
      {
        address: { kind: 'session', sessionId: sessionId as SessionId },
        assistantStream: true,
        maxMessages: 40,
      },
      abort.signal,
    )) {
      if (frame.type === 'snapshot') {
        // Native follow supplies an exact cut. Recover the missed interval with
        // native backward pages before publishing this opening snapshot.
        if (after !== undefined && after < frame.cursor) {
          let before = frame.records[0]?.event.seq ?? frame.cursor + 1
          const pages: ReturnType<typeof publicEvents>[] = []
          while (before > after + 1) {
            const page = await ctx.sessionController.page(
              {
                address: { kind: 'session', sessionId: sessionId as SessionId },
                throughSeq: frame.cursor,
                beforeSeq: before,
                maxMessages: 100,
              },
              abort.signal,
            )
            const events = page.records.map(
              (record) => record.event,
            ) as SessionEvent[]
            if (!events.length) break
            pages.push(
              publicEvents(events.filter((event) => event.seq > after!)),
            )
            const next = events[0]!.seq
            if (!page.hasMore || next >= before) break
            before = next
          }
          for (const events of pages.reverse())
            write({ type: 'events', events })
        }
        write(
          {
            type: 'snapshot',
            sessionId,
            events: publicEvents(
              frame.records.map((record) => record.event) as SessionEvent[],
            ),
            cursor: frame.cursor,
            hasMore: frame.hasMore,
            projections: project(frame.projections.values),
          },
          frame.cursor,
        )
        const active = frame.assistantStream?.activeAttempt
        if (active) {
          assembler = new BlockAssembler()
          attempt = active.attemptId
          for (const value of expandAssistantStream(
            active.stream as AssistantStreamRecord[],
          ))
            assembler.push(value.chunk)
          pending = true
          flush()
        }
        void status()
      } else if (frame.type === 'event') {
        const events = publicEvents([frame.event as SessionEvent])
        write({ type: 'events', events }, frame.event.seq)
        const refreshChildren = [
          'subagent/catalog',
          'tool/call',
          'tool/result',
          'job/registered',
          'job/settled',
        ].includes(frame.event.type)
        if (
          refreshChildren ||
          [
            'turn/start',
            'turn/end',
            'compaction/start',
            'compaction/end',
          ].includes(frame.event.type)
        )
          void status(refreshChildren)
      } else {
        const value = frame.frame
        if (value.type === 'start') {
          assembler = new BlockAssembler()
          attempt = value.attemptId
          write({ type: 'stream', attempt, content: [] })
        }
        if (
          value.type === 'chunk' &&
          assembler &&
          attempt === value.attemptId
        ) {
          assembler.push(value.chunk as StreamChunk)
          pending = true
        }
        if (value.type === 'end' && attempt === value.attemptId) {
          flush()
          write({ type: 'stream-end', attempt })
          assembler = undefined
          attempt = undefined
        }
      }
    }
  } catch (error) {
    if (!headed) throw error
    if (!abort.signal.aborted) {
      const statusCode = (error as { status?: number }).status ?? 0
      ctx.logger?.warn?.('follow stream ended (%s): %s', sessionId, String(error))
      write({
        type: 'error',
        terminal: [401, 403, 404].includes(statusCode),
        message: '会话状态暂不可读取，请重新连接。',
      })
    }
  } finally {
    clearInterval(timer)
    clearInterval(statusTimer)
    abort.abort()
    response.end()
  }
}
