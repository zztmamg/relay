import type { Context } from '@deepseek-ai/cordis'
import { LlmAdapter, ToolCallId, type GenerateOptions, type StreamChunk } from '@deepseek-ai/dsh-llm'

export const name = 'pause-fixture'
export const inject = ['llm']
class Adapter extends LlmAdapter {
  async *stream(options: GenerateOptions): AsyncIterable<StreamChunk> {
    const values = options.messages.filter(m => m.role === 'user').flatMap(m => m.content).flatMap(b => {
      try { return b.type === 'text' ? [JSON.parse(b.text)] : [] } catch { return [] }
    })
    const seen = (id: string) => options.messages.some(m => m.role === 'tool' && m.toolCallId === id)
    let call: { id: string; name: string; args: object } | undefined
    let answer = 'PAUSE_FIXTURE_IDLE'
    if (options.sessionId?.startsWith('relay-router-')) {
      const candidate = values.findLast(v => v.kind === 'candidate')
      if (candidate && !seen('route-' + candidate.trigger_id)) call = { id: 'route-' + candidate.trigger_id, name: 'orchestrator_route', args: { decisions: [{ kind: 'accept', trigger_id: candidate.trigger_id, title: 'Pause lifecycle', worktree_name: 'pause', acknowledgement: 'Plan first' }] } }
    } else if (!seen('plan')) {
      call = { id: 'plan', name: 'relay_plan', args: { goal: 'Write proof after approval and explicit continuation', scope: 'Task directory', acceptance: ['proof.txt contains continued'], steps: ['Write proof'], completionTarget: 'Actual file' } }
    } else {
      const latest = values.findLast(v => v.trigger_id && typeof v.text === 'string')
      if (latest?.text === 'EXPLAIN_PAUSED') {
        if (!seen('forbidden-explanation-write')) call = { id: 'forbidden-explanation-write', name: 'bash', args: { command: 'printf wrong > forbidden.txt', description: 'Deliberately verify the paused guard' } }
        answer = 'EXPLANATION_ONLY'
      } else if (latest?.text === 'CONTINUE_PAUSED') {
        if (!seen('continue')) call = { id: 'continue', name: 'relay_continue', args: {} }
        else if (!seen('continued-write')) call = { id: 'continued-write', name: 'bash', args: { command: 'printf continued > proof.txt', description: 'Resume approved work' } }
        answer = 'CONTINUED_WORK'
      }
    }
    if (call) {
      const id = ToolCallId(call.id), args = JSON.stringify(call.args)
      yield { type: 'block-start', index: 0, blockType: 'tool-call' }
      yield { type: 'tool-call-delta', index: 0, id, name: call.name, argumentsDelta: args }
      yield { type: 'block-end', index: 0, block: { type: 'tool-call', id, name: call.name, arguments: args } }
      yield { type: 'finish', reason: { kind: 'tool-calls' } }
    } else {
      yield { type: 'block-start', index: 0, blockType: 'text' }
      yield { type: 'block-end', index: 0, block: { type: 'text', text: answer } }
      yield { type: 'finish', reason: { kind: 'stop' } }
    }
  }
}
export function apply(ctx: Context) { ctx.llm.registerAdapter(['pause-fixture'], new Adapter()) }
