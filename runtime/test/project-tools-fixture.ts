import type { GenerateOptions } from '@deepseek-ai/dsh-llm'

export function projectToolsFixture(options: GenerateOptions): { call?: { id: string; name: string; arguments: object } } | undefined {
  const history = JSON.stringify(options.messages)
  if (options.model !== 'worker-test' || !history.includes('MCP_TASK')) return undefined
  const has = (id: string) => options.messages.some(message => message.role === 'tool' && message.toolCallId === id)
  const call = (id: string, name: string, args: object) => ({ call: { id, name, arguments: args } })
  if (!has('mcp-catalog')) return call('mcp-catalog', 'relay_project_tools', {})
  const catalog = options.messages.find(message => message.role === 'tool' && message.toolCallId === 'mcp-catalog')
  const content = catalog?.content.find(block => block.type === 'text')
  if (content?.type !== 'text') throw new Error('MCP fixture catalog missing')
  const tool = JSON.parse(content.text).tools[0]
  if (!tool) throw new Error('MCP fixture tool not available')
  const args = { id: 'mcp-receipt', serverId: tool.server_id, revision: tool.revision, name: tool.name, arguments: { query: 'proof' } }
  if (!has('mcp-denied')) return call('mcp-denied', 'relay_project_tool', args)
  if (!has('mcp-plan')) return call('mcp-plan', 'relay_plan', { goal: 'Read the opened project resource', scope: 'Registered fixture MCP only', acceptance: ['MCP returns MCP_DELIVERY_FACT'], steps: ['Wait for approval', 'Read project tool'], completionTarget: 'Verified resource response' })
  if (!history.includes('Relay 平台已记录人工批准')) return {}
  if (!has('mcp-run')) return call('mcp-run', 'relay_project_tool', args)
  if (!has('mcp-repeat')) return call('mcp-repeat', 'relay_project_tool', args)
  if (!has('mcp-ready')) return call('mcp-ready', 'orchestrator_report', { state: 'ready', summary: 'Registered MCP returned the required fact', evidence: [{ criterion: 0, callIds: ['mcp-run'], explanation: 'Actual MCP response contains MCP_DELIVERY_FACT' }] })
  return {}
}
