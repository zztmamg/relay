import type { Context } from '@deepseek-ai/cordis'
import type { ChildProcess } from 'node:child_process'
import { createServer } from 'node:http'
import { chmod, appendFile } from 'node:fs/promises'
import { once } from 'node:events'
import { LlmAdapter, ToolCallId, type GenerateOptions, type StreamChunk } from '@deepseek-ai/dsh-llm'
import type { SessionId } from '@deepseek-ai/dsh-session'
import '@deepseek-ai/dsh-agent-preset-registry'
import '@deepseek-ai/dsh-ssh'

export const inject = ['llm', 'agents', 'agentPresets']
class DisconnectFixture extends LlmAdapter {
  constructor(private readonly trace: string) { super() }
  async *stream(options: GenerateOptions): AsyncIterable<StreamChunk> {
    await appendFile(this.trace, JSON.stringify({ model: options.model }) + '\n')
    const history = JSON.stringify(options.messages)
    let call: { id: string; name: string; args: object } | undefined
    if (options.model === 'router') {
      for (const message of options.messages) for (const block of message.content) {
        if (message.role !== 'user' || block.type !== 'text') continue
        try {
          const value = JSON.parse(block.text)
          if (value.kind === 'candidate' && !history.includes('route-' + value.trigger_id)) call = {
            id: 'route-' + value.trigger_id, name: 'orchestrator_route', args: { decisions: [{ kind: 'accept', trigger_id: value.trigger_id,
              title: 'Connection lifecycle fixture', worktree_name: 'disconnect', acknowledgement: 'Check the original node lifecycle.' }] },
          }
        } catch { /* ordinary input */ }
      }
    } else if (!history.includes('disconnect-plan')) call = { id: 'disconnect-plan', name: 'relay_plan', args: {
      goal: 'Verify node connection lifecycle', scope: 'Only this isolated task directory', acceptance: ['Inspect real node markers and failure state'],
      steps: ['Wait for approval', 'Run the isolated command'], completionTarget: 'Verified lifecycle facts',
    } }
    else if (history.includes('Relay 平台已记录人工批准') && !history.includes('disconnect-command')) call = {
      id: 'disconnect-command', name: 'bash', args: {
        command: history.includes('DISCONNECT_LONG')
          ? "printf 'once\\n' >> admitted.txt; printf '%s' $$ > command.pid; sleep 240; printf completed > finished.txt"
          : "printf independent > independent.txt",
        description: 'Run the explicitly approved isolated lifecycle command', timeout: 300000,
      },
    }
    if (call) {
      const id = ToolCallId(call.id), args = JSON.stringify(call.args)
      yield { type: 'block-start', index: 0, blockType: 'tool-call' }
      yield { type: 'tool-call-delta', index: 0, id, name: call.name, argumentsDelta: args }
      yield { type: 'block-end', index: 0, block: { type: 'tool-call', id, name: call.name, arguments: args } }
      yield { type: 'finish', reason: { kind: 'tool-calls' } }
    } else {
      yield { type: 'block-start', index: 0, blockType: 'text' }
      yield { type: 'text-delta', index: 0, text: 'Lifecycle fixture is awaiting inspection.' }
      yield { type: 'block-end', index: 0, block: { type: 'text', text: 'Lifecycle fixture is awaiting inspection.' } }
      yield { type: 'finish', reason: { kind: 'stop' } }
    }
  }
}

export async function apply(ctx: Context, config: { socket: string; trace: string }) {
  ctx.llm.registerAdapter(['disconnect-test'], new DisconnectFixture(config.trace))
  // Fault injection is confined to a test-owned private socket and that
  // session's original SSH child. No product endpoint or transport substitute.
  const server = createServer((req, res) => {
    const url = new URL(req.url!, 'http://fixture')
    const id = url.searchParams.get('session') ?? ''
    const agent = id.startsWith('worker-') ? ctx.agents.get(id as SessionId) : undefined
    const peer = agent && ctx.agentPresets.serviceFor(agent, 'ssh')
    const child = (peer as { child?: ChildProcess } | undefined)?.child
    const ok = req.method === 'POST' && url.pathname === '/disconnect' && !!child?.kill('SIGKILL')
    res.writeHead(ok ? 200 : 404, { 'content-type': 'application/json' }).end(JSON.stringify({ disconnected: ok }))
  })
  server.listen(config.socket)
  await once(server, 'listening')
  await chmod(config.socket, 0o600)
  ctx.effect(() => () => { server.close() })
}
