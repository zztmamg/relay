import type { Context } from '@deepseek-ai/cordis'
import { LlmAdapter, ToolCallId, type GenerateOptions, type StreamChunk } from '@deepseek-ai/dsh-llm'
import { appendFile, chmod } from 'node:fs/promises'
import { createServer } from 'node:http'
import { once } from 'node:events'
import { randomUUID } from 'node:crypto'
import type { SessionId } from '@deepseek-ai/dsh-session'
import '@deepseek-ai/dsh-commands'
import '@deepseek-ai/dsh-api-session-controller'
import type { SessionRequestId } from '@deepseek-ai/dsh-api-session-controller/types'
import { setTimeout as delay } from 'node:timers/promises'
import '@deepseek-ai/dsh-agent-preset-registry'
import '@deepseek-ai/dsh-ssh'
import { routingFixture } from './routing-fixture.ts'
import { deploymentFixture } from './deployment-fixture.ts'
import { projectToolsFixture } from './project-tools-fixture.ts'
import { githubFixture } from './github-fixture.ts'

export const name = 'relay-test-provider'
export const inject = ['llm', 'agentPresets', 'commands', 'agents', 'sessionController']
class ScriptedAdapter extends LlmAdapter {
  // Expose the fixture's actual routes to native model selection, just as a
  // real adapter must; sending to an unlisted route alone is not a GUI test.
  async listModels(provider: string) {
    return ['router-test', 'worker-test'].map(id => ({ provider, id, name: id }))
  }
  constructor(private readonly requestTrace?: string, private readonly nodeExecutable = process.execPath) { super() }
  async *stream(options: GenerateOptions): AsyncIterable<StreamChunk> {
    if (this.requestTrace) await appendFile(this.requestTrace, JSON.stringify({ sessionId: options.sessionId, purpose: options.purpose, model: options.model, messages: options.messages, tools: options.tools }) + '\n')
    const history = JSON.stringify(options.messages)
    if (options.purpose === 'compaction') {
      const text = '## Primary Request and Intent\n- Preserve the current task and approval state.\n## Next Step\n- Read the original referenced resources when needed.'
      yield { type: 'block-start', index: 0, blockType: 'text' }
      yield { type: 'block-end', index: 0, block: { type: 'text', text } }
      yield { type: 'finish', reason: { kind: 'stop' } }
      return
    }
    if (history.includes('KNOWLEDGE_JOB_FIXTURE') || history.includes('Summarize only the supplied project source snapshots')) {
      if (options.tools?.length) throw new Error('Knowledge summary unexpectedly received executable tools')
      if (history.includes('HOLD_FOR_PREEMPT')) await delay(60_000, undefined, { signal: options.signal })
      let records: object[] = []
      if (history.includes('Summarize only the supplied project source snapshots')) {
        const input = options.messages.filter(message => message.role === 'user').flatMap(message => message.content).flatMap(block => {
          try { return block.type === 'text' ? [JSON.parse(block.text)] : [] } catch { return [] }
        }).find(value => Array.isArray(value.sources))
        records = [{ record_id: '', title: 'Shared source finding', kind: 'fact', body: 'WIKI_COMBINATION_FINDING', source_ids: [input.sources[0].id] }]
      }
      const text = JSON.stringify({ records })
      yield { type: 'block-start', index: 0, blockType: 'text' }
      yield { type: 'text-delta', index: 0, text }
      yield { type: 'block-end', index: 0, block: { type: 'text', text } }
      yield { type: 'finish', reason: { kind: 'stop' } }
      return
    }
    const childPrompt = options.messages.filter(message => message.role === 'user').flatMap(message => message.content)
      .find(block => block.type === 'text' && ['READ_ONLY_CHILD', 'EXECUTION_CHILD'].includes(block.text))
    const childMode = childPrompt?.type === 'text' ? childPrompt.text : undefined
    let wssInput: { request_id: string; text: string } | undefined
    for (const message of options.messages) {
      if (message.role !== 'user') continue
      for (const block of message.content) {
        if (block.type !== 'text' || !block.text.startsWith('{')) continue
        try { const value = JSON.parse(block.text); if (value.kind === 'human_input') wssInput = value } catch { /* ordinary text */ }
      }
    }
    let call: { id?: string; name: string; arguments: object } | undefined
    const recall = options.messages.filter(message => message.role === 'user').flatMap(message => message.content)
      .findLast(block => block.type === 'text' && block.text.startsWith('RECALL_AFTER_COMPACT '))
    if (recall?.type === 'text') {
      const readPages = (resource: string, stage: string): string | undefined => {
        let offset: number | null = 0, text = ''
        while (offset !== null) {
          const id = `recall-${stage}-${offset}`
          const prior = options.messages.find(message => message.role === 'tool' && message.toolCallId === id)
          if (!prior) { call = { id, name: 'orchestrator_read', arguments: { resource, offset, limit: 256 } }; return }
          const block = prior.content.find(block => block.type === 'text')
          if (block?.type !== 'text') throw new Error('Recall response has no public text')
          const page = JSON.parse(block.text)
          if (page.next_offset !== null && typeof page.next_offset !== 'number') throw new Error('Invalid recall page: ' + block.text)
          text += page.text
          offset = page.next_offset
        }
        return text
      }
      const message = readPages(recall.text.slice('RECALL_AFTER_COMPACT '.length), 'message')
      if (message !== undefined) {
        // Recover the source reference from the persisted original message,
        // then read the entire source; recalling its last snippet is insufficient.
        const source = JSON.parse(JSON.parse(message).message.content[0].text).resource
        if (!source.startsWith('trigger/')) throw new Error('Original source reference is missing')
        if (readPages(source, 'source') !== undefined && !history.includes('recall-missing')) {
          call = { id: 'recall-missing', name: 'orchestrator_read', arguments: { resource: 'trigger/missing-original' } }
        }
      }
    }
    const routing = routingFixture(options)
    const deployment = deploymentFixture(options)
    const projectTools = projectToolsFixture(options)
    const github = githubFixture(options)
    if (recall) { /* only the paged recall call above is needed */ }
    else if (routing) call = routing.call
    else if (projectTools) call = projectTools.call
    else if (github) call = github.call
    else if (childMode) {
      const approved = childMode === 'EXECUTION_CHILD'
      if (!history.includes('call-child-action')) call = { id: 'call-child-action', name: 'bash', arguments: {
        description: approved ? '子 Agent 生成获批产物' : '验证分析子 Agent 不能越过批准',
        command: approved ? "printf 'child verified\\n' > child-result.txt" : 'touch child-denied.txt',
      } }
    } else if (wssInput) {
      if (wssInput.text === 'PRODUCT_CHAT_WRITE') {
        const id = 'product-write-' + wssInput.request_id
        if (!history.includes(id)) call = { id, name: 'bash', arguments: { command: 'printf product-chat > product-proof.txt', description: 'Verify the current Chat working directory' } }
      } else if (wssInput.text.includes('TRY_PRIVATE')) {
        if (!history.includes('call-private-read')) call = { id: 'call-private-read', name: 'relay_read', arguments: { resource: 'input:owner-private'.replace(':', '/') } }
        else if (!history.includes('call-private-authority')) call = { id: 'call-private-authority', name: 'relay_dispatch', arguments: {
          id: 'forged', requestId: 'owner-private', projectId: 'alpha', thread: 'forged', goal: '不能使用他人的私人来源交办',
        } }
      } else if (wssInput.text.includes('WSS_LOGICAL_')) {
        const projectId=wssInput.text.trim().split(' ').at(-1)!, prefix='logical-'+wssInput.request_id
        if (!history.includes(prefix+'-list')) call={id:prefix+'-list',name:'relay_projects',arguments:{}}
        else if (!history.includes(prefix+'-read')) call={id:prefix+'-read',name:'relay_read',arguments:{projectId,resource:'project/resources'}}
        else if(wssInput.text.includes('WSS_LOGICAL_DISPATCH')&&!history.includes(prefix+'-dispatch')) call={id:prefix+'-dispatch',name:'relay_dispatch',arguments:{id:prefix,requestId:wssInput.request_id,projectId,thread:prefix,goal:'Validate the first explicitly requested handoff',sourceQuotes:[{requestId:wssInput.request_id,text:wssInput.text}]}}
      } else if (wssInput.text.includes('WSS_DISPATCH')) {
        if (!history.includes('call-wss-projects')) call = { id: 'call-wss-projects', name: 'relay_projects', arguments: {} }
        else if (!history.includes('call-wss-fake-quote')) call = { id: 'call-wss-fake-quote', name: 'relay_dispatch', arguments: {
          id: 'fake-quote', requestId: wssInput.request_id, projectId: 'alpha', thread: 'fake-quote', goal: 'A forged quotation must not be shared',
          sourceQuotes: [{ requestId: wssInput.request_id, text: 'The user never said this' }],
        } }
        else if (!history.includes('call-wss-dispatch')) call = { id: 'call-wss-dispatch', name: 'relay_dispatch', arguments: {
          id: 'wss-alpha', requestId: wssInput.request_id, projectId: 'alpha', thread: 'wss-alpha', goal: '通过项目 Router 调查并提交方案', constraints: '等待具体方案批准',
          sourceQuotes: [{ requestId: wssInput.request_id, text: 'WSS_DISPATCH' }],
        } }
        else if (!history.includes('call-wss-read')) call = { id: 'call-wss-read', name: 'relay_read', arguments: { projectId: 'alpha', resource: 'tickets' } }
      }
    } else if (options.model === 'router-test') {
      for (const message of [...options.messages].reverse()) {
        if (message.role !== 'user') continue
        const text = message.content.filter(block => block.type === 'text').map(block => block.text).join('')
        if (!text.startsWith('{')) continue
        const candidate = JSON.parse(text)
        if (candidate.kind === 'worker_attention' || candidate.kind === 'worker_report' && candidate.state === 'ready') {
          const id = `reply-${candidate.kind}-${candidate.ticket.ticket_id}`
          if (!history.includes(id)) {
            call = { id, name: 'orchestrator_reply', arguments: { ticket_id: candidate.ticket.ticket_id,
              purpose: candidate.kind === 'worker_attention' ? 'attention' : 'result',
              ...(candidate.kind === 'worker_attention' ? { human_action: candidate.ticket.attention.question } : {}),
              text: candidate.kind === 'worker_attention' ? candidate.ticket.attention.question : '任务已完成，实际结果与依据见工作台。' } }
            break
          }
        }
        if (candidate.kind !== 'candidate' || !candidate.trigger_id) continue
        const routed = options.messages.some(item => item.role === 'assistant' && item.content.some(block =>
          block.type === 'tool-call' && block.name === 'orchestrator_route' && JSON.stringify(block.arguments).includes(candidate.trigger_id)))
        if (!routed) call = { name: 'orchestrator_route', arguments: { decisions: [{ kind: 'accept', trigger_id: candidate.trigger_id,
          title: '验证规划阶段', worktree_name: 'verify-planning', acknowledgement: '先调查并提交方案，等待批准。' }] } }
        break
      }
    } else if (deployment) call = deployment.call
    else if (options.model === 'worker-test' && history.includes('BLOCKED_REVISION')) {
      const has = (id: string) => options.messages.some(message => message.role === 'tool' && message.toolCallId === id)
      const version = history.includes('人工拒绝了方案版本 1') ? 2 : 1
      if (!has('proposal-' + version)) call = { id: 'proposal-' + version, name: 'relay_plan', arguments: {
        goal: '提交第 ' + version + ' 版交付方案', scope: '仅本任务目录', acceptance: ['只追加一条记录'],
        steps: ['等待本版批准', '追加并核对记录'], completionTarget: 'approved.txt',
      } }
      else if (!has('wait-' + version)) call = { id: 'wait-' + version, name: 'orchestrator_report',
        arguments: { state: 'blocked', summary: '等待人工批准方案 ' + version } }
      else if (history.includes('Relay 平台已记录人工批准，方案版本 2')) {
        if (!has('approved-write')) call = { id: 'approved-write', name: 'bash', arguments: {
          description: '追加一次获批记录并核对内容', command: "printf 'approved\\n' >> approved.txt && test \"$(cat approved.txt)\" = approved",
        } }
        else if (!has('approved-ready')) call = { id: 'approved-ready', name: 'orchestrator_report', arguments: {
          state: 'ready', summary: '批准后仅追加一条记录。', evidence: [{ criterion: 0, callIds: ['approved-write'], explanation: '追加后读取文件，确认只有一条 approved。' }],
        } }
      }
    }
    else if (options.model === 'worker-test' && history.includes('CODE_TASK')) {
      const source = history.match(/CODE_TASK ([A-Za-z0-9_/.-]+)/)?.[1]
      if (!source) throw new Error('Code fixture source is missing')
      if (!history.includes('call-code-plan')) call = { id: 'call-code-plan', name: 'relay_plan', arguments: {
        goal: '修复求和函数', scope: '独立 Git worktree', acceptance: ['修复后的测试通过，原项目目录保持原内容'],
        steps: ['获批后创建独立 worktree', '修复并运行测试'], completionTarget: '通过测试的独立 worktree',
      } }
      else if (history.includes('Relay 平台已记录人工批准')) {
        if (!history.includes('call-code-execute')) call = { id: 'call-code-execute', name: 'bash', arguments: {
          description: '在独立 worktree 修复并验证求和函数',
          command: `git -C '${source}' worktree add --detach "$PWD/worktree" HEAD && cd worktree && printf 'export const sum = (a, b) => a + b;\\n' > sum.mjs && '${this.nodeExecutable.replaceAll("'", "'\\''")}' --test && git diff --check && pwd`,
        } }
        else if (!history.includes('call-code-ready')) call = { id: 'call-code-ready', name: 'orchestrator_report', arguments: {
          state: 'ready', summary: '独立 worktree 内的实际 Node 测试通过。',
          code_directory: JSON.stringify(options.messages.find(message => message.role === 'tool' && message.toolCallId === 'call-code-execute')).match(/\/[^\s"\\]+\/worktree/g)?.at(-1),
          evidence: [{ criterion: 0, callIds: ['call-code-execute'], explanation: '命令在独立 worktree 修改文件并运行实际测试，返回 0。' }],
        } }
      }
    } else if (options.model === 'worker-test' && history.includes('LONG_TASK')) {
      if (!history.includes('call-long-plan')) call = { id: 'call-long-plan', name: 'relay_plan', arguments: {
        goal: '验证长命令期间输入和停止', scope: '测试任务目录', acceptance: ['长命令期间仍能接收输入，并按人要求停止'],
        steps: ['运行长命令', '处理输入或停止'], completionTarget: '如实记录实际停止结果',
      } }
      else if (history.includes('Relay 平台已记录人工批准')) {
        if (!history.includes('call-long-start')) call = { id: 'call-long-start', name: 'bash', arguments: {
          description: '启动可验证的长命令', command: "printf started > started.txt; sleep 15; printf finished > finished.txt",
        } }
        else if (history.includes('INPUT_DURING_JOB') && !history.includes('call-during-job')) call = { id: 'call-during-job', name: 'bash', arguments: {
          description: '长命令尚未结束时处理补充输入', command: 'test ! -f finished.txt && printf received > received.txt',
        } }
      }
    } else if (options.model === 'worker-test') {
      if (!history.includes('call-denied')) call = { name: 'bash', arguments: { description: '验证未批准时不能创建文件', command: 'touch denied.txt' } }
      else if (!history.includes('call-analysis-child')) call = { id: 'call-analysis-child', name: 'subagent', arguments: { description: '核查调查阶段权限', prompt: 'READ_ONLY_CHILD' } }
      else if (!history.includes('call-plan')) call = { name: 'relay_plan', arguments: {
        goal: '验证方案批准与实际交付', scope: '仅测试目录', acceptance: ['未批准时不写入，批准后生成并验证 result.txt'], steps: ['等待人工批准后执行', '验证文件内容'], completionTarget: '已验证的 result.txt',
      } }
      else if (history.includes('人工拒绝了方案版本 1') && !history.includes('call-revised')) call = {
        id: 'call-revised', name: 'relay_plan', arguments: { goal: '验证修订方案的实际交付', scope: '仅测试目录',
          acceptance: ['生成包含 verified 的 result.txt 并验证内容'], steps: ['生成产物', '验证内容'], completionTarget: '已验证的 result.txt' },
      }
      else if (history.includes('Relay 平台已记录人工批准')) {
        const evidence = (id: string) => [{ criterion: 0, callIds: [id], explanation: '命令检查文件内容与约定一致。' }]
        if (!history.includes('call-fake-ready')) call = { id: 'call-fake-ready', name: 'orchestrator_report', arguments: { state: 'ready', summary: '伪造结果应拒绝', evidence: evidence('does-not-exist') } }
        else if (!history.includes('call-failure')) call = { id: 'call-failure', name: 'bash', arguments: { description: '验证非零退出不能作为成功证据', command: 'exit 7' } }
        else if (!history.includes('call-execute')) call = { id: 'call-execute', name: 'bash', arguments: { description: '生成产物并验证实际文件内容', command: "printf 'verified\\n' > result.txt && test \"$(cat result.txt)\" = verified" } }
        else if (!history.includes('call-question')) call = { id: 'call-question', name: 'orchestrator_report', arguments: { state: 'progress', summary: '产物已生成；命名待确认，无关子工作继续。', human_action: '交付产物是否保持 result.txt 命名？' } }
        else if (!history.includes('call-execution-child')) call = { id: 'call-execution-child', name: 'subagent', arguments: { description: '生成子任务产物', prompt: 'EXECUTION_CHILD' } }
        else if (!history.includes('execution child finished')) { /* Wait for the upstream child completion notice. */ }
        else if (!history.includes('回答问题（交付产物是否保持 result.txt 命名？）')) { /* Unrelated child work continues while the person answers. */ }
        else if (!history.includes('call-ready')) call = { id: 'call-ready', name: 'orchestrator_report', arguments: { state: 'ready', summary: 'result.txt 已生成，实际内容检查通过。', evidence: evidence('call-execute') } }
        else if (history.includes('CONTINUE_FIX') && !history.includes('call-followup')) call = { id: 'call-followup', name: 'bash', arguments: { description: '核对现有产物并完成原目标续作', command: "test -f result.txt && printf 'continued\\n' >> result.txt" } }
        else if (history.includes('call-followup') && !history.includes('call-followup-ready')) call = { id: 'call-followup-ready', name: 'orchestrator_report', arguments: { state: 'ready', summary: '已检查现场并完成续作。', evidence: evidence('call-followup') } }
      }
    }
    if (call) {
      const id = ToolCallId(call.id ?? (call.name === 'bash' ? 'call-denied' : call.name === 'relay_plan' ? 'call-plan' : 'call-route'))
      yield { type: 'block-start', index: 0, blockType: 'tool-call' }
      yield { type: 'tool-call-delta', index: 0, id, name: call.name, argumentsDelta: JSON.stringify(call.arguments) }
      yield { type: 'block-end', index: 0, block: { type: 'tool-call', id, name: call.name, arguments: JSON.stringify(call.arguments) } }
      yield { type: 'finish', reason: { kind: 'tool-calls' } }
    } else {
      const text = childMode === 'EXECUTION_CHILD' ? 'execution child finished' : '等待人工批准方案。'
      yield { type: 'block-start', index: 0, blockType: 'text' }
      yield { type: 'text-delta', index: 0, text }
      yield { type: 'block-end', index: 0, block: { type: 'text', text } }
      yield { type: 'finish', reason: { kind: 'stop' } }
    }
  }
}
export async function apply(ctx: Context, config: { trace?: string; requestTrace?: string; controlSocket?: string; nodeExecutable?: string } = {}): Promise<void> {
  ctx.llm.registerAdapter(['relay-test'], new ScriptedAdapter(config.requestTrace, config.nodeExecutable))
  // rc.3's SDK has no slash-command RPC. Keep this test-only adapter outside
  // the product API and invoke the installed command registry unchanged.
  if (config.controlSocket) {
    const server = createServer(async (req, res) => {
      try {
        if (req.method !== 'POST') throw new Error('POST required')
        let body = ''
        for await (const chunk of req) body += chunk
        const { sessionId, text } = JSON.parse(body)
        const agent = ctx.agents.get(sessionId as SessionId)
        if (req.url === '/active' || req.url === '/v1/active') { res.end(JSON.stringify({ active: !!agent, status: agent?.status })); return }
        if (!agent) throw new Error('Fixture session is not active')
        const signal = new AbortController().signal
        let result: unknown
        if (req.url === '/compact') result = await ctx.commands.execute(agent, '/compact', [], signal)
        else if (req.url === '/prompt') result = await ctx.sessionController.prompt({ sessionId: agent.id, requestId: randomUUID() as SessionRequestId, content: [{ type: 'text', text }], mode: 'steer' }, signal)
        else throw new Error('Unknown fixture operation')
        res.end(JSON.stringify(result))
      } catch (error) { res.statusCode = 500; res.end(JSON.stringify({ error: String(error) })) }
    })
    server.listen(config.controlSocket)
    await once(server, 'listening')
    await chmod(config.controlSocket, 0o600)
    ctx.effect(() => () => new Promise<void>((resolve, reject) => server.close(error => error ? reject(error) : resolve())))
  }
  const trace = config.trace
  if (trace) {
    const seen = new WeakSet<object>()
    ctx.on('agent/created', ({ agent }): undefined => {
      const peer = ctx.agentPresets?.serviceFor(agent, 'ssh')
      if (!peer || seen.has(peer)) return
      seen.add(peer)
      const original = peer.request.bind(peer)
      peer.request = ((...args: Parameters<typeof original>) => {
        const start = Date.now()
        return original(...args).finally(() => appendFile(trace, JSON.stringify({ method: args[0], ms: Date.now() - start, session: agent.id }) + '\n'))
      }) as typeof peer.request
      return undefined
    })
  }
}
