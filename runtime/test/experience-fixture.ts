import type { Context } from '@deepseek-ai/cordis'
import {
  LlmAdapter,
  ToolCallId,
  type GenerateOptions,
  type StreamChunk,
} from '@deepseek-ai/dsh-llm'
import { setTimeout as delay } from 'node:timers/promises'
export const name = 'experience-fixture',
  inject = ['llm']
class Adapter extends LlmAdapter {
  async listModels(provider: string) {
    return ['quick', 'deep'].map((id) => ({
      provider,
      id,
      name: id,
      contextWindow: 100000,
    }))
  }
  async *stream(options: GenerateOptions): AsyncIterable<StreamChunk> {
    const input = options.messages
      .filter((message) => message.role === 'user')
      .flatMap((message) => message.content)
      .filter((block) => block.type === 'text')
      .map((block) => {
        try {
          return JSON.parse(block.text)
        } catch {
          return {}
        }
      })
      .findLast((value) => value.kind === 'human_input')
    if (input?.text === 'READ_ATTACHMENT') {
      const previous = options.messages.some(
        (message) =>
          message.role === 'tool' &&
          String(message.toolCallId) === 'experience-media',
      )
      if (!previous) {
        yield { type: 'block-start', index: 0, blockType: 'tool-call' }
        yield {
          type: 'block-end',
          index: 0,
          block: {
            type: 'tool-call',
            id: ToolCallId('experience-media'),
            name: 'relay_attachment_read',
            arguments: JSON.stringify({ id: input.attachments[0].id }),
          },
        }
        yield { type: 'finish', reason: { kind: 'tool-calls' } }
        return
      }
    }
    const answer = input?.text.startsWith('FAST_')
      ? input.text
      : input?.text === 'IMAGE_INPUT'
        ? options.messages.some(
            (message) =>
              message.role === 'user' &&
              message.content.some((block) => block.type === 'image'),
          )
          ? 'IMAGE_RECEIVED'
          : 'IMAGE_MISSING'
        : input?.text === 'READ_ATTACHMENT'
          ? 'ATTACHMENT_READ_DONE'
          : undefined
    if (answer) {
      yield { type: 'block-start', index: 0, blockType: 'text' }
      yield {
        type: 'block-end',
        index: 0,
        block: { type: 'text', text: answer },
      }
      yield { type: 'finish', reason: { kind: 'stop' } }
      return
    }
    yield { type: 'block-start', index: 0, blockType: 'text' }
    for (const text of ['正在分析。', ' 已读到输入。', ' 完整回答。']) {
      yield { type: 'text-delta', index: 0, text }
      await delay(250, undefined, { signal: options.signal })
    }
    yield {
      type: 'block-end',
      index: 0,
      block: { type: 'text', text: '正在分析。 已读到输入。 完整回答。' },
    }
    yield { type: 'finish', reason: { kind: 'stop' } }
  }
}
export function apply(ctx: Context) {
  ctx.llm.registerAdapter(['experience'], new Adapter())
}
