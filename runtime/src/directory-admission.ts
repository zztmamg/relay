import type { Store } from '../vendor/superagent/src/app/store.ts'
import { Later } from '../vendor/superagent/src/app/effects.ts'
import { record } from '../vendor/superagent/src/kv.ts'

type Coordinate = { key: string; directory: string }
type Holder = Coordinate & { projectId: string; ticketId: string }
export type DirectoryParticipant = {
  id: string; store: Store
  coordinate(ticketId: string): Promise<Coordinate | undefined>
  settled(ticketId: string): Promise<boolean>
  paused(ticketId: string): boolean
}

// This is a resource admission check, not a task queue. Waiting order and
// retries come exclusively from Super-agent's persisted launch/delivery rows.
export class DirectoryAdmission {
  private readonly participants = new Map<string, DirectoryParticipant>()
  private readonly starting = new Map<string, number>()
  constructor(private readonly registry: Store) {}
  register(value: DirectoryParticipant) {
    this.participants.set(value.id, value)
    return () => { if (this.participants.get(value.id) === value) this.participants.delete(value.id) }
  }
  // Only the committed project deletion path calls this, after stop and its
  // existing admission checks have confirmed that all work is settled.
  releaseDeletedProject(id: string) {
    for (const key of this.registry.keys('relay:directory-holder:')) {
      const holder = this.registry.get(record<Holder>(key))
      if (holder?.projectId === id) this.registry.delete(record(key))
    }
  }
  private identity(projectId: string, ticketId: string) { return JSON.stringify([projectId,ticketId]) }
  private pending(key: string) {
    return [...this.participants.values()].flatMap(project => {
      const rows = project.store.db.prepare("SELECT value,since,seq FROM effect WHERE kind IN ('launch','delivery') ORDER BY seq").all()
      return rows.flatMap(row => {
        const ticketId = JSON.parse(String(row.value)).ticketId as string
        const location = project.store.get(record<Coordinate>(`relay:directory:${ticketId}`))
        return location?.key === key && !project.paused(ticketId) && !project.store.tickets.get(ticketId)?.ended
          ? [{projectId:project.id,ticketId,since:String(row.since),seq:Number(row.seq)}] : []
      })
    }).sort((a,b) => a.since.localeCompare(b.since) || a.seq-b.seq || a.projectId.localeCompare(b.projectId))
  }
  async reserve(projectId: string, ticketId: string): Promise<() => void> {
    const project = this.participants.get(projectId)!
    const location = await project.coordinate(ticketId)
    if (!location) return () => {}
    project.store.set(record<Coordinate>(`relay:directory:${ticketId}`), location)
    const name = record<Holder>(`relay:directory-holder:${location.key}`)
    let holder = this.registry.get(name)
    if (holder && (holder.projectId !== projectId || holder.ticketId !== ticketId)) {
      const owner = this.participants.get(holder.projectId), identity = this.identity(holder.projectId,holder.ticketId)
      if (this.starting.get(identity) || !owner || !await owner.settled(holder.ticketId)) throw new Later('Waiting for the ordinary directory to settle')
      // I/O above may have admitted another turn; recheck before releasing.
      const current = this.registry.get(name)
      if (this.starting.get(identity) || current?.ticketId !== holder.ticketId || current?.projectId !== holder.projectId) throw new Later('Directory ownership changed')
      this.registry.delete(name); holder = undefined
    }
    if (!holder) {
      const first = this.pending(location.key)[0]
      if (first && (first.projectId !== projectId || first.ticketId !== ticketId)) throw new Later('An earlier execution is waiting for this directory')
      this.registry.set(name,{...location,projectId,ticketId})
    }
    const identity = this.identity(projectId,ticketId)
    this.starting.set(identity,(this.starting.get(identity)??0)+1)
    return () => { const count=(this.starting.get(identity)??1)-1; if(count)this.starting.set(identity,count);else this.starting.delete(identity) }
  }
  view(projectId: string, ticketId: string) {
    const project=this.participants.get(projectId), location=project?.store.get(record<Coordinate>(`relay:directory:${ticketId}`))
    if(!location)return undefined
    const holder=this.registry.get(record<Holder>(`relay:directory-holder:${location.key}`))
    const rows=this.pending(location.key), index=rows.findIndex(row=>row.projectId===projectId&&row.ticketId===ticketId)
    if(index<0 || holder?.projectId===projectId&&holder.ticketId===ticketId)return undefined
    // No other project's task identity is exposed in this projection.
    return {reason:'ordinary_directory_busy',directory:location.directory,position:index+1}
  }
}
