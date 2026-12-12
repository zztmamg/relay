import { z } from 'zod'
import { tool, type Tool } from '../vendor/superagent/src/app/tools/tool.ts'
import { Id, RelayError } from './contracts.ts'
import type { Planning } from './planning.ts'
import type { Platform } from './platform.ts'

// The Go MCP SDK owns transport and authentication. These stable entrypoints
// reuse its bound schemas and results without giving credentials to a node.
export function projectTools(platform: Platform | undefined, projectId: string, ticketId: string, planning: Planning): Tool[] {
  const path = `/v1/project-tools/${encodeURIComponent(projectId)}/${encodeURIComponent(ticketId)}`
  return [
    tool({ name: 'relay_project_tools', description: '读取项目已开放 MCP 工具、参数 schema、服务 revision 和不可用原因。目录读取不授予执行权限。',
      schema: z.object({}).strict(), execute: async (_args, signal) => platform
        ? platform.request(path, signal) : { tools: [], servers: [], message: '平台项目工具未配置。' } }),
    tool({ name: 'relay_project_tool', description: '调用项目工具目录中的具体工具与服务版本。id 标识一次逻辑调用，同 id 重试不重做未知外部动作；收到 unknown 应先核对，不换 id 盲重试。',
      schema: z.object({ id: Id, serverId: Id, revision: z.number().int().positive(), name: z.string().min(1), arguments: z.record(z.string(), z.json()) }).strict(),
      execute: async ({ id, serverId, revision, name, arguments: args }, signal) => {
        const plan = planning.get(ticketId)
        if (!platform || !plan?.approval) throw new RelayError(409, 'approval_required', '项目工具执行需要当前有效方案批准与平台连接。')
        const result = await platform.request<{ status: string; is_error?: boolean; content?: unknown[]; structured_content?: unknown }>(path, signal,
          { id, server_id: serverId, revision, name, arguments: args, plan_version: plan.version })
        if (result.status !== 'completed' || result.is_error) throw new RelayError(409, 'project_tool_failed', JSON.stringify(result.content ?? ['项目工具没有返回成功结果。']))
        return result
      } }),
  ]
}
