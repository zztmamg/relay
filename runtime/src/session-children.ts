import type { Context } from '@deepseek-ai/cordis'
import type { Agent } from '@deepseek-ai/dsh-agent'
import type { SessionId } from '@deepseek-ai/dsh-session'
import '@deepseek-ai/dsh-subagent'
import '@deepseek-ai/dsh-session-query'
import { runningJobs } from '../vendor/superagent/src/executor/background.ts'

type Activity = 'running' | 'unknown' | 'unavailable' | 'turn_completed' | 'turn_ended' | 'idle'
const pending = (activity: unknown) => activity === 'running' || activity === 'unknown' || activity === 'unavailable'

async function sessionActivity(ctx: Context, sessionId: SessionId, signal: AbortSignal, maintenanceOwner?: Agent, details?: Record<string,string>): Promise<Activity> {
  try {
    using view = await ctx.sessionQuery.observeSession(sessionId, { signal })
    if(details){
      const own=view.events.slice(view.inheritedEventCount)
      const first=own.find(e=>e.type==='user/message')
      if(first?.type==='user/message')details.task=first.data.content.filter(b=>b.type==='text').map(b=>(b as any).text).join('\n').slice(0,1200)
      const action=own.findLast(e=>e.type==='tool/call')
      if(action?.type==='tool/call')details.latestAction=action.data.name+' '+action.data.arguments.slice(0,240)
      const answer=own.findLast(e=>e.type==='assistant/message'&&e.data.message.content.some(b=>b.type==='text'))
      if(answer?.type==='assistant/message')details.result=answer.data.message.content.filter(b=>b.type==='text').map(b=>(b as any).text).join('\n').slice(0,1600)
    }
    const timing = view.projections?.values.subagentTiming
    const events = view.events.slice(view.inheritedEventCount)
    // The registry is process-local. A cold registration without a producer's
    // terminal acknowledgement is unknown, not proof that the job stopped.
    const unsettled = new Set<string>()
    for (const event of events) {
      if (event.type === 'job/registered' && event.data.owner === sessionId) unsettled.add(event.data.jobId)
      if (event.type === 'job/settled' && event.data.owner === sessionId) {
        if (event.data.producerReported) unsettled.delete(event.data.jobId)
        else unsettled.add(event.data.jobId)
      }
    }
    const live = ctx.agents.get(sessionId)
    // Native runMaintenance also reports running. Only its exact caller may
    // exclude that status; its jobs, inbox and all descendants still count.
    if (live?.status === 'running' && live !== maintenanceOwner || live?.inbox.nextStep.length || live?.inbox.nextTurn.length || runningJobs(live?.ctx ?? ctx, sessionId).length) return 'running'
    const turn = events.findLast(event => event.type === 'turn/start' || event.type === 'turn/end')
    if (unsettled.size || timing?.active || turn?.type === 'turn/start') return 'unknown'
    if (timing?.lastTurnCompleted === true || turn?.type === 'turn/end' && turn.data.reason.kind === 'completed') return 'turn_completed'
    if (timing?.lastTurnCompleted === false || turn?.type === 'turn/end') return 'turn_ended'
    return 'idle'
  } catch {
    return 'unavailable'
  }
}

// Catalog membership and timing come from DSH's existing cold-readable
// projections. Browsing children must never resolve or resume an Agent.
export async function sessionChildren(ctx: Context, sessionId: string) {
  const signal = AbortSignal.timeout(10_000)
  const entries = await ctx.subagents.listDescendants(sessionId as SessionId, signal)
  return Promise.all(entries.map(async entry => {
    const details:Record<string,string>={}
    const activity = entry.kind==='diagnostic'||entry.mode==='external'?'unavailable':await sessionActivity(ctx,entry.id,signal,undefined,details)
    const parent=entries.find(parent=>parent.id===entry.parentId)
    return {...entry,activity,...details,parentLabel:parent&&'label' in parent?parent.label:undefined}
  }))
}

export async function sessionCatalog(ctx:Context, roots:{sessionId:string;role:string;ticketId?:string;conversationId?:string}[], maintenanceOwner?:Agent) {
  const rows:Record<string,unknown>[]=[],seen=new Set<string>(),signal=AbortSignal.timeout(10_000)
  for(const root of roots) {
    if(seen.has(root.sessionId))continue
    seen.add(root.sessionId)
    const row:Record<string,unknown>={...root,activity:await sessionActivity(ctx,root.sessionId as SessionId,signal,maintenanceOwner)}
    rows.push(row)
    try {
      // Keep the pinned runtime's traversal, cycle handling, catalog order and
      // branch diagnostics. Resident Sessions are not necessarily working.
      for(const child of await ctx.subagents.listDescendants(root.sessionId as SessionId,signal)) {
        if(seen.has(child.id))continue
        seen.add(child.id)
        const activity=child.kind==='diagnostic'||child.mode==='external'?'unavailable':await sessionActivity(ctx,child.id,signal)
        rows.push({sessionId:child.id,role:'subagent',parentSessionId:child.parentId,ticketId:root.ticketId,conversationId:root.conversationId,activity})
      }
    } catch {row.activity='unavailable'}
  }
  return rows
}

export async function sessionTreePending(ctx:Context, sessionId:string, maintenanceOwner?:Agent):Promise<boolean> {
  return (await sessionCatalog(ctx,[{sessionId,role:'session'}],maintenanceOwner)).some(row=>pending(row.activity))
}
