import type { Context } from '@deepseek-ai/cordis'
import { LlmAdapter, ToolCallId, type GenerateOptions, type StreamChunk } from '@deepseek-ai/dsh-llm'
import { appendFile } from 'node:fs/promises'

export const inject = ['llm']
const quote = (text: string) => "'" + text.replaceAll("'", "'\\''") + "'"
class JointFixture extends LlmAdapter {
  constructor(private readonly trace: string) { super() }
  async *stream(options: GenerateOptions): AsyncIterable<StreamChunk> {
    await appendFile(this.trace, JSON.stringify({ session: options.sessionId, messages: options.messages }) + '\n')
    const history = JSON.stringify(options.messages)
    const values = options.messages.filter(message => message.role === 'user').flatMap(message => message.content).flatMap(block => {
      try { return block.type === 'text' ? [JSON.parse(block.text)] : [] } catch { return [] }
    })
    const has = (id: string) => options.messages.some(message => message.role === 'tool' && message.toolCallId === id)
    let call: { id: string; name: string; args: object } | undefined
    let text = '等待各任务的方案批准和实际结果。'
    const input = values.find(value => value.kind === 'human_input')
    if (input) {
      const directory = input.text.match(/JOINT_REQUEST (\/[A-Za-z0-9_./-]+)/)?.[1]
      if (!directory) throw new Error('Joint request directory missing')
      const parts = ['alpha', 'beta', 'verify']
      const next = parts.find(part => !has('dispatch-' + part))
      if (next) call = { id: 'dispatch-' + next, name: 'relay_dispatch', args: { id: 'joint-' + next, requestId: input.request_id,
        projectId: next === 'beta' ? 'beta' : 'alpha', thread: 'joint-' + next,
        goal: `JOINT_PART ${next} ${directory}`, constraints: 'alpha-v1 和 beta-v1 必须由指定 verify 任务实际联合验证；分别等待方案批准。' } }
      else {
        const facts = values.filter(value => value.kind === 'project_reply' && value.replyKind === 'reply')
        const nextFact = facts.find(value => !has('read-' + value.ticketId))
        if (nextFact) call = { id: 'read-' + nextFact.ticketId, name: 'relay_read', args: { projectId: nextFact.projectId, resource: `ticket/${nextFact.ticketId}` } }
        else if (facts.some(value => value.text === 'Joint verify 已按目标完成。')) text = '指定验证任务已完成：alpha-v1 与 beta-v1 的真实契约联合检查通过。'
      }
    } else if (options.model === 'router') {
      const candidate = values.findLast(value => value.kind === 'candidate' && !has('route-' + value.trigger_id))
      if (candidate) {
        const part = JSON.stringify(candidate).match(/JOINT_PART (alpha|beta|verify)/)?.[1]
        if (!part) throw new Error('Joint candidate missing part')
        call = { id: 'route-' + candidate.trigger_id, name: 'orchestrator_route', args: { decisions: [{ kind: 'accept', trigger_id: candidate.trigger_id,
          title: 'Joint ' + part, worktree_name: 'joint-' + part, acknowledgement: '调查并提出本任务方案。' }] } }
      } else {
        const report = values.findLast(value => value.kind === 'worker_report' && value.state === 'ready' && !has('reply-' + value.ticket.ticket_id))
        if (report) call = { id: 'reply-' + report.ticket.ticket_id, name: 'orchestrator_reply', args: {
          purpose: 'result', ticket_id: report.ticket.ticket_id, text: `${report.ticket.title} 已按目标完成。` } }
      }
    } else {
      const match = history.match(/JOINT_PART (alpha|beta|verify) (\/[A-Za-z0-9_./-]+)/)
      if (!match) throw new Error('Joint worker scope missing')
      const [, part, directory] = match
      const acceptance = part === 'verify' ? '实际读取 alpha-v1 与 beta-v1 并验证契约一致' : `写入并读回 ${part}-v1 契约`
      if (!has('plan')) call = { id: 'plan', name: 'relay_plan', args: { goal: 'Joint ' + part, scope: directory,
        acceptance: [acceptance], steps: ['等待批准', acceptance], completionTarget: part === 'verify' ? '联合验证结果' : `${part}-v1 文件` } }
      else if (part === 'alpha' && !has('await-approval') && !history.includes('Relay 平台已记录人工批准')) {
        call = { id: 'await-approval', name: 'orchestrator_report', args: { state: 'blocked', summary: '等待人工批准方案' } }
      } else if (history.includes('Relay 平台已记录人工批准')) {
        const code = part === 'verify'
          ? `const fs = require('fs'), assert = require('assert/strict'); const a = JSON.parse(fs.readFileSync(${JSON.stringify(directory + '/alpha.json')})), b = JSON.parse(fs.readFileSync(${JSON.stringify(directory + '/beta.json')})); assert.equal(a.version,'alpha-v1'); assert.equal(b.version,'beta-v1'); assert.equal(a.contract,b.contract); console.log('JOINT_MATCH',a.version,b.version);`
          : `const fs = require('fs'); const path = ${JSON.stringify(directory + '/' + part + '.json')}; fs.writeFileSync(path, JSON.stringify({version:'${part}-v1',contract:'widgets/1'})); console.log(fs.readFileSync(path,'utf8'));`
        if (!has('execute')) call = { id: 'execute', name: 'bash', args: { command: `${quote(process.execPath)} -e ${quote(code)}`, description: acceptance } }
        else if (!has('ready')) call = { id: 'ready', name: 'orchestrator_report', args: { state: 'ready', summary: `${acceptance}；来源 ${directory}/alpha.json 与 ${directory}/beta.json。`,
          evidence: [{ criterion: 0, callIds: ['execute'], explanation: acceptance }] } }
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
      yield { type: 'text-delta', index: 0, text }
      yield { type: 'block-end', index: 0, block: { type: 'text', text } }
      yield { type: 'finish', reason: { kind: 'stop' } }
    }
  }
}
export function apply(ctx: Context, config: { trace: string }) { ctx.llm.registerAdapter(['joint-fixture'], new JointFixture(config.trace)) }
