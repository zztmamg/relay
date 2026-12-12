import test from 'node:test'
import { strict as assert } from 'node:assert'
import { join } from 'node:path'
import { tmpdir } from 'node:os'
import { mkdtemp, rm } from 'node:fs/promises'
import type { Context } from '@deepseek-ai/cordis'
import { Wss } from '../src/wss.ts'
import { MediaStore } from '../src/media.ts'
import { record } from '../vendor/superagent/src/kv.ts'

test('workspace tools resolve the current scope and send only selected sources and files', async () => {
  const directory = await mkdtemp(join(tmpdir(), 'relay-workspace-'))
  const calls: any[] = [], created: any[] = []
  const tools = new Map<string, (args: unknown) => Promise<any>>()
  const context = {
    on: () => () => {}, agents: { get: () => undefined },
    sessionController: { resolveAgent: async () => ({agent}), inspect:async()=>({events:[],meta:{}}) },
    permissionPresets:{set:()=>{}},
  } as unknown as Context
  const dispose = () => () => {}
  const agent = { ctx:{systemPrompt:{section: dispose, context:dispose}, tools:{
    register: (t: any) => { tools.set(t.name,t.execute);return () => {} },
  } }, session:{} }
  let scope = [{id:'a',name:'业务'},{id:'b',name:'客户端'},{id:'misconfigured',name:'旧项目',needsDirectory:true}]
  const projects = scope.map(ref => ({config:{...ref,ownerId:'owner',members:[]},admission:{refresh:async()=>{}},
    receive:(value:any)=>{calls.push({...value,project:ref.id});return {id:value.id}}}))
  const assistant = new Wss(context,{id:'owner',role:'owner'},directory,()=>projects as any,undefined,{
    assistant:true,workspaceId:'current',workspaceProjects: async()=>scope,
    logicalProjects: async()=>scope.map(row=>({...row,read:'tickets'})),
    createProject:async input=>{created.push(input);return input},
  })
  try {
    const media = new MediaStore(context,assistant.store)
    for(const id of ['manual','config']) assistant.store.set(record<any>('relay:media:'+id),{
      owner:'owner',media:{id,name:id,type:'file',bytes:2},block:{type:'file',attachment:{name:id,bytes:2}},
    })
    await assistant.ensure()
    await assistant.receive({id:'m',text:'更新两个项目，不发布。',source:'web',attachments:['manual','config']})
    const run=(name:string,payload:unknown)=>tools.get(name)!(payload)
    const common={requestId:'m',goal:'更新',constraints:'不发布',sourceQuotes:[{requestId:'m',text:'不发布'}]}
    await run('relay_dispatch',{...common,projectId:'a',id:'1',thread:'a',attachmentIds:['manual']})
    await run('relay_dispatch',{...common,projectId:'b',id:'2',thread:'b'})
    assert.deepEqual(calls.map(c=>c.attachments),[['manual'],[]])
    assert.deepEqual(media.allowedProjects('manual'),['a'])
    assert.deepEqual(media.allowedProjects('config'),[])
    assert.ok(calls.every(c=>c.text.includes('原话摘录') && !c.text.includes('更新两个项目')))
    await assert.rejects(run('relay_dispatch',{...common,projectId:'b',id:'3',thread:'b',attachmentIds:['some-other-file']}),/附件必须来自/)
    await assert.rejects(run('relay_dispatch',{...common,projectId:'misconfigured',id:'bad',thread:'bad'}),/补全/)
    scope=scope.filter(p=>p.id!=='a')
    const filtered=await run('relay_projects',{})
    assert.deepEqual(filtered.projects.map((p:any)=>p.id),['b','misconfigured'])
    assert.deepEqual(filtered.delegations.map((p:any)=>p.id),['2'])
    await assert.rejects(run('relay_dispatch',{...common,projectId:'a',id:'4',thread:'a'}),/关联/)
    await assert.rejects(run('relay_read',{projectId:'a',resource:'tickets'}),/关联/)
    await assert.rejects(run('relay_create_project',{requestId:'unknown',name:'测试'}),/建项/)
    await assistant.receive({id:'new-project',text:'请建立测试项目',source:'web'})
    const p=await run('relay_create_project',{requestId:'new-project',name:'测试'})
    const q=await run('relay_create_project',{requestId:'new-project',name:'测试'})
    assert.equal(p.id,q.id)
    assistant.recordQueueChange('m',{withdrawn:true})
    await assert.rejects(run('relay_dispatch',{...common,id:'5',projectId:'b',thread:'b'}),/撤回/)
    assert.equal(calls.length,2)
  } finally { await assistant.stop(); await rm(directory,{recursive:true,force:true}) }
})
