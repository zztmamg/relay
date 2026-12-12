import type { Context } from '@deepseek-ai/cordis'
import type { Agent } from '@deepseek-ai/dsh-agent'
import { LlmAdapter, ToolCallId, type GenerateOptions, type StreamChunk } from '@deepseek-ai/dsh-llm'
import { appendFile } from 'node:fs/promises'
import type { ChildProcess } from 'node:child_process'
import '@deepseek-ai/dsh-agent-preset-registry'
import '@deepseek-ai/dsh-ssh'

export const inject = ['llm', 'tools', 'agents', 'agentPresets']
function consumerCode(prefix = ''): string {
  return `const fs = await import('node:fs/promises');
const os = await import('node:os');
await fs.writeFile('${prefix}ptc-location.json', JSON.stringify({ host: os.hostname(), cwd: process.cwd(), uid: process.getuid() }));
console.log(await tools.skill({name:'node-proof'}));
console.log(await tools.bash({command: '/opt/relay/runtime/node/bin/node "../.agents/skills/node-proof/proof.mjs" ${prefix}skill-location.json', description: 'Run the node-local skill script'}));
console.log(await tools.read({file_path:'${prefix}ptc-location.json'}));
console.log(await tools.read({file_path:'${prefix}skill-location.json'}));
const path = await import('node:path');
console.log(await tools.mcp__nodefs__read_text_file({path:path.resolve('..', 'node-marker.txt')}));
await fs.writeFile('${prefix}source.ts', 'export function greet(name: string) { return name; }\\nexport const result = greet("node");\\n');
console.log('LSP_RESULT:' + JSON.stringify(await tools.lsp({operation:'goToDefinition',file_path:'${prefix}source.ts',line:2,character:23})));`
}
// Deterministic replies exercise actual DSH transports and execution worlds.
class NodeConsumerFixture extends LlmAdapter {
  async *stream(options: GenerateOptions): AsyncIterable<StreamChunk> {
    const history = JSON.stringify(options.messages)
    const child = options.messages.filter(message => message.role === 'user').flatMap(message => message.content)
      .find(block => block.type === 'text' && ['NODE_CHILD_ANALYSIS', 'NODE_CHILD_APPROVED'].includes(block.text))
    const childMode = child?.type === 'text' ? child.text : undefined
    let call: { id: string; name: string; args: object } | undefined
    if (options.model === 'router') {
      for (const message of options.messages) for (const block of message.content) {
        if (message.role !== 'user' || block.type !== 'text') continue
        try {
          const value = JSON.parse(block.text)
          if (value.kind === 'candidate' && !history.includes('route-' + value.trigger_id)) call = {
            id: 'route-' + value.trigger_id, name: 'orchestrator_route', args: { decisions: [{ kind: 'accept', trigger_id: value.trigger_id,
              title: 'Node consumer verification', worktree_name: 'node-consumers', acknowledgement: 'Verify the configured execution world.' }] },
          }
        } catch { /* ordinary text */ }
      }
    } else if (childMode === 'NODE_CHILD_APPROVED') {
      if (!history.includes('consumer-child-execute')) call = { id: 'consumer-child-execute', name: 'run_code', args: { description: 'Verify inherited node consumers', code: consumerCode('child-') } }
    } else if (!history.includes('ptc-denied')) call = { id: 'ptc-denied', name: 'run_code', args: { description: 'Verify approval gate', code: "await (await import('node:fs/promises')).writeFile('ptc-denied.txt', 'must not run')" } }
    else if (!history.includes('skill-body')) call = { id: 'skill-body', name: 'skill', args: { name: 'node-proof' } }
    else if (!history.includes('script-denied')) call = { id: 'script-denied', name: 'bash', args: { command: 'touch script-denied.txt', description: 'Verify script gate' } }
    else if (!history.includes('mcp-denied')) call = { id: 'mcp-denied', name: 'mcp__nodefs__write_file', args: { path: 'mcp-denied.txt', content: 'must not run' } }
    else if (!history.includes('lsp-denied')) call = { id: 'lsp-denied', name: 'lsp', args: { operation: 'goToDefinition', file_path: 'source.ts', line: 2, character: 23 } }
    else if (!childMode && !history.includes('consumer-analysis-child')) call = { id: 'consumer-analysis-child', name: 'subagent', args: { description: 'Verify child approval boundary', prompt: 'NODE_CHILD_ANALYSIS' } }
    else if (!childMode && !history.includes('consumer-plan')) call = { id: 'consumer-plan', name: 'relay_plan', args: {
      goal: 'Verify PTC and skill execution placement', scope: 'isolated node validation directory', acceptance: ['Node hostname and cwd match actual files'],
      steps: ['Wait for approval', 'Execute PTC and skill script on the node'], completionTarget: 'Verified node artifacts',
    } }
    else if (history.includes('Relay 平台已记录人工批准') && !history.includes('consumer-execute')) call = { id: 'consumer-execute', name: 'run_code', args: {
      description: 'Verify actual node consumer placement',
      code: consumerCode(),
    } }
    else if (!childMode && history.includes('consumer-execute') && !history.includes('consumer-execution-child')) call = { id: 'consumer-execution-child', name: 'subagent', args: { description: 'Verify approved child node consumers', prompt: 'NODE_CHILD_APPROVED' } }
    if (call) {
      const id = ToolCallId(call.id), args = JSON.stringify(call.args)
      yield { type: 'block-start', index: 0, blockType: 'tool-call' }
      yield { type: 'tool-call-delta', index: 0, id, name: call.name, argumentsDelta: args }
      yield { type: 'block-end', index: 0, block: { type: 'tool-call', id, name: call.name, arguments: args } }
      yield { type: 'finish', reason: { kind: 'tool-calls' } }
    } else {
      yield { type: 'block-start', index: 0, blockType: 'text' }
      yield { type: 'text-delta', index: 0, text: 'Consumer fixture settled.' }
      yield { type: 'block-end', index: 0, block: { type: 'text', text: 'Consumer fixture settled.' } }
      yield { type: 'finish', reason: { kind: 'stop' } }
    }
  }
}
export function apply(ctx: Context, config: { trace?: string } = {}) {
  ctx.llm.registerAdapter(['node-consumers'], new NodeConsumerFixture())
  const modes = new WeakMap<Agent, () => void>()
  const taskAgent = (agent: Agent) => agent.id.startsWith('worker-') || !!agent.session.header.parentSession
  const observed = new WeakSet<object>()
  ctx.on('agent/created', ({ agent }): undefined => {
    if (!config.trace || !taskAgent(agent)) return
    const peer = ctx.agentPresets.serviceFor(agent, 'ssh')
    if (!peer || observed.has(peer)) return
    observed.add(peer)
    const log = (value: object) => { void appendFile(config.trace!, JSON.stringify({ at: new Date().toISOString(), session: agent.id, ...value }) + '\n') }
    const request = peer.request.bind(peer)
    peer.request = ((...args: Parameters<typeof request>) => {
      const started = Date.now()
      return request(...args).then(value => { log({ method: args[0], ms: Date.now() - started }); return value }, error => { log({ method: args[0], ms: Date.now() - started, error: String(error) }); throw error })
    }) as typeof peer.request
    const child = (peer as unknown as { child?: ChildProcess }).child
    child?.stderr?.on('data', chunk => log({ stderr: String(chunk).slice(0,1000) }))
    child?.on('close', (code, signal) => log({ event: 'ssh_close', code, signal }))
  })
  const present = (agent: Agent, mode: 'native' | 'ptc') => { modes.get(agent)?.(); modes.set(agent, agent.ctx.tools.presentAs(mode)) }
  ctx.on('agent/created', ({ agent }): undefined => { if (taskAgent(agent)) present(agent, 'ptc') })
  ctx.on('session/event', (session, event) => {
    const agent = ctx.agents.get(session.id)
    if (!agent || !taskAgent(agent)) return
    if (event.type === 'tool/result' && ['ptc-denied', 'consumer-execute'].includes(event.data.message.toolCallId)) present(agent, 'native')
    if (event.type === 'user/message' && JSON.stringify(event.data.content).includes('Relay 平台已记录人工批准')) present(agent, 'ptc')
  })
}
