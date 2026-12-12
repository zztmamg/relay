import { sessionPage, sessionEventText } from './session-history.ts'
import type { Context } from '@deepseek-ai/cordis'
import Schema from '@deepseek-ai/schemastery'
import { createServer, type IncomingMessage, type ServerResponse } from 'node:http'
import { chmod, mkdir } from 'node:fs/promises'
import { join, isAbsolute } from 'node:path'
import { lock } from 'proper-lockfile'
import { z } from 'zod'
import { Store } from '../vendor/superagent/src/app/store.ts'
import { record } from '../vendor/superagent/src/kv.ts'
import { ActorSchema, ProjectSchema, InputSchema, RouteSchema, Id, mayAccess, RelayError, type ProjectConfig } from './contracts.ts'
import type { SessionId } from '@deepseek-ai/dsh-session'
import { ProjectRuntime } from './project.ts'
import { Nodes, NodeSchema } from './nodes.ts'
import { Wss, WssInputSchema } from './wss.ts'
import { Conversations, ConversationConfig } from './conversations.ts'
import { MemoryOperation } from './personal-memory.ts'
import { Models } from './models.ts'
import { Platform } from './platform.ts'
import { Access } from './access.ts'
import { DirectoryAdmission } from './directory-admission.ts'
import { NodeAdmission, NodeShareSnapshot } from './node-admission.ts'
import { sessionCatalog, sessionChildren } from './session-children.ts'
import { publicEventPage, publicEventText } from './transcript.ts'
import { prepareSocket } from './socket.ts'
import { MediaStore, UploadSchema } from './media.ts'
import { followSession } from './session-experience.ts'
import { SessionModels, sessionModel } from './session-models.ts'

export const name = 'relay-superagent'
export const inject = ['agents', 'agentPresets', 'agentDefaultModel', 'sessionController', 'sessionQuery', 'sessionPersistence', 'subagents', 'workspaceRegistry', 'workspaceFiles', 'workingDirectory', 'permissionPresets', 'tools', 'ptcRuntime', 'systemPrompt', 'skills', 'llm', 'fs', 'subprocess', 'credentials', 'configEditor', 'attachments']
export const Config = Schema.object({ stateDir: Schema.string().required(), socketPath: Schema.string().required(), nodes: Schema.array(Schema.any()).default([]), platformSocket: Schema.string() })
type Config = { stateDir: string; socketPath: string; nodes?: unknown[]; platformSocket?: string }
const projectKey = (id: string) => record<ProjectConfig>(`relay:project:${id}`)
const deletionKey = (id: string) => record<{ actorId: string; at: string; closed: boolean; unconfirmedStops?: { ticketId: string; nodeId: string; state: 'unknown'; at: string }[] }>(`relay:project-deletion:${id}`)

async function body(request: IncomingMessage, maxBytes = 1_048_576): Promise<unknown> {
  const chunks: Buffer[] = []
  let size = 0
  for await (const chunk of request) {
    size += chunk.length
    if (size > maxBytes) throw new RelayError(413, 'body_too_large', '请求内容过大。')
    chunks.push(Buffer.from(chunk))
  }
  try { return JSON.parse(Buffer.concat(chunks).toString('utf8')) }
  catch { throw new RelayError(400, 'invalid_json', '请求 JSON 无效。') }
}
function reply(response: ServerResponse, status: number, data: unknown): void {
  response.writeHead(status, { 'content-type': 'application/json; charset=utf-8', 'cache-control': 'no-store' })
  response.end(JSON.stringify(data))
}

export async function apply(ctx: Context, config: Config): Promise<void> {
  if (!isAbsolute(config.stateDir) || !isAbsolute(config.socketPath)) throw new Error('Relay runtime paths must be absolute')
  await mkdir(config.stateDir, { recursive: true, mode: 0o700 })
  const release = await lock(config.stateDir, { stale: 30_000, retries: 0 })
  const registry = new Store(join(config.stateDir, 'registry.sqlite'))
  const directories = new DirectoryAdmission(registry)
  const nodes = new Nodes(ctx, z.array(NodeSchema).parse(config.nodes ?? []))
  const projects = new Map<string, ProjectRuntime>()
  const conversations = new Map<string, Wss>()
  const platform = config.platformSocket ? new Platform(config.platformSocket) : undefined
  const access = platform ? new Access(platform) : undefined
  const media = new MediaStore(ctx,registry)
  const models = platform ? new Models(ctx, platform, registry) : undefined
  const selections = new SessionModels(ctx)
  const unboundAdmissions=new Map<string,NodeAdmission>()
  const admissionFor=(id:string)=>{
    const project=projects.get(id)
    if(project)return project.admission
    let admission=unboundAdmissions.get(id)
    if(!admission){admission=new NodeAdmission(registry,platform,id,'',`relay:unbound-admission:${id}`);unboundAdmissions.set(id,admission)}
    return admission
  }
  const projectSource = async (id: string, actor: z.infer<typeof ActorSchema>) => {
    if (!platform || !(await access!.projects(actor)).has(id)) throw new RelayError(404,'project_not_found','项目不存在或无访问权限。')
    const source=z.object({id:Id,name:z.string(),ownerId:z.string().min(1),members:z.array(z.string()).nullable(),nodeId:z.string(),directory:z.string().refine(isAbsolute)}).passthrough().parse(await platform.request(`/v1/project-resources/${encodeURIComponent(id)}`))
    if(source.id!==id||registry.get(deletionKey(id))||!(await access!.projects(actor)).has(id))throw new RelayError(404,'project_not_found','项目不存在或无访问权限。')
    return source
  }
  const projectOptions = (actor: z.infer<typeof ActorSchema>, conversation?: ConversationConfig) => {
    if (!platform) return {}
    const scope = conversation?.workspaceId ? '/v1/workspace-projects?' + new URLSearchParams({
      actor: actor.id, conversation: conversation.id, session: conversation.sessionId,
    }) : undefined
    const workspaceProjects = scope ? async () => {
      const response = await platform.request<{ projects: { id: string; name: string; needsDirectory?: boolean }[] }>(scope)
      return response.projects.filter(p => !registry.get(deletionKey(p.id)))
    } : undefined
    return {
      workspaceProjects,
      createProject: scope && conversation?.kind === 'assistant' && actor.role === 'owner'
        ? (input: { id: string; name: string; description: string; directory: string }) => platform.request(scope, undefined, input)
        : undefined,
      logicalProjects: async () => {
        const list = workspaceProjects ? await workspaceProjects() : await Promise.all([...(await access!.projects(actor))].map(async id => {
          // Legacy, unscoped conversations. A bad binding cannot hide other
          // projects or be confused with an empty project list.
          try {
            const source = await projectSource(id, actor)
            return { id, name: source.name, needsDirectory: false }
          } catch (error) {
            if (!(error instanceof z.ZodError)) throw error
            return { id, name: id, needsDirectory: true }
          }
        }))
        return list.map(p => ({ ...p, read: projects.has(p.id) ? 'tickets' : 'project/resources' }))
      },
      projectSource: (id:string)=>projectSource(id,actor),
      ensureProject: (id:string)=>ensureProject(id,actor),
      nodeShare: (id:string,nodeId:string)=>admissionFor(id).current(nodeId),
      nodeAllowed: async (nodeId: string) => {
        const snapshot = await platform.request<{ nodeOwners:{id:string;ownerId:string}[]; projectsByActor:Record<string,string[]>; nodeShares:{nodeId:string;projectId:string;state:string;requireApproval?:boolean}[] }>('/v1/access')
        if (snapshot.nodeOwners?.some(node => node.id === nodeId && node.ownerId === actor.id)) return true
        const linked = workspaceProjects ? new Set((await workspaceProjects()).map(p => p.id)) : undefined
        return snapshot.nodeShares?.some(share => share.nodeId === nodeId && share.state === 'active' && !share.requireApproval &&
          (!linked || linked.has(share.projectId)) && snapshot.projectsByActor?.[actor.id]?.includes(share.projectId)) ?? false
      },
    }
  }
  const productConversations = new Conversations(ctx, registry, config.stateDir, nodes, () => [...projects.values()], access ? actor => access.projects(actor) : undefined, projectOptions, platform)
  const foreground = () => [...projects.values()].some(project => project.busy()) || [...conversations.values(), ...productConversations.values.values()].some(wss => ctx.agents.get(wss.sessionId as SessionId)?.status === 'running')
  let booted = !models
  let booting: Promise<void> | undefined
  const bootstrap = () => booting ??= (async () => {
    if (booted) return
    await models!.sync()
    // A project that fails to start is logged and left out; it must not
    // take every other project and chat down with it.
    for (const project of projects.values()) if (!registry.get(deletionKey(project.config.id))) {
      try { project.start() } catch (error) { ctx.logger.error('Project %s did not start: %s', project.config.id, String(error)) }
    }
    for (const conversation of conversations.values()) conversation.start()
    booted = true
  })().finally(() => { booting = undefined })
  const wss = (actor: z.infer<typeof ActorSchema>) => {
    const migrated = [...productConversations.values.values()].find(value => value.sessionId === `relay-wss-${actor.id}`)
    if (migrated) return migrated
    let conversation = conversations.get(actor.id)
    if (!conversation) {
      registry.set(record(`relay:wss:${actor.id}`), actor)
      conversation = new Wss(ctx, actor, join(config.stateDir, 'private', actor.id), () => [...projects.values()], access ? () => access.projects(actor) : undefined, projectOptions(actor))
      conversations.set(actor.id, conversation)
      if (booted) conversation.start()
    } else Object.assign(conversation.actor, actor)
    return conversation
  }
  const create = (value: ProjectConfig) => {
    const project = new ProjectRuntime(ctx, value, join(config.stateDir, 'projects', value.id), nodes, platform, async message => {
      const product = [...productConversations.values.values()].find(item => item.sessionId === message.channel.address.sessionId)
      if (product) { await product.deliver(value.id, message); return }
      const actorId = message.channel.address.actorId
      const owner = registry.get(record<z.infer<typeof ActorSchema>>(`relay:wss:${actorId}`))
      if (!owner) throw new RelayError(404, 'wss_source_missing', '原私人交办入口不存在。')
      await wss(owner).deliver(value.id, message)
    }, directories)
    projects.set(value.id, project)
    return project
  }
  const ensureProject = async (id:string, actor:z.infer<typeof ActorSchema>) => {
    if (!platform) {
      const existing=projects.get(id)
      if(!existing||!mayAccess(existing.config,actor))throw new RelayError(404,'project_not_found','项目不存在或无访问权限。')
      existing.assertOpen();return existing
    }
    const source=await projectSource(id,actor), existing=projects.get(id)
    if(existing){existing.assertOpen();return existing}
    const value=ProjectSchema.parse({id:source.id,name:source.name,ownerId:source.ownerId,members:source.members??[],nodeId:source.nodeId||'local',directory:join(source.directory,'.relay','tasks'),sourceDirectory:source.directory})
    if(value.nodeId!=='local'&&!nodes.get(value.nodeId))throw new RelayError(409,'node_unconfigured','此节点的 DSH 环境未装配。')
    await models?.sync();await ProjectRuntime.validateModels(ctx,value)
    await projectSource(id,actor)
    if(!projects.has(id)){registry.set(projectKey(id),value);create(value).start()}
    return projects.get(id)!
  }
  const server = createServer((request, response) => {
    void handle(request, response).catch(error => {
      if(response.headersSent){response.end();return}
      if (ctx.attachments.isAttachmentError(error)) {reply(response,400,{error:'invalid_attachment',message:'附件格式无效或所选模型无法读取该附件。'});return}
      if (error instanceof RelayError) reply(response, error.status, { error: error.code, message: error.message })
      else if (error instanceof z.ZodError) { ctx.logger.warn('Relay bridge rejected a request: %s', error.message); reply(response, 400, { error: 'invalid_request', message: '请求内容不完整或格式不正确：' + error.issues.slice(0, 3).map(issue => issue.path.join('.') || '请求').join('、') }) }
      else { ctx.logger.error('Relay bridge: %s', String(error)); if(response.headersSent){response.end();return}; reply(response, 500, { error: 'runtime_error', message: String(error) }) }
    })
  })
  async function handle(request: IncomingMessage, response: ServerResponse) {
    const url = new URL(request.url ?? '/', 'http://relay.local')
    if (url.pathname === '/v1/bootstrap' && request.method === 'POST') {
      await bootstrap(); reply(response, 200, { ready: booted }); return
    }
    if (url.pathname === '/v1/health' && request.method === 'GET') {
      reply(response, 200, { version: 1, runtime: 'dsh', dshVersion: '0.2.1-rc.3', projects: projects.size, ready: booted }); return
    }
    // This socket is private to the Go control process. It is not an HTTP
    // listener exposed to browsers, models, execution nodes or IM senders.
    const path = url.pathname.split('/').filter(Boolean)
    const actor = ActorSchema.parse({ id: request.headers['x-relay-actor'], role: request.headers['x-relay-role'] })
    if (url.pathname === '/v1/node-readiness' && request.method === 'POST') {
      // Compare only controller-supplied registrations. No SSH connection,
      // model sync or disclosure of the runtime's other nodes.
      const expected = z.array(z.object({ id: z.string(), host: z.string() })).parse(await body(request))
      reply(response, 200, { registered: ['local', ...expected.filter(n => nodes.registered(n.id, n.host)).map(n => n.id)] })
      return
    }
    if (path[0] === 'v1' && path[1] === 'nodes') {
      if (access) await access.manageNode(actor, path[2] === 'deployment' && request.method === 'GET' ? undefined : Id.parse(path[2]))
      else if (actor.role !== 'owner') throw new RelayError(403, 'owner_required', '节点管理权限不可确认。')
      if (path.length === 3 && path[2] === 'deployment' && request.method === 'GET') {
        const { rgPath } = await import('@vscode/ripgrep')
        reply(response, 200, { searchExecutable: rgPath }); return
      }
      if (path.length === 3 && request.method === 'PUT') {
        const node = NodeSchema.parse(await body(request))
        if (node.id !== path[2]) throw new RelayError(400, 'node_id_mismatch', '节点身份不一致。')
        await nodes.add(node)
        reply(response, 200, { id: node.id, ready: true }); return
      }
      if (path.length === 3 && request.method === 'DELETE') {
        const id = Id.parse(path[2])
        for (const project of projects.values()) {
          if (project.config.nodeId === id) throw new RelayError(409, 'node_in_use', `节点仍关联项目“${project.config.name}”，请先处理项目。`)
        }
        await nodes.remove(id)
        reply(response, 200, { ok: true }); return
      }
      throw new RelayError(404, 'not_found', '节点接口不存在。')
    }
    const permitted = await access?.projects(actor)
    const allowed = (project: ProjectRuntime) => permitted ? permitted.has(project.config.id) : mayAccess(project.config, actor)
    await bootstrap()
    if(path[0]==='v1'&&path[1]==='media') {
      if(path.length===2&&request.method==='POST'){reply(response,200,await media.upload(actor.id,UploadSchema.parse(await body(request,30_000_000))));return}
      if((path.length===3||path.length===4&&path[3]==='content')&&request.method==='GET'){const id=Id.parse(path[2]);const shared=media.allowedProjects(id).some(id=>permitted?permitted.has(id):[...projects.values()].some(p=>p.config.id===id&&mayAccess(p.config,actor)));const owner=shared?media.owner(id)??actor.id:actor.id;if(path.length===4)await media.content(owner,id,response);else reply(response,200,media.metadata(owner,id));return}
      if(path.length===3&&path[2]==='validate'&&request.method==='POST'){const input=z.object({ids:z.array(Id).max(10)}).parse(await body(request));media.blocks(actor.id,input.ids);reply(response,200,{ok:true});return}
      if(path.length===3&&path[2]==='grant'&&request.method==='POST'){const input=z.object({ids:z.array(Id).max(10),projectId:Id}).parse(await body(request));if(permitted?!permitted.has(input.projectId):![...projects.values()].some(p=>p.config.id===input.projectId&&mayAccess(p.config,actor)))throw new RelayError(404,'not_found','项目不存在');media.grant(actor.id,input.ids,input.projectId);reply(response,200,{ok:true});return}
    }
    if (path[0] === 'v1' && path[1] === 'sessions' && (path.length === 4 && path[3] === 'follow' || path.length === 5 && path[3] === 'attachments') && request.method === 'GET') {
      const id = z.string().min(1).max(300).refine(value=>!value.includes('/')&&!value.includes('\0')).parse(path[2])
      const authorize = async () => {
        const currentProjects = await access?.projects(actor)
        let current: string | undefined = id
        for (let depth = 0; current && depth < 32; depth++) {
          if ([...projects.values()].some(p => (currentProjects ? currentProjects.has(p.config.id) : mayAccess(p.config,actor)) && (p.masterId === current || p.list().some(t => t.sessionId === current)))) return
          if (current===`relay-wss-${actor.id}` || registry.keys('relay:conversation:').some(key => { const c = registry.get(record<ConversationConfig>(key)); return !!c && c.sessionId === current && c.owner.id === actor.id })) return
          try { current = (await ctx.sessionPersistence.stat(current as SessionId))?.header.parentSession } catch { break }
        }
        throw new RelayError(404, 'session_not_found', '会话不存在。')
      }
      if(path[3]==='attachments'){await authorize();const value=await ctx.sessionController.attachment({sessionId:id as SessionId,attachmentId:path[4] as any});response.writeHead(200,{'Content-Type':value.attachment.mediaType,'Cache-Control':'private, no-store','X-Content-Type-Options':'nosniff'});response.end(Buffer.from(value.data,'base64'));return}
      const cursor = request.headers['last-event-id'] ?? url.searchParams.get('after')
      const after = cursor == null ? undefined : z.coerce.number().int().min(-1).parse(cursor)
      await followSession(ctx, id, response, authorize, after); return
    }
    if(path[0]==='v1'&&path[1]==='sessions'&&path[2]&&path[3]==='events'&&(path.length===4||path.length===5)&&request.method==='GET') {
      const id=path[2],after=z.coerce.number().int().min(-1).parse(url.searchParams.get('after')??-1)
      const seq=path.length===5?z.coerce.number().int().nonnegative().parse(path[4]):undefined
      const limit=seq===undefined?z.coerce.number().int().min(1).max(200).parse(url.searchParams.get('limit')??100):100
      const textOffset=seq===undefined?0:z.coerce.number().int().nonnegative().parse(url.searchParams.get('offset')??0)
      const textLimit=seq===undefined?4000:z.coerce.number().int().min(1).max(20_000).parse(url.searchParams.get('limit')??4000)
      let current:string|undefined=id
      for(let depth=0;current&&depth<32;depth++) {
        const project=[...projects.values()].find(p=>allowed(p)&&(p.masterId===current||p.list().some(t=>t.sessionId===current)))
        if(project){reply(response,200,seq===undefined?await project.inspect(id,after,limit):await project.eventText(id,seq,textOffset,textLimit));return}
        const privateRoot=current===`relay-wss-${actor.id}`||registry.keys('relay:conversation:').some(key=>{const c=registry.get(record<ConversationConfig>(key));return !!c&&c.sessionId===current&&c.owner.id===actor.id})
        if(privateRoot){const meta=await ctx.sessionPersistence.stat(id as SessionId);reply(response,200,seq===undefined?{sessionId:id,parentSessionId:meta?.header.parentSession,...await sessionPage(ctx,id,after,limit),children:await sessionChildren(ctx,id)}:await sessionEventText(ctx,id,seq,textOffset,textLimit));return}
        try{current=(await ctx.sessionPersistence.stat(current as SessionId))?.header.parentSession}catch{break}
      }
      throw new RelayError(404,'session_not_found','会话不存在。')
    }
    if (path.length===3&&path[0]==='v1'&&path[1]==='history'&&request.method==='GET') {
      reply(response,200,await productConversations.history(actor,Id.parse(path[2]),z.string().max(2000).parse(url.searchParams.get('query')??''),z.coerce.number().int().min(1).max(30).parse(url.searchParams.get('limit')??10)));return
    }
    if (path[0] === 'v1' && path[1] === 'memory' && path[2]) {
      // Scope ownership is bound by the private Go endpoint; the runtime also
      // remembers the first authenticated owner to reject accidental reuse.
      const scope = Id.parse(path[2]), ownerKey = record<string>(`relay:memory-owner:${scope}`)
      const owner = registry.get(ownerKey)
      if (owner && owner !== actor.id) throw new RelayError(404, 'memory_not_found', '个人记忆不存在。')
      registry.set(ownerKey, actor.id)
      const memory = productConversations.memory(scope)
      if (path.length === 3 && request.method === 'GET') { reply(response, 200, memory.read()); return }
      if (path.length === 4 && path[3] === 'operations' && request.method === 'POST') { reply(response, 200, memory.apply(MemoryOperation.parse(await body(request)))); return }
      throw new RelayError(404, 'not_found', '接口不存在。')
    }
    if (path[0] === 'v1' && path[1] === 'conversations' && path[2]) {
      const id = Id.parse(path[2])
      if (path.length === 3 && request.method === 'PUT') {
        const input = ConversationConfig.parse(await body(request))
        if (input.id !== id || input.owner.id !== actor.id) throw new RelayError(403, 'forbidden', '会话不属于此身份。')
        // Retire the old in-memory adapter before adopting its same Session.
        const legacy = conversations.get(actor.id)
        if (legacy?.sessionId === input.sessionId) {
          if (ctx.agents.get(legacy.sessionId as SessionId)?.status === 'running') throw new RelayError(409, 'conversation_busy', '原个人会话仍在运行，收束后接入个人空间。')
          await legacy.stop(); conversations.delete(actor.id)
        }
        const value = productConversations.open(input), binding = productConversations.config(id)!
        reply(response, 200, { id, sessionId: value.sessionId, version: binding.version,
          context: { nodeId: binding.nodeId, directory: binding.cwd ?? '', projectId: binding.defaultProjectId ?? '' } }); return
      }
      const cfg = productConversations.config(id), value = productConversations.get(id)
      if (!cfg || !value || cfg.owner.id !== actor.id) throw new RelayError(404, 'conversation_not_found', '会话不存在。')
      if(path.length===4&&path[3]==='files'&&request.method==='GET'){reply(response,200,await value.files(url.searchParams.get('path')??'.',Number(url.searchParams.get('offset')??0),url.searchParams.get('version')??undefined,url.searchParams.get('download')==='true'));return}
      if(path.length===4&&path[3]==='fork'&&request.method==='POST') {
        const input=z.object({id:Id,atSeq:z.number().int().nonnegative().optional()}).strict().parse(await body(request))
        const originKey=record<{parent:string;atSeq?:number}>(`relay:fork:${input.id}`)
        const existing=productConversations.config(input.id)
        if(existing){const origin=registry.get(originKey);if(origin?.parent!==id||origin?.atSeq!==input.atSeq)throw new RelayError(409,'fork_conflict','分支标识已用于另一个位置');if(existing.owner.id!==actor.id)throw new RelayError(404,'not_found','分支不存在');reply(response,200,{sessionId:existing.sessionId,nodeId:existing.nodeId});return}
        const fork=await ctx.sessionController.fork({sessionId:cfg.sessionId as SessionId,atSeq:input.atSeq})
        registry.set(originKey,{parent:id,atSeq:input.atSeq})
        productConversations.open({...cfg,id:input.id,sessionId:fork.sessionId,kind:'chat',version:1})
        const model=(await sessionModel(ctx,cfg.sessionId)).next
        if(model)await selections.select({sessionId:fork.sessionId,...model})
        reply(response,200,{...fork,nodeId:cfg.nodeId});return
      }
      if(path.length===4&&path[3]==='queue'&&request.method==='POST') {
        const input=z.object({itemId:z.string().min(1),action:z.enum(['remove','steer','edit']),text:z.string().max(200000).optional()}).strict().parse(await body(request))
        const requestId=input.itemId.startsWith('dsh-superagent:')?input.itemId.slice('dsh-superagent:'.length):input.itemId
        if(value.pendingInput(requestId))throw new RelayError(409,'delivery_pending','正在交给助手，稍后再试。')
        const agent=await value.ensure()
        const pending=[...agent.inbox.nextStep,...agent.inbox.nextTurn].find(item=>item.id===input.itemId)
        if(!pending) {
          if(value.pendingInput(requestId))throw new RelayError(409,'delivery_pending','正在交给助手，稍后再试。')
          throw new RelayError(409,'already_consumed','助手已经读到这条了。要更正，直接再发一条。')
        }
        const original=pending.content.filter(b=>b.type==='text').map(b=>(b as any).text).join('')
        let parsed:any;try{parsed=JSON.parse(original)}catch{}
        if(parsed?.kind!=='human_input')throw new RelayError(403,'not_user_input','只能操作本人的待处理消息。')
        if(input.action==='edit') {
          if(!input.text?.trim())throw new RelayError(400,'empty_input','消息不能为空。')
          const {freezeMessage}=await import('@deepseek-ai/dsh-llm')
          const content=pending.content.map((block,index)=>index===0?{type:'text' as const,text:JSON.stringify({...parsed,text:input.text})}:block)
          if(!agent.inbox.replace(pending.id,freezeMessage({...pending,content})))throw new RelayError(409,'already_consumed','助手已经读到这条了。要更正，直接再发一条。')
          value.recordQueueChange(parsed.request_id,{text:input.text});
          await ctx.sessionPersistence.flush();reply(response,200,{accepted:true});return
        }
        const changed=await ctx.sessionController.updateQueue({sessionId:cfg.sessionId as SessionId,itemId:input.itemId as any,action:{kind:input.action}})
        value.recordQueueChange(parsed.request_id,input.action==='remove'?{withdrawn:true}:{mode:'steer'})
        reply(response,200,changed);return
      }
      if (path.length === 5 && path[3] === 'archive-source' && request.method === 'GET') {
        reply(response,200,await value.archiveSource(z.coerce.number().int().nonnegative().parse(path[4])));return
      }
      if (path.length === 3 && request.method === 'GET') { reply(response, 200, await value.inspect(z.coerce.number().int().min(-1).parse(url.searchParams.get('after') ?? -1), z.coerce.number().int().min(1).max(200).parse(url.searchParams.get('limit') ?? 100))); return }
      if (path.length === 4 && path[3] === 'inputs' && request.method === 'GET') {
        reply(response,200,{receipts:await value.inputReceipts(z.array(Id).min(1).max(100).parse(url.searchParams.getAll('id')))});return
      }
      if (path.length === 4 && path[3] === 'interrupt' && request.method === 'POST') { reply(response, 200, value.interrupt()); return }
      if (path.length === 4 && path[3] === 'inputs' && request.method === 'POST') {
        if(value.options.defaultProjectId)await admissionFor(value.options.defaultProjectId).refresh()
        reply(response, 202, await value.receive(WssInputSchema.parse(await body(request)))); return
      }
      if (path.length === 5 && path[3] === 'events' && request.method === 'GET') { reply(response, 200, await value.event(z.coerce.number().int().nonnegative().parse(path[4]), z.coerce.number().int().nonnegative().parse(url.searchParams.get('offset') ?? 0), z.coerce.number().int().min(1).max(20_000).parse(url.searchParams.get('limit') ?? 4000))); return }
      if (path.length === 4 && path[3] === 'model' && request.method === 'POST') { const model = RouteSchema.parse(await body(request)); await value.ensure(); reply(response, 200, await selections.select({ sessionId: value.sessionId as SessionId, ...model })); return }
      throw new RelayError(404, 'not_found', '接口不存在。')
    }
    if (url.pathname === '/v1/workload' && request.method === 'GET') { reply(response, 200, { busy: foreground() }); return }
    if (url.pathname === '/v1/models' && request.method === 'GET') {
      reply(response, 200, models ? await models.catalog() : { catalog: await ctx.sessionController.modelCatalog(), unavailable: [] }); return
    }
    if (path[0] === 'v1' && path[1] === 'wss') {
      const conversation = wss(actor)
      if (path.length === 4 && path[2] === 'archive-source' && request.method === 'GET') {
        reply(response, 200, await conversation.archiveSource(z.coerce.number().int().nonnegative().parse(path[3]))); return
      }
      if (path.length === 3 && path[2] === 'model' && request.method === 'POST') {
        const model = RouteSchema.parse(await body(request))
        await models?.sync()
        await conversation.ensure()
        reply(response, 200, await selections.select({ sessionId: conversation.sessionId as SessionId, ...model })); return
      }
      if (path.length === 2 && request.method === 'GET') {
        reply(response, 200, await conversation.inspect(z.coerce.number().int().min(-1).parse(url.searchParams.get('after') ?? -1),
          z.coerce.number().int().min(1).max(200).parse(url.searchParams.get('limit') ?? 100))); return
      }
      if (path.length === 3 && path[2] === 'inputs' && request.method === 'GET') {
        reply(response,200,{receipts:await conversation.inputReceipts(z.array(Id).min(1).max(100).parse(url.searchParams.getAll('id')))});return
      }
      if (path.length === 3 && path[2] === 'inputs' && request.method === 'POST') {
        reply(response, 202, await conversation.receive(WssInputSchema.parse(await body(request)))); return
      }
      if (path.length === 4 && path[2] === 'events' && request.method === 'GET') {
        reply(response, 200, await conversation.event(z.coerce.number().int().nonnegative().parse(path[3]),
          z.coerce.number().int().nonnegative().parse(url.searchParams.get('offset') ?? 0),
          z.coerce.number().int().min(1).max(20_000).parse(url.searchParams.get('limit') ?? 4000))); return
      }
      throw new RelayError(404, 'not_found', '接口不存在。')
    }
    if (path[0] !== 'v1' || path[1] !== 'projects' || !path[2]) throw new RelayError(404, 'not_found', '接口不存在。')
    const id = path[2]
    if (path.length === 3 && request.method === 'DELETE') {
      if (actor.role !== 'owner' || (permitted && !permitted.has(id))) throw new RelayError(403, 'forbidden', '只有所有者可以删除项目。')
      const project = projects.get(id)
      const prior = registry.get(deletionKey(id))
      if (project && !allowed(project)) throw new RelayError(404, 'project_not_found', '项目不存在或无访问权限。')
      if (!prior?.closed) {
        const unconfirmedStops = project?.beginDeletion() ?? []
        registry.set(deletionKey(id), prior ?? { actorId: actor.id, at: new Date().toISOString(), closed: false, unconfirmedStops })
        if (project) await project.stop()
        registry.atomic(() => {
          registry.set(deletionKey(id), { ...registry.get(deletionKey(id))!, closed: true })
          registry.delete(projectKey(id))
          directories.releaseDeletedProject(id)
        })
        projects.delete(id)
      }
      reply(response, 200, { id, deleted: true, unconfirmedStops: registry.get(deletionKey(id))?.unconfirmedStops ?? [] }); return
    }
    if (registry.get(deletionKey(id))) throw new RelayError(409, 'project_deleted', '项目已删除或正在关闭，旧请求不能重新创建项目。')
    if(path.length===4&&path[3]==='ensure'&&request.method==='POST') {
      reply(response,200,{project:(await ensureProject(id,actor)).config});return
    }
    if (path.length === 3 && request.method === 'PUT') {
      const value = ProjectSchema.parse(await body(request))
      if (!Object.hasOwn(value, 'github') && projects.get(id)?.config.github) value.github = projects.get(id)!.config.github
      if (value.nodeId !== 'local' && !nodes.get(value.nodeId)) throw new RelayError(409, 'node_unconfigured', '此节点的 DSH 环境未装配。')
      if (value.id !== id || actor.role !== 'owner' || (permitted ? !permitted.has(id) : actor.id !== value.ownerId)) throw new RelayError(403, 'forbidden', '只有项目所有者可以配置项目。')
      await models?.sync()
      await ProjectRuntime.validateModels(ctx, value)
      if (registry.get(deletionKey(id))) throw new RelayError(409, 'project_deleted', '项目已删除，旧配置不能重新创建项目。')
      // A concurrent first settings read may have prepared this project while
      // models were being validated. Update that instance in place.
      const existing = projects.get(id)
      if (existing) {
        existing.validateDefaults(value)
        registry.set(projectKey(id), value)
        existing.updateDefaults(value)
      } else { registry.set(projectKey(id), value); create(value).start() }
      reply(response, 200, { project: value }); return
    }
    const project = projects.get(id)
    if (!project || !allowed(project)) throw new RelayError(404, 'project_not_found', '项目不存在或无访问权限。')
    await project.admission.refresh()
    project.assertOpen()
    if (path.length === 4 && path[3] === 'github' && request.method === 'POST') {
      reply(response, 200, await project.github.check()); return
    }
    if (path.length === 6 && path[3] === 'tasks' && path[5] === 'github' && request.method === 'GET') {
      const raw = url.searchParams.get('number'), signal = AbortSignal.timeout(60000)
      reply(response, 200, raw === null ? await project.github.inspectPush(path[4]!, signal)
        : await project.github.inspect(path[4]!, z.coerce.number().int().positive().parse(raw), signal)); return
    }
    if (path.length === 3 && request.method === 'GET') {
      reply(response, 200, { project: project.config }); return
    }
    if (path[3] === 'inputs' && request.method === 'POST') {
      reply(response, 202, project.receive(InputSchema.parse(await body(request)), actor)); return
    }
    if (path.length === 4 && path[3] === 'inputs' && request.method === 'GET') {
      const ids=z.array(Id).min(1).max(100).parse(url.searchParams.getAll('id'))
      reply(response,200,{receipts:project.inputReceipts(ids)});return
    }
    if (path[3] === 'tasks' && path.length === 4 && request.method === 'GET') {
      reply(response, 200, { tasks: project.list(), messages: project.channel.messages() }); return
    }
    if (path.length === 4 && path[3] === 'sessions' && request.method === 'GET') {
      const chats=registry.keys('relay:conversation:').flatMap(key=>{const c=registry.get(record<ConversationConfig>(key));return c?.owner.id===actor.id&&c.defaultProjectId===project.config.id?[c]:[]})
      reply(response, 200, { sessions: await sessionCatalog(ctx,[{ sessionId: project.masterId, role: 'router' }, ...project.list().map(task => ({ sessionId: task.sessionId, role: 'worker', ticketId: task.id })),...chats.map(c=>({sessionId:c.sessionId,role:'chat',conversationId:c.id}))]) }); return
    }
    if (path[3] === 'tasks' && path[4] && path[5] === 'files' && path.length === 6 && request.method === 'GET') {
      reply(response, 200, await project.files(path[4], url.searchParams.get('path') ?? '.',
        z.coerce.number().int().nonnegative().parse(url.searchParams.get('offset') ?? 0),
        url.searchParams.get('version') ?? undefined, url.searchParams.get('download') === 'true')); return
    }
    if (path[3] === 'tasks' && path[4] && path[5] === 'code' && path.length === 6 && request.method === 'GET') {
      reply(response, 200, await project.code(path[4], url.searchParams.get('path') ?? '.')); return
    }
    if (path[3] === 'sessions' && path[4] && path.length === 5 && request.method === 'GET') {
      const after = z.coerce.number().int().min(-1).parse(url.searchParams.get('after') ?? -1)
      const limit = z.coerce.number().int().min(1).max(200).parse(url.searchParams.get('limit') ?? 100)
      reply(response, 200, await project.inspect(path[4], after, limit)); return
    }
    if (path[3] === 'sessions' && path[4] && path[5] === 'model' && path.length === 6 && request.method === 'POST') {
      if (actor.role !== 'owner') throw new RelayError(403, 'forbidden', '只有所有者可以配置项目模型。')
      const model = RouteSchema.parse(await body(request))
      await project.requireSelectableSession(path[4])
      await models?.sync()
      project.assertOpen()
      reply(response, 200, await selections.select({ sessionId: path[4] as SessionId, ...model })); return
    }
    if (path[3] === 'sessions' && path[4] && path[5] === 'events' && path[6] && path.length === 7 && request.method === 'GET') {
      const seq = z.coerce.number().int().nonnegative().parse(path[6])
      const offset = z.coerce.number().int().nonnegative().parse(url.searchParams.get('offset') ?? 0)
      const limit = z.coerce.number().int().min(1).max(20_000).parse(url.searchParams.get('limit') ?? 4_000)
      reply(response, 200, await project.eventText(path[4], seq, offset, limit)); return
    }
    if (path[3] === 'tasks' && path[4] && path[5] === 'approval' && request.method === 'POST') {
      const input = z.object({ version: z.number().int().positive(), decision: z.enum(['approve', 'reject']), approvalId: z.string().min(1), actorId: z.string().min(1) }).strict().parse(await body(request))
      reply(response, 200, project.decidePlan(path[4], input.version, input.decision, { ...actor, id: input.actorId }, input.approvalId)); return
    }
    if (path[3] === 'tasks' && path[4] && path[5] === 'stop' && request.method === 'POST') {
      reply(response, 200, { task: project.stopTicket(path[4], actor) }); return
    }
    if (path.length === 6 && path[3] === 'tasks' && path[4] && path[5] === 'pause' && request.method === 'POST') {
      reply(response, 202, project.pause(path[4], actor)); return
    }
    if (path[3] === 'tasks' && path[4] && path[5] === 'questions' && path[6] && path.length === 7 && request.method === 'POST') {
      const input = z.object({ text: z.string().trim().min(1).max(20_000), source: z.enum(['web', 'im']).default('web'), inputId: z.string().min(1).max(512).optional() }).strict().parse(await body(request))
      reply(response, 200, project.answer(path[4], path[6], input.text, actor, input.source, input.inputId)); return
    }
    if (path[3] === 'router' && request.method === 'POST') {
      const agent = await project.ensureRouter()
      reply(response, 200, { sessionId: agent.id, status: agent.status }); return
    }
    throw new RelayError(404, 'not_found', '接口不存在。')
  }
  try {
    await nodes.install()
    for (const key of registry.keys('relay:project:')) {
      const value = registry.get(record<ProjectConfig>(key))
      if (value) {
        if (registry.get(deletionKey(value.id))?.closed) continue
        const parsed = ProjectSchema.safeParse(value)
        if (!parsed.success) { ctx.logger.error('Skipped unreadable project record %s: %s', key, parsed.error.message); continue }
        try {
          const project = create(parsed.data)
          if (registry.get(deletionKey(value.id))) project.holdForDeletion()
          else if (booted) project.start()
        } catch (error) { ctx.logger.error('Project %s did not start: %s', value.id, String(error)) }
      }
    }
    await productConversations.restore()
    for (const key of registry.keys('relay:wss:')) {
      const actor = ActorSchema.safeParse(registry.get(record(key)))
      if (actor.success) wss(actor.data)
      else ctx.logger.error('Skipped unreadable assistant record %s', key)
    }
    await prepareSocket(config.socketPath)
    await new Promise<void>((resolve, reject) => { server.once('error', reject); server.listen(config.socketPath, resolve) })
    await chmod(config.socketPath, 0o600)
  } catch (error) {
    await Promise.allSettled([...conversations.values()].map(conversation => conversation.stop()));
    await Promise.allSettled([...projects.values()].map(project => project.stop()));
    await nodes.stop().catch(cleanup => ctx.logger.error('Relay node cleanup: %s', String(cleanup)))
    models?.stop()
    selections.stop()
    registry.close(); await release(); throw error
  }
  // Rebuildable product projection. It never starts a model turn or advances a
  // task; original Effects/AgentDelivery persist the resulting fact notices.
  let settlement: Promise<void> | undefined
  const settleShares=async()=>{
    const ids=new Set(projects.keys())
    if(platform)for(const share of NodeShareSnapshot.parse(await platform.request('/v1/access')).nodeShares??[])if(share.state==='draining')ids.add(share.projectId)
    for(const id of ids){
      const project=projects.get(id),admission=admissionFor(id)
      await admission.refresh()
      await admission.settle(async nodeId=>{
        if(project&&nodeId===project.config.nodeId&&(project.busy()||project.github.pending()||project.effects.pending('assessment')||project.effects.pending('relay')))return true
        if((await Promise.all([...productConversations.values.values()].filter(chat=>chat.options.defaultProjectId===id&&(chat.options.nodeId??'local')===nodeId).map(chat=>chat.workPending()))).some(Boolean))return true
        try{await nodes.confirmAvailable(nodeId);return false}catch{return true}
      },()=>ctx.sessionPersistence.flush())
    }
  }
  const projectFacts = setInterval(() => {
    settlement ??= settleShares().catch(error=>ctx.logger.warn('Node share settlement: %s',String(error))).finally(()=>{settlement=undefined})
    for (const conversation of [...conversations.values(), ...productConversations.values.values()]) {
      void conversation.sync().catch(error => ctx.logger.warn('WSS fact projection: %s', String(error)))
    }
  }, 1500)
  ctx.effect(() => async () => {
    try {
    clearInterval(projectFacts)
    server.close(); server.closeAllConnections();
    await Promise.allSettled([...conversations.values()].map(conversation => conversation.stop()));
    await productConversations.stop();
    await settlement;
    await Promise.allSettled([...projects.values()].map(project => project.stop()));
    await ctx.sessionPersistence.flush();
    await nodes.stop()
    models?.stop()
    selections.stop()
    } finally { registry.close(); await release() }
  })
}
