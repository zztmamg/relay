import test from 'node:test'
import assert from 'node:assert/strict'
import {mkdtemp,mkdir,writeFile,readFile,access} from 'node:fs/promises'
import {join} from 'node:path'
import {tmpdir} from 'node:os'
import {fileURLToPath} from 'node:url'
import {request} from 'node:http'
import {build} from 'esbuild'
import {HarnessClient} from '@deepseek-ai/dsh-sdk-client'
import type {GenerateOptions} from '@deepseek-ai/dsh-llm'

test('ordinary Chat uses native directory tools and preserves the same persisted Session',{timeout:120_000},async()=>{
 const root=fileURLToPath(new URL('../',import.meta.url)),dir=await mkdtemp(join(tmpdir(),'relay-personal-')),socket=join('/tmp','relay-personal-'+process.pid+'.sock')
 const first=join(dir,'first'),second=join(dir,'second');await mkdir(first);await mkdir(second)
 const trace=join(dir,'requests.jsonl')
 const fixture=join(root,'lib','personal-fixture-'+process.pid+'.js');await build({entryPoints:[join(root,'test/personal-fixture.ts')],outfile:fixture,bundle:true,packages:'external',platform:'node',format:'esm'})
 const patch=join(dir,'patch.json');await writeFile(patch,JSON.stringify([{id:'agent-default-model',config:{provider:'personal-fixture',model:'personal'}},{id:'subagent',config:{maxDepth:2}},{insert:[{id:'personal-fixture',name:fixture,config:{trace,childRelease:join(second,'child-release.txt'),nestedRelease:join(first,'nested-child-release.txt')}},{id:'relay-runtime',name:join(root,'lib/plugin.js'),config:{stateDir:join(dir,'state'),socketPath:socket}}]}]))
 const options={disposeEofGraceMs:30000,disposeGraceMs:10000,profile:'sdk' as const,dshHome:join(dir,'dsh'),processCwd:dir,patches:[join(root,'profile.patch.yml'),join(root,'node_modules/@deepseek-ai/dsh-web-app/presets/standard.patch.yml'),join(root,'lib/presets.patch.yml'),patch]}
 const api=(method:string,path:string,body?:unknown,actor='owner'):Promise<{status:number;value:any}>=>new Promise((resolve,reject)=>{const req=request({socketPath:socket,path:'/v1'+path,method,headers:{'x-relay-actor':actor,'x-relay-role':actor==='owner'?'owner':'member','content-type':'application/json'}},res=>{let text='';res.setEncoding('utf8').on('data',s=>text+=s).on('end',()=>{try{resolve({status:res.statusCode!,value:JSON.parse(text)})}catch(e){reject(e)}})});req.on('error',e=>reject(new Error(method+" "+path+": "+e)));req.end(body===undefined?undefined:JSON.stringify(body))})
 const until=async(id:string)=>{let last:any;for(let i=0;i<200;i++){const r=await api('GET','/conversations/chat');last=r;if(JSON.stringify(r.value).includes('PERSONAL_DONE '+id)&&r.value.events.at(-1)?.type==='turn/end')return r.value;await new Promise(r=>setTimeout(r,100))};throw new Error('Chat did not finish '+id+': '+JSON.stringify(last))}
 let client=new HarnessClient(options)
 try{await client.initialize({cwd:dir,provider:'personal-fixture',model:'personal'});for(let wait=0;wait<100;wait++){try{await api('GET','/health');break}catch{await new Promise(r=>setTimeout(r,100))}}
 for(const [id,directory] of [['first-project',first],['second-project',second]])assert.equal((await api('PUT','/projects/'+id,{id,name:id,ownerId:'owner',members:[],nodeId:'local',directory})).status,200)
 const config={id:'chat',sessionId:'relay-chat-chat',kind:'chat',owner:{id:'owner',role:'owner'},workspaceId:'space',defaultProjectId:'first-project',nodeId:'local',cwd:first,version:1}
 type ModelRequest=Pick<GenerateOptions,'sessionId'|'system'|'tools'|'messages'|'purpose'>&{requestId:string}
 const requests=async():Promise<ModelRequest[]>=> (await readFile(trace,'utf8')).trim().split('\n').map(line=>JSON.parse(line)).filter(r=>r.sessionId===config.sessionId&&!r.purpose)
 const snapshots=(r:ModelRequest)=>r.messages.filter(m=>m.role==='user'&&m.content.some(b=>b.type==='text'&&b.text.includes('上工作。目录以 working-directory')))
 const systemText=(r:ModelRequest)=>[r.system??'',...r.messages.filter(m=>m.role==='system').flatMap(m=>m.content).flatMap(b=>b.type==='text'?[b.text]:[])].join('\n')
 assert.equal((await api('PUT','/conversations/chat',config)).status,200)
 const files = '/conversations/chat/files?path=.'
 assert.equal((await api('GET',files)).value.kind,'unstarted')
 assert.equal((await api('GET',files,undefined,'member')).status,404)
 assert.equal((await api('POST','/conversations/chat/inputs',{id:'first',text:'WRITE_FILE',source:'web'})).status,202)
 const before=await until('first');assert.equal(await readFile(join(first,'proof.txt'),'utf8'),'relay-chat')
 const publicSeq=before.events.find((event:any)=>event.type==='assistant/message').seq
 const eventPath=`/sessions/${config.sessionId}/events/${publicSeq}?offset=0&limit=4000`
 assert.equal((await api('GET',eventPath)).status,200)
 assert.equal((await api('GET',eventPath,undefined,'member')).status,404)
 const receipt=await api('GET','/conversations/chat/inputs?id=first');assert.equal(receipt.status,200);assert.equal(receipt.value.receipts[0].state,'processed')
 assert.equal((await api('GET','/conversations/chat/inputs?id=first',undefined,'member')).status,404)
 const retired=await api('PATCH','/conversations/chat/context',{expectedVersion:1,nodeId:'local',cwd:second,projectId:'second-project'});assert.equal(retired.status,404)
 assert.equal((await api('POST','/conversations/chat/inputs',{id:'move',text:'CHANGE_DIRECTORY '+second,source:'web'})).status,202)
 await until('move')
 // Native directory changes do not replace the product's starting binding.
 assert.equal((await api('PUT','/conversations/chat',config)).status,200)
 assert.equal((await api('POST','/conversations/chat/inputs',{id:'second',text:'WRITE_FILE',source:'web'})).status,202)
 const after=await until('second');assert.equal(after.sessionId,before.sessionId);assert.ok(after.latestSequence>before.latestSequence);assert.equal(await readFile(join(second,'proof.txt'),'utf8'),'relay-chat')
 assert.equal((await api('GET',files)).value.directory,second)
 const sent=await requests(),oldRequest=sent.findLast(r=>r.requestId==='first')!,newRequest=sent.find(r=>r.requestId==='second')!
 assert.ok(oldRequest&&newRequest,'capture real DSH requests on both sides of the context switch')
 assert.ok(systemText(oldRequest).includes('你是 Relay 普通 Chat'),'inspect the actual system instructions, including system messages')
 assert.ok(systemText(oldRequest)===systemText(newRequest),'changing the project must not rewrite the system prompt')
 assert.deepEqual(newRequest.tools,oldRequest.tools,'unchanged capabilities preserve tool declarations')
 assert.deepEqual(newRequest.messages.slice(0,oldRequest.messages.length),oldRequest.messages,'all old model-visible messages remain an exact prefix')
 assert.ok(!systemText(oldRequest).includes('上工作。目录以 working-directory'),'dynamic environment facts belong to the native runtime context')
 assert.equal(snapshots(oldRequest).length,1)
 assert.ok(JSON.stringify(snapshots(oldRequest)[0]).includes('当前项目上下文：first-project'))
 assert.ok(JSON.stringify(newRequest.messages.slice(oldRequest.messages.length)).includes(second),'the native directory change is visible after retained history')
 const afterTool=sent.findLast(r=>r.requestId==='second')!
 // DSH refreshes the combined runtime snapshot when its directory changes;
 // the product project/node binding stays the same in both snapshots.
 assert.equal(snapshots(newRequest).length,2)
 assert.ok(snapshots(newRequest).every(snapshot=>JSON.stringify(snapshot).includes('当前项目上下文：first-project')))
 assert.equal(snapshots(afterTool).length,2,'an unchanged context is not appended again after Bash')
 assert.equal((await api('GET','/conversations/chat',undefined,'member')).status,404)
 await client.close();client=new HarnessClient(options);await client.initialize({cwd:dir,provider:'personal-fixture',model:'personal'});for(let wait=0;wait<100;wait++){try{await api('GET','/health');break}catch{await new Promise(r=>setTimeout(r,100))}};const restored=await api('GET','/conversations/chat');assert.equal(restored.value.sessionId,after.sessionId);assert.ok(JSON.stringify(restored.value).includes('PERSONAL_DONE first'))
 const cold=await api('GET','/conversations/chat/inputs?id=first&id=second&id=absent');assert.deepEqual(cold.value.receipts.map((r:any)=>r.state),['processed','processed','unknown'])
 assert.equal((await api('GET','/conversations/chat')).value.latestSequence,restored.value.latestSequence,'receipt inspection cannot append an input or wake a turn')
 assert.equal((await api('POST','/conversations/chat/inputs',{id:'third',text:'WRITE_FILE',source:'web'})).status,202);await until('third')
 const resumed=(await requests()).find(r=>r.requestId==='third')!
 assert.equal(systemText(resumed),systemText(afterTool),'cold resume keeps the stable system prompt')
 assert.deepEqual(resumed.tools,afterTool.tools)
 assert.deepEqual(resumed.messages.slice(0,afterTool.messages.length),afterTool.messages,'cold resume preserves the same model-visible prefix')
 assert.equal(snapshots(resumed).length,2,'cold resume does not duplicate a retained environment snapshot')
 assert.equal(await readFile(join(second,'proof.txt'),'utf8'),'relay-chat','cold restore uses the native directory without a product switch')
 }finally{await Promise.all([writeFile(join(second,'child-release.txt'),'release'),writeFile(join(first,'nested-child-release.txt'),'release')]);await client.close()}
})
