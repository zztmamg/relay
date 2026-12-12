import { strict as assert } from 'node:assert'
import test from 'node:test'
import { mkdtemp, rm } from 'node:fs/promises'
import { join } from 'node:path'
import { tmpdir } from 'node:os'
import { Store } from '../vendor/superagent/src/app/store.ts'
import type { Ticket, Trigger } from '../vendor/superagent/src/core/index.ts'
import { accessOrigin, nodeAccessTools } from '../src/node-access.ts'
import { NodeAdmission } from '../src/node-admission.ts'
import { Planning } from '../src/planning.ts'
import type { Platform } from '../src/platform.ts'

test('a task keeps permissions, questions and multiple senders separate', async () => {
  const dir = await mkdtemp(join(tmpdir(), 'relay-origin-'))
  const store = new Store(join(dir, 'state.sqlite'))
  try {
    const at = new Date().toISOString()
    for (const [id, user] of [['original','alice'],['clarification','bob'],['observer','carol'],['approval','admin']]) {
      store.triggers.save({ id, actor: {source: 'relay', id:user}, source:'relay', human:true, text:'test', at,
        threads: [], meta: id === 'approval' ? { planDecision:true } : {} } as Trigger)
    }
    const ticket = { id:'work', origin:{triggerId:'original',triggerIds:['original']}, inputs:[
      { kind:'trigger', id:'read', human:true, triggerId:'observer', context:true, at },
      { kind:'trigger', id:'approved', human:true, triggerId:'approval', at },
    ], assignments:[], undelivered:[], title:'资料核对' } as unknown as Ticket
    store.tickets.save(ticket)
    assert.equal(accessOrigin(store,'work').requesterId,'alice')
    for (const unrelated of ['observer','approval','unknown']) assert.throws(()=>accessOrigin(store,'work',unrelated))
    ticket.inputs.push({kind:'trigger',human:true,triggerId:'clarification',id:'second',at})
    store.tickets.save(ticket)
    assert.throws(()=>accessOrigin(store,'work'),/原始用户输入/)
    assert.equal(accessOrigin(store,'work','clarification').requesterId,'bob')
    const seen: any[] = []
    const share = { projectId:'p',nodeId:'aux',ownerId:'carol',state:'active',requireApproval:true }
    const platform = { async request(path:string,_:unknown,body?:unknown){
      if(path==='/v1/access') return {nodeShares:[share,{...share,projectId:'elsewhere',nodeId:'other'}]}
      assert.equal(path,'/v1/node-access/draft')
      seen.push(body);return {state:'draft',connected:false}
    } } as unknown as Platform
    const planning = new Planning(store)
    const gate = new NodeAdmission(store,platform,'p','dev')
    await gate.refresh()
    assert.equal(gate.readable('aux'),false)
    const [tool]=nodeAccessTools(platform,'p','work',store,planning)
    const run=(args:object)=>tool!.execute(tool!.schema.parse(args),AbortSignal.timeout(2000))
    assert.deepEqual(await run({}),{nodes:['aux']})
    assert.throws(()=>run({requesterId:'admin'}))
    assert.throws(()=>run({nodeId:'aux',minutes:31}))
    assert.equal(planning.guard('work','relay_node_access'),undefined)
    assert.ok(planning.guard('work','bash'))
    await assert.rejects(run({nodeId:'other',reason:'调查'}))
    assert.deepEqual(await run({nodeId:'aux',triggerId:'clarification',reason:'查阅来源'}),{state:'draft',connected:false})
    assert.deepEqual(seen,[{nodeId:'aux',projectId:'p',ticketId:'work',triggerId:'clarification',requesterId:'bob',planVersion:0,minutes:15,reason:'查阅来源'}])
    assert.ok(planning.guard('work','bash'))
    assert.equal(gate.readable('aux'),false)
  } finally { store.close();await rm(dir,{recursive:true,force:true}) }
})
