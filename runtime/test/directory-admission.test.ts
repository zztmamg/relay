import test from 'node:test'
import assert from 'node:assert/strict'
import { mkdtemp,mkdir,symlink,writeFile,readFile,access } from 'node:fs/promises'
import { join } from 'node:path'
import { tmpdir } from 'node:os'
import { fileURLToPath } from 'node:url'
import { request } from 'node:http'
import { build } from 'esbuild'
import { HarnessClient } from '@deepseek-ai/dsh-sdk-client'

test('original Effects serialize realpath aliases and reacquire the directory after pause and restart', {timeout:120_000},async()=>{
  const root=fileURLToPath(new URL('../',import.meta.url)),dir=await mkdtemp(join(tmpdir(),'relay-directory-'))
  const source=join(dir,'source'),alias=join(dir,'alias'),other=join(dir,'other')
  await mkdir(source);await mkdir(other);await symlink(source,alias)
  const socket=join('/tmp',`relay-directory-${process.pid}.sock`),fixture=join(root,'lib',`directory-fixture-${process.pid}.js`)
  await build({entryPoints:[join(root,'test/directory-fixture.ts')],outfile:fixture,bundle:true,packages:'external',platform:'node',format:'esm'})
  const patch=join(dir,'patch.json')
  await writeFile(patch,JSON.stringify([{id:'agent-default-model',config:{provider:'directory-fixture',model:'test'}},{insert:[{id:'directory-fixture',name:fixture},{id:'relay-runtime',name:join(root,'lib/plugin.js'),config:{stateDir:join(dir,'state'),socketPath:socket}}]}]))
  const options={profile:'sdk' as const,dshHome:join(dir,'dsh'),processCwd:dir,initializeTimeoutMs:30_000,patches:[join(root,'profile.patch.yml'),join(root,'node_modules/@deepseek-ai/dsh-web-app/presets/standard.patch.yml'),join(root,'lib/presets.patch.yml'),patch]}
  let client=new HarnessClient(options)
  const api=(project:string,method:string,path:string,body?:unknown):Promise<any>=>new Promise((resolve,reject)=>{
    const req=request({socketPath:socket,path:'/v1/projects/'+project+path,method,headers:{'x-relay-actor':'owner','x-relay-role':'owner','content-type':'application/json'}},res=>{let text='';res.setEncoding('utf8').on('data',s=>text+=s).on('end',()=>{try{const value=JSON.parse(text);if(res.statusCode!>=400)reject(new Error(text));else resolve(value)}catch(e){reject(e)}})});req.on('error',reject);req.end(body===undefined?undefined:JSON.stringify(body))
  })
  const until=async(get:()=>Promise<any>,predicate:(v:any)=>boolean)=>{let last:any;for(let i=0;i<400;i++){last=await get();if(predicate(last))return last;await new Promise(r=>setTimeout(r,100))}throw new Error('Unsettled '+JSON.stringify(last))}
  try {
    await client.initialize({cwd:dir,provider:'directory-fixture',model:'test'})
    const tasks:Record<string,any>={}
    for(const [id,path] of [['a',source],['b',alias],['c',other]]) {
      await api(id!,'PUT','',{id,name:id,directory:join(dir,id!,'tasks'),sourceDirectory:path,nodeId:'local',ownerId:'owner',members:[]})
      await api(id!,'POST','/inputs',{id:'start-'+id,threadId:'thread',text:'Plan directory work',explicit:true})
      tasks[id!]=(await until(()=>api(id!,'GET','/tasks'),v=>v.tasks?.[0]?.plan)).tasks[0]
      await api(id!,'POST','/tasks/'+tasks[id!].id+'/approval',{version:tasks[id!].plan.version,decision:'approve',approvalId:'approve-'+id,actorId:'owner'})
    }
    const run=(id:string,suffix='one',text='RUN_DIRECTORY')=>api(id,'POST','/inputs',{id:'run-'+id+'-'+suffix,threadId:'thread',ticketId:tasks[id].id,text,explicit:true})
    const marker=(id:string,receipt:any,stage:string)=>join(id==='c'?other:source,tasks[id].sessionId+'-'+receipt.id+'.'+stage)
    const a=await run('a')
    await until(()=>access(marker('a',a,'start')).then(()=>true,()=>false),Boolean)
    const b=await run('b'),c=await run('c')
    await until(()=>api('b','GET','/tasks'),v=>v.tasks[0].queue?.reason==='ordinary_directory_busy')
    await until(()=>access(marker('c',c,'start')).then(()=>true,()=>false),Boolean)
    await assert.rejects(access(marker('a',a,'end')),{code:'ENOENT'})
    await until(()=>access(marker('b',b,'end')).then(()=>true,()=>false),Boolean)
    assert.equal(await readFile(join(source,'order.txt'),'utf8'),'startendstartend')
    assert.equal(await readFile(join(other,'order.txt'),'utf8'),'startend')

    await api('a','POST','/tasks/'+tasks.a.id+'/pause',{})
    await until(()=>api('a','GET','/tasks'),v=>v.tasks[0].pause?.state==='paused')
    await client.close();client=new HarnessClient(options)
    await client.initialize({cwd:dir,provider:'directory-fixture',model:'test'})
    assert.equal((await api('a','GET','/tasks')).tasks[0].pause.state,'paused')
    const secondB=await run('b','two')
    await until(()=>access(marker('b',secondB,'start')).then(()=>true,()=>false),Boolean)
    const secondA=await run('a','two','CONTINUE_DIRECTORY')
    await until(()=>api('a','GET','/tasks'),v=>v.tasks[0].queue?.reason==='ordinary_directory_busy')
    await assert.rejects(access(marker('a',secondA,'start')),{code:'ENOENT'})
    await until(()=>access(marker('a',secondA,'end')).then(()=>true,()=>false),Boolean)
    assert.equal(await readFile(join(source,'order.txt'),'utf8'),'startend'.repeat(4))
    assert.equal((await api('a','GET','/tasks')).tasks[0].pause,undefined)
  } finally {await client.close()}
})
