import type { Context } from '@deepseek-ai/cordis'
import { createScope } from '@deepseek-ai/dsh-scope'
import { z } from 'zod'
import type { Nodes } from './nodes.ts'
import { Id, RelayError } from './contracts.ts'
import type { Tool } from '../vendor/superagent/src/app/tools/tool.ts'

// Existing node files stay on their node. Reads use the installed native SSH
// filesystem provider; no upload, copied corpus, or extra execution node.
const tool = <S extends z.ZodType>(definition: Tool<S>): Tool =>
  definition as unknown as Tool
export function nodeFileTools(
  ctx: Context,
  nodes: Nodes,
  allowed: (id: string) => Promise<boolean>,
): Tool[] {
  return [
    tool({
      name: 'relay_nodes',
      description:
        '列出当前可用的共享或自有节点。引用文件时保留 nodeId 和绝对路径；文件不需要重新上传。',
      schema: z.object({}).strict(),
      execute: async () => {
        const entries = [
          { id: 'local', name: '控制节点' },
          ...nodes.configs.map((node) => ({
            id: node.id,
            name: node.ssh.host.replace(/^.*@/, ''),
            ssh: node.ssh.host,
          })),
        ]
        const result = []
        for (const node of entries)
          if (await allowed(node.id)) result.push(node)
        return {
          nodes: result,
          reference: '节点名:/绝对路径',
          guidance:
            '同节点直接读取。跨节点可用 relay_node_read，通过已接入的 SSH 读取；有连接条件时也可直接 Bash SSH。不要要求用户重新上传已有节点文件。',
        }
      },
    }),
    tool({
      name: 'relay_node_read',
      description:
        '通过节点原生文件系统/SSH，直接读取或列出 nodeId:/绝对路径。文本按字节分页，图片返回原生视觉内容；无需用户上传。',
      schema: z
        .object({
          nodeId: Id,
          path: z.string().startsWith('/').max(4096),
          offset: z.number().int().nonnegative().default(0),
          limit: z.number().int().min(1).max(65536).default(16000),
        })
        .strict(),
      execute: async (args, signal) => {
        const nodeId =
          nodes.configs.find(
            (node) =>
              node.id === args.nodeId ||
              node.ssh.host.replace(/^.*@/, '') === args.nodeId,
          )?.id ?? args.nodeId
        if (!(await allowed(nodeId)))
          throw new RelayError(
            404,
            'node_not_found',
            '节点不存在或未向当前项目共享。',
          )
        const preset =
          nodeId === 'local' ? 'standard' : nodes.preset(nodeId, 'standard')
        await using lease = await ctx.agentPresets.acquireScope(preset)
        const scope = createScope(ctx, {}, { parent: lease.key })
        try {
          const fs =
            ctx.agentPresets.serviceFor(scope, 'fs') ??
            (nodeId === 'local' ? ctx.fs : undefined)
          if (!fs)
            throw new RelayError(
              503,
              'node_unavailable',
              '节点文件系统不可用。',
            )
          const target = await fs.resolve(args.path, { signal }),
            stat = await fs.stat(target, signal)
          if (!stat)
            throw new RelayError(404, 'file_not_found', '节点上的路径不存在。')
          const reference = `${args.nodeId}:${args.path}`
          if (stat.type === 'directory')
            return {
              nodeId,
              path: args.path,
              reference,
              entries: (await fs.listDir(target, signal))
                .slice(args.offset, args.offset + args.limit)
                .map((entry) => ({ name: entry.name, type: entry.type })),
            }
          const mediaType = (
            {
              png: 'image/png',
              jpg: 'image/jpeg',
              jpeg: 'image/jpeg',
              webp: 'image/webp',
              gif: 'image/gif',
            } as const
          )[args.path.split('.').at(-1)?.toLowerCase() as 'png']
          if (mediaType) {
            const data = await fs.readBytes(target, signal, 20 * 1024 * 1024)
            return {
              reference,
              image: await ctx.attachments.saveImage({
                data,
                name: args.path.split('/').at(-1),
                mediaType,
              }),
            }
          }
          const bytes = await fs.readByteRange(
            target,
            { offset: args.offset, length: args.limit },
            signal,
          )
          return {
            nodeId,
            path: args.path,
            reference,
            text: new TextDecoder().decode(bytes),
            nextOffset:
              bytes.length === args.limit ? args.offset + bytes.length : null,
          }
        } finally {
          await scope.dispose()
        }
      },
    }),
  ]
}
