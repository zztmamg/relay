import test from 'node:test'
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { Store } from '../vendor/superagent/src/app/store.ts'
import type { Ticket, Trigger } from '../vendor/superagent/src/core/model.ts'
import { NodeAdmission } from '../src/node-admission.ts'
import type { Platform } from '../src/platform.ts'

test('node withdrawal retains accepted/queued/paused work across restart and waits for actual synchronization',async()=>{
  const dir=mkdtempSync(join(tmpdir(),'relay-node-admission-')),path=join(dir,'state.sqlite')
  let store=new Store(path)
  const at='2026-11-06T00:00:00Z',requestedAt='2026-11-06T00:01:00Z'
  let share={nodeId:'node',projectId:'project',ownerId:'person',state:'active',requestId:'',requestedAt}
  let offline=false,loseReply=false,synchronized=0
  const settlements:{state:string;reason:string}[]=[]
  const platform={async request(path:string,_signal?:AbortSignal,body?:any){
    if(offline)throw new Error('platform offline')
    if(path==='/v1/access')return {nodeShares:[share]}
    assert.equal(path,'/v1/node-share-settlement')
    settlements.push(body)
    if(body.state==='withdrawn') {
      assert.ok(synchronized>0)
      share={...share,state:'withdrawn'}
      if(loseReply){loseReply=false;throw new Error('settlement receipt lost')}
    }
    return {state:body.state}
  }} as unknown as Platform
  const ticket=(id:string)=>({id,title:id,origin:{triggerId:'accepted',triggerIds:['accepted']},assignments:[],inputs:[],undelivered:[]} as unknown as Ticket)
  try{
    for(const id of ['running','queued','paused','approval'])store.tickets.save(ticket(id))
    store.triggers.save({id:'accepted',source:'relay',threads:[],actor:{source:'relay',id:'person'},human:true,text:'already accepted',meta:{},at} as Trigger)
    let admission=new NodeAdmission(store,platform,'project','node')
    await admission.refresh();admission.assertNewWork()
    share={...share,state:'draining',requestId:'withdraw-one'}
    await admission.refresh()
    assert.throws(()=>admission.assertNewWork(),/共享正在退出/)
    for(const id of ['running','queued','paused','approval'])admission.assertTicket(id)
    assert.throws(()=>admission.assertTicket('unrelated'))
    admission.assertTicket('later-ticket','accepted')
    store.tickets.save(ticket('later-ticket'))
    await admission.settle(async()=>false,async()=>{synchronized++})
    assert.equal(settlements.at(-1)?.state,'draining');assert.equal(synchronized,0)
    store.close();store=new Store(path);admission=new NodeAdmission(store,platform,'project','node')
    assert.equal(admission.current()?.tickets.length,5,'restart retains the accepted task set')
    offline=true;await assert.rejects(admission.refresh());assert.throws(()=>admission.assertNewWork())
    offline=false
    for(const current of store.tickets.list())store.tickets.save({...current,ended:{at:requestedAt,by:'human',outcome:'stopped',reason:'Fixture cleanup'}})
    // The accepted original input is still unresolved even with no live task.
    await admission.settle(async()=>false,async()=>{synchronized++});assert.equal(synchronized,0)
    store.triggers.saveDisposition('accepted',{at:requestedAt,filtered:{code:'fixture_accounted'},fanout:[]})
    await admission.settle(async()=>true,async()=>{synchronized++});assert.equal(synchronized,0,'unknown child or remote execution keeps sharing')
    await assert.rejects(admission.settle(async()=>false,async()=>{throw new Error('sync failed')}))
    assert.equal(admission.current()?.state,'draining')
    loseReply=true
    await assert.rejects(admission.settle(async()=>false,async()=>{synchronized++}))
    assert.equal(admission.current()?.state,'draining','lost settlement response stays pending locally')
    await admission.refresh();assert.equal(admission.current()?.state,'withdrawn')
    const writes=synchronized
    await admission.settle(async()=>false,async()=>{synchronized++});assert.equal(synchronized,writes,'retry reads the original receipt without repeating synchronization')
  }finally{store.close();rmSync(dir,{recursive:true,force:true})}
})

test('unbound project admissions use separate durable namespaces and cannot withdraw each other',async()=>{
  const dir=mkdtempSync(join(tmpdir(),'relay-unbound-admission-')),store=new Store(join(dir,'registry.sqlite'))
  const states:Record<string,string>={a:'draining',b:'draining'}
  const platform={async request(path:string,_signal?:AbortSignal,body?:any){
    if(path==='/v1/access')return {nodeShares:Object.entries(states).map(([projectId,state])=>({projectId,state,nodeId:'local',ownerId:'owner',requestId:projectId}))}
    states[body.projectId]=body.state;return {state:body.state}
  }} as unknown as Platform
  try{
    const a=new NodeAdmission(store,platform,'a','','relay:unbound-admission:a'),b=new NodeAdmission(store,platform,'b','','relay:unbound-admission:b')
    await a.refresh();await b.refresh()
    await a.settle(async()=>false,async()=>{})
    assert.equal(states.a,'withdrawn');assert.equal(states.b,'draining');assert.equal(b.current('local')?.requestId,'b')
  }finally{store.close();rmSync(dir,{recursive:true,force:true})}
})
