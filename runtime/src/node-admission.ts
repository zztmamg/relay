import { z } from 'zod'
import type { Store } from '../vendor/superagent/src/app/store.ts'
import { record } from '../vendor/superagent/src/kv.ts'
import { Id, RelayError } from './contracts.ts'
import type { Platform } from './platform.ts'

const Share = z.object({ requireApproval: z.boolean().optional(), nodeId: Id, projectId: Id, ownerId: z.string(), state: z.enum(['active', 'draining', 'withdrawn']), requestId: z.string().optional(), requestedAt:z.string().optional() })
export const NodeShareSnapshot = z.object({ nodeShares: z.array(Share).nullish() })
type Admission = z.infer<typeof Share> & { tickets: string[]; triggers?:string[] }
export class NodeAdmission {
  private refreshing?:Promise<void>
  constructor(private readonly store: Store, private readonly platform: Platform | undefined, private readonly projectId: string, private readonly nodeId: string,
    private readonly prefix='relay:node-admission') {}
  private name(node=this.nodeId){return record<Admission>(this.prefix+':'+node)}
  current(node=this.nodeId) { return this.store.get(this.name(node)) ?? (node===this.nodeId?this.store.get(record<Admission>(this.prefix)):undefined) }
  async refresh() {
    this.refreshing ??= this.load().finally(()=>{this.refreshing=undefined})
    return this.refreshing
  }
  private async load() {
    if (!this.platform) return
    const snapshot = NodeShareSnapshot.parse(await this.platform.request('/v1/access'))
    for(const share of snapshot.nodeShares?.filter(value=>value.projectId===this.projectId)??[]){
      const previous = this.current(share.nodeId),same=previous&&previous.requestId===share.requestId,primary=share.nodeId===this.nodeId
      this.store.set(this.name(share.nodeId), { ...share, tickets: same ? previous.tickets : primary?this.store.tickets.open().map(ticket => ticket.id):[],triggers:same?previous.triggers:primary?this.store.db.prepare('SELECT id FROM trigger WHERE at<=?').all(share.requestedAt??new Date().toISOString()).map(row=>String(row.id)):[] })
    }
  }
  readable(node: string) {
    const value = this.current(node)
    return node === this.nodeId || (value?.state === 'active' && !value.requireApproval)
  }
  assertNewWork() {
    const value = this.current()
    if (value && value.state !== 'active') throw new RelayError(409, 'node_share_withdrawing', '节点共享正在退出，已有任务可收尾，不能接受新的独立工作。')
  }
  assertTicket(id: string, triggerId?:string) {
    const value=this.current()
    if(value?.state==='draining' && value.tickets.includes(id))return
    if(value?.state==='draining' && triggerId && value.triggers?.includes(triggerId)) {
      this.store.set(this.name(),{...value,tickets:[...value.tickets,id]});return
    }
    this.assertNewWork()
  }
  async settle(extraBusy: (nodeId:string) => Promise<boolean>, sync: () => Promise<void>) {
    for(const key of this.store.keys(this.prefix+':')) {
      const value=this.store.get(record<Admission>(key))!
      await this.settleOne(value,()=>extraBusy(value.nodeId),sync)
    }
  }
  private async settleOne(value:Admission, extraBusy:()=>Promise<boolean>,sync:()=>Promise<void>){
    if (!value || value.state !== 'draining' || !this.platform) return
    const remaining = value.tickets.filter(id => !this.store.tickets.get(id)?.ended)
    let state = 'draining', reason = remaining.length ? `等待 ${remaining.length} 个既有任务（含排队、暂停及待批准）` : '等待执行、回执与同步确认'
    const pendingInput=value.triggers?.some(id=>{const d=this.store.triggers.disposition(id);return !d||!d.filtered&&!d.decisionId&&!d.fanout.length})
    if (!remaining.length && !pendingInput && !await extraBusy() && !this.store.receipts.waiting().length && !this.store.keys('relay:execution-stop:').some(key => this.store.get(record<{state:string}>(key))?.state !== 'stopped')) {
      await sync()
      if(!await extraBusy() && this.current(value.nodeId)?.requestId===value.requestId && !(this.current(value.nodeId)?.tickets??[]).some(id=>!this.store.tickets.get(id)?.ended)){state = 'withdrawn'; reason = '既有任务、执行和已配置的回执同步已收束'}
    }
    const reply=await this.platform.request('/v1/node-share-settlement', undefined, { nodeId: value.nodeId, projectId: this.projectId, requestId: value.requestId, state, reason }) as {state?:string}
    if (state === 'withdrawn' && reply.state==='withdrawn') this.store.set(this.name(value.nodeId), { ...value, state })
  }
}
