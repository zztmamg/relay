import test from 'node:test'
import assert from 'node:assert/strict'
import { mkdtempSync,rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { Store } from '../vendor/superagent/src/app/store.ts'
import { type Decision,type Ticket,type Trigger } from '../vendor/superagent/src/core/model.ts'
import { inputReceipt,primaryTicket } from '../src/input-receipts.ts'

test('discussion receipts follow the first accept decision, retain rejected origins and distinguish consumption',()=>{
  const dir=mkdtempSync(join(tmpdir(),'relay-input-receipts-')),store=new Store(join(dir,'state.sqlite'))
  try {
    const trigger={id:'origin',source:'relay',threads:[{source:'relay',id:'thread'}],at:'2026-11-06T00:00:00.000Z',actor:{source:'relay',id:'person'},human:true,text:'work',meta:{}} as Trigger
    store.triggers.save(trigger)
    const ticket=(id:string)=>({id,title:id,origin:{triggerId:'origin',triggerIds:['origin']},assignments:[],inputs:[],undelivered:[]} as unknown as Ticket)
    store.tickets.save(ticket('primary'));store.tickets.save(ticket('later-related'))
    const decision=(id:string,ticketId:string,at:string)=>({id,ticketId,at,threadKey:'relay:thread',triggerIds:['origin'],kind:'accept'} as Decision)
    store.decisions.save(decision('first','primary','2026-11-06T00:00:01Z'))
    store.decisions.save(decision('later','later-related','2026-11-06T00:00:02Z'))
    store.triggers.saveDisposition('origin',{fanout:[],decisionId:'later',at:'2026-11-06T00:00:02Z'})
    assert.equal(primaryTicket(store,'origin')?.id,'primary','later source reuse must not change the original discussion target')
    const current=ticket('primary')
    store.triggers.save({...trigger,id:'comment',meta:{targetTicket:'primary'}})
    current.inputs=[{kind:'trigger',id:'input',triggerId:'comment',at:trigger.at,human:true,deliveredTo:'assignment',readAt:null}]
    current.assignments=[{id:'assignment',state:'running',createdAt:trigger.at}]
    store.tickets.save(current)
    assert.equal(inputReceipt(store,'comment').state,'queued')
    const comment=current.inputs[0]!
    assert.equal(comment.kind,'trigger')
    if(comment.kind==='trigger')comment.readAt='2026-11-06T00:01:00Z'
    store.tickets.save(current)
    assert.equal(inputReceipt(store,'comment').state,'delivered')
    current.assignments[0]!.idleAt='2026-11-06T00:01:01Z';store.tickets.save(current)
    assert.equal(inputReceipt(store,'comment').state,'processed')
    store.triggers.save({...trigger,id:'declined'})
    store.decisions.save({...decision('ignore','','2026-11-06T00:02:00Z'),triggerIds:['declined'],kind:'ignore',ticketId:undefined})
    store.triggers.saveDisposition('declined',{fanout:[],decisionId:'ignore',at:'2026-11-06T00:02:00Z'})
    assert.equal(inputReceipt(store,'declined').state,'failed')
    assert.equal(inputReceipt(store,'declined').decision,'ignore')
    assert.equal(inputReceipt(store,'declined').reason,'项目助手未将本条消息建立为任务；消息已保留。')
    store.triggers.save({...trigger,id:'unavailable'})
    store.decisions.save({...decision('offline','','2026-11-06T00:03:00Z'),triggerIds:['unavailable'],kind:'unavailable',ticketId:undefined})
    store.triggers.saveDisposition('unavailable',{fanout:[],decisionId:'offline',at:'2026-11-06T00:03:00Z'})
    assert.equal(inputReceipt(store,'unavailable').state,'failed')
    assert.equal(inputReceipt(store,'unavailable').decision,'unavailable')
    assert.equal(inputReceipt(store,'unavailable').reason,'项目助手暂不可用，未创建任务；消息已保留。')
    assert.equal(inputReceipt(store,'absent').state,'unknown')
  }finally{store.close();rmSync(dir,{recursive:true,force:true})}
})
