import type { Context } from '@deepseek-ai/cordis'
import type { ContentBlock } from '@deepseek-ai/dsh-llm'
import type { Store } from '../vendor/superagent/src/app/store.ts'
import type { Tool } from '../vendor/superagent/src/app/tools/tool.ts'
import { record } from '../vendor/superagent/src/kv.ts'
import { z } from 'zod'
import '@deepseek-ai/dsh-attachment'
import { RelayError, Id } from './contracts.ts'
import type { Agent } from '@deepseek-ai/dsh-agent'
import { once } from 'node:events'
import type { ServerResponse } from 'node:http'
export const UploadSchema = z
  .object({
    id: Id.optional(),
    name: z.string().min(1).max(200),
    mediaType: z.string().max(100),
    data: z.string().max(28_000_000),
  })
  .strict()
export type Media = {
  id: string
  name: string
  type: 'image' | 'file'
  bytes: number
}
type Saved = { owner: string; block: ContentBlock; media: Media }
const stores = new WeakMap<Context, MediaStore>()
export function mediaFor(ctx: Context) {
  const value = stores.get(ctx)
  if (!value) throw new RelayError(503, 'media_unavailable', '附件服务不可用。')
  return value
}
export class MediaStore {
  constructor(
    private ctx: Context,
    private store: Store,
  ) {
    stores.set(ctx, this)
  }
  async upload(owner: string, input: z.infer<typeof UploadSchema>) {
    if (/[\x00-\x1f\x7f]/.test(input.name))
      throw new RelayError(400, 'invalid_name', '附件名称无效。')
    if(input.id){const prior=this.store.get(record<Saved>(`relay:media:${input.id}`));if(prior){if(prior.owner!==owner)throw new RelayError(403,'media_owner','附件不属于当前账号');return prior.media}}
    const bytes = Buffer.from(input.data, 'base64')
    if (bytes.toString('base64') !== input.data)
      throw new RelayError(400, 'invalid_base64', '附件编码无效。')
    if (bytes.length > 20 * 1024 * 1024)
      throw new RelayError(413, 'file_too_large', '单个附件最大 20 MB。')
    const isImage = [
      'image/png',
      'image/jpeg',
      'image/webp',
      'image/gif',
    ].includes(input.mediaType)
    const attachment = isImage
      ? await this.ctx.attachments.saveImage({
          data: bytes,
          name: input.name,
          mediaType: input.mediaType as any,
        })
      : await this.ctx.attachments.saveFile({ data: bytes, name: input.name })
    const id = input.id ?? crypto.randomUUID(),
      type = isImage ? 'image' : 'file'
    const value: Saved = {
      owner,
      block: { type, attachment } as ContentBlock,
      media: { id, name: input.name, type, bytes: attachment.bytes },
    }
    this.store.set(record<Saved>(`relay:media:${id}`), value)
    return value.media
  }
  blocks(owner: string, ids: string[]) {
    return ids.map((id) => {
      const value = this.store.get(record<Saved>(`relay:media:${id}`))
      if (!value || value.owner !== owner)
        throw new RelayError(404, 'media_not_found', '附件不存在。')
      return value.block
    })
  }
  references(owner: string, ids: string[]) {
    return this.blocks(owner, ids).map((block, index) => ({
      id: ids[index],
      name: 'attachment' in block ? block.attachment.name : '附件',
      type: block.type,
    }))
  }
  metadata(owner: string, id: string) {
    const value = this.store.get(record<Saved>(`relay:media:${id}`))
    if (!value || value.owner !== owner)
      throw new RelayError(404, 'media_not_found', '附件不存在。')
    return value.media
  }
  async *bytes(
    owner: string,
    id: string,
    signal?: AbortSignal,
  ): AsyncIterable<Uint8Array> {
    const block = this.blocks(owner, [id])[0]!
    if (block.type === 'image') {
      yield (await this.ctx.attachments.readImage(block.attachment, signal))
        .data
      return
    }
    if (block.type === 'file') {
      yield* this.ctx.attachments.readFileStream(block.attachment, signal)
      return
    }
    throw new RelayError(404, 'media_not_found', '附件不存在。')
  }
  async content(owner: string, id: string, response: ServerResponse) {
    const media = this.metadata(owner, id),
      block = this.blocks(owner, [id])[0]!
    const abort = new AbortController()
    response.on('close', () => abort.abort())
    response.writeHead(200, {
      'Content-Type':
        block.type === 'image'
          ? block.attachment.mediaType
          : 'application/octet-stream',
      'Cache-Control': 'private, no-store',
      'X-Content-Type-Options': 'nosniff',
      'Content-Disposition': `${block.type === 'image' ? 'inline' : 'attachment'}; filename*=UTF-8''${encodeURIComponent(media.name)}`,
    })
    try {
      for await (const chunk of this.bytes(owner, id, abort.signal)) {
        if (!response.write(chunk))
          await once(response, 'drain', { signal: abort.signal })
      }
    } finally {
      response.end()
    }
  }
  async inspect(owner: string, id: string, offset: number, limit: number) {
    const block = this.blocks(owner, [id])[0]!
    if (block.type === 'image')
      return { name: block.attachment.name, image: block.attachment }
    // Text preview is bounded; binary documents can be materialized for the
    // node's existing document tools without assuming a host filesystem path.
    const decoder = new TextDecoder(),
      end = offset + limit + 1
    let text = ''
    for await (const chunk of this.bytes(owner, id)) {
      text += decoder.decode(chunk, { stream: true })
      if (text.length >= end) break
    }
    text += decoder.decode()
    return {
      name: this.metadata(owner, id).name,
      text: text.slice(offset, offset + limit),
      nextOffset: text.length > offset + limit ? offset + limit : null,
    }
  }
  async materialize(
    owner: string,
    id: string,
    agent: Agent,
    signal: AbortSignal,
  ) {
    this.blocks(owner, [id])
    const runtime =
      this.ctx.agentPresets.serviceFor(agent, 'subprocess') ??
      (!this.ctx.agentPresets.serviceFor(agent, 'ssh')
        ? this.ctx.subprocess
        : undefined)
    if (!runtime)
      throw new RelayError(503, 'node_unavailable', '附件所在执行节点不可用。')
    const script =
      'import os,sys,tempfile\nd=tempfile.mkdtemp(prefix="relay-attachment-")\np=os.path.join(d,sys.argv[1])\nwith open(p,"xb") as f:\n while True:\n  b=sys.stdin.buffer.read(65536)\n  if not b: break\n  f.write(b)\nprint(p)'
    const name = this.metadata(owner, id)
      .name.replace(/[\\/]/g, '_')
      .replace(/^\.+$/, 'attachment')
    const child = runtime.spawn({
      argv: [
        await runtime.resolveExecutable('python3', undefined, signal),
        '-c',
        script,
        name,
      ],
      cwd: agent.session.header.cwd ?? '/',
      stdio: {
        stdin: 'pipe',
        stdout: { maxBytes: 4096 },
        stderr: { maxBytes: 4096 },
      },
      graceMs: 1000,
      signal,
    })
    for await (const chunk of this.bytes(owner, id, signal)) {
      if (!child.stdin!.write(chunk))
        await once(child.stdin!, 'drain', { signal })
    }
    child.stdin!.end()
    const result = await child.done
    if (result.exitCode !== 0)
      throw new RelayError(503, 'materialize_failed', '附件未能写入执行节点。')
    return { path: child.collected.stdout!.readFrom(0).text.trim(), name }
  }

  grant(owner: string, ids: string[], project: string) {
    this.blocks(owner, ids)
    for (const id of ids) {
      const k = record<string[]>(`relay:media-projects:${id}`)
      this.store.set(k, [...new Set([...(this.store.get(k) ?? []), project])])
    }
  }
  allowedProjects(id: string) {
    return this.store.get(record<string[]>(`relay:media-projects:${id}`)) ?? []
  }
  owner(id: string) {
    return this.store.get(record<Saved>(`relay:media:${id}`))?.owner
  }
}

export const MediaReadSchema = z
  .object({
    id: Id,
    offset: z.number().int().nonnegative().default(0),
    limit: z.number().int().min(1).max(20000).default(4000),
  })
  .strict()
// Type-only erasure keeps the upstream schema contract without importing its app graph.
const tool = <S extends z.ZodType>(definition: Tool<S>): Tool =>
  definition as unknown as Tool
export function mediaTools(
  ctx: Context,
  agent: Agent,
  ownerFor: (id: string) => string,
): Tool[] {
  const media = mediaFor(ctx)
  return [
    tool({
      name: 'relay_attachment_read',
      description:
        '读取用户附加文件。图片返回原生视觉内容；文本分页读取。只使用实际用户输入提供的附件 id。',
      schema: MediaReadSchema,
      execute: async (args: z.infer<typeof MediaReadSchema>) =>
        media.inspect(ownerFor(args.id), args.id, args.offset, args.limit),
    }),
    tool({
      name: 'relay_attachment_save',
      description:
        '把用户附件写入当前执行节点临时目录，返回可供 Bash、文档工具读取的实际路径。任务初始方案批准后才可使用。',
      schema: z.object({ id: Id }).strict(),
      execute: async (args: { id: string }, signal: AbortSignal) =>
        media.materialize(ownerFor(args.id), args.id, agent, signal),
    }),
  ]
}
