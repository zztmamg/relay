import type {Context} from '@deepseek-ai/cordis'
import {LlmAdapter,ToolCallId,type GenerateOptions,type StreamChunk} from '@deepseek-ai/dsh-llm'
import '@deepseek-ai/dsh-jobs'
import {access,appendFile} from 'node:fs/promises'
import {dirname,join} from 'node:path'
import {setTimeout as delay} from 'node:timers/promises'
export const name='personal-fixture'
export const inject=['llm','jobs']
type Config={childRelease?:string;nestedRelease?:string;trace?:string}
async function waitForFile(path:string,signal?:AbortSignal){
 const until=Date.now()+60_000
 while(!await access(path).then(()=>true,()=>false)){
  if(Date.now()>until)throw new Error('Fixture cleanup gate timed out')
  await delay(25,undefined,{signal})
 }
}
class Adapter extends LlmAdapter{
 constructor(private readonly config:Config){super()}
 async *stream(options:GenerateOptions):AsyncIterable<StreamChunk>{
  const values=options.messages.filter(m=>m.role==='user').flatMap(m=>m.content).flatMap(b=>{try{return b.type==='text'?[JSON.parse(b.text)]:[]}catch{return []}})
  const input=values.findLast(v=>v.kind==='human_input');const id='write-'+input?.request_id
  if(this.config.trace)await appendFile(this.config.trace,JSON.stringify({requestId:input?.request_id,
   sessionId:options.sessionId,system:options.system,tools:options.tools,messages:options.messages,purpose:options.purpose})+'\n')
  if(input?.text==='FAIL_TURN')throw new Error('personal-fixture-model-failure')
  const seen=(id:string)=>options.messages.some(m=>m.role==='tool'&&m.toolCallId===id)
  const prompt=options.messages.filter(m=>m.role==='user').flatMap(m=>m.content).findLast(b=>b.type==='text'&&['PERSONAL_BACKGROUND_CHILD','PERSONAL_BACKGROUND_CHILD_NESTED','PERSONAL_NESTED_CHILD'].includes(b.text))
  const child=prompt?.type==='text'&&prompt.text.startsWith('PERSONAL_BACKGROUND_CHILD')
  const nested=prompt?.type==='text'&&prompt.text==='PERSONAL_NESTED_CHILD'
  const marker=prompt?.type==='text'&&prompt.text==='PERSONAL_BACKGROUND_CHILD_NESTED'?'nested-child':'child'
  if(nested&&seen('spawn-grandchild')&&this.config.nestedRelease)await waitForFile(join(dirname(this.config.nestedRelease),'nested-child-start.txt'),options.signal)
  let next:{id:string;name:string;args:object}|undefined
  if(child&&!seen('child-background'))next={id:'child-background',name:'bash',args:{command:`printf started > ${marker}-start.txt && while test ! -e ${marker}-release.txt; do sleep 0.05; done && printf ended > ${marker}-end.txt`,run_in_background:true,description:'Keep an original child-owned Bash job running until the test releases it'}}
  else if(nested&&!seen('spawn-grandchild'))next={id:'spawn-grandchild',name:'subagent',args:{description:'Verify descendant background work',prompt:'PERSONAL_BACKGROUND_CHILD_NESTED'}}
  else if(!prompt&&['BACKGROUND_CHILD','NESTED_BACKGROUND_CHILD'].includes(input?.text)&&!seen('spawn-'+input.request_id))next={id:'spawn-'+input.request_id,name:'subagent',args:{description:'Verify child background work',prompt:input.text==='BACKGROUND_CHILD'?'PERSONAL_BACKGROUND_CHILD':'PERSONAL_NESTED_CHILD'}}
  else if(!prompt&&input?.text?.startsWith('CHANGE_DIRECTORY ')&&!seen(id))next={id,name:'working_directory',args:{cd:input.text.slice('CHANGE_DIRECTORY '.length)}}
  else if(!prompt&&input?.text==='WRITE_FILE'&&!seen(id))next={id,name:'bash',args:{command:'printf relay-chat > proof.txt; pwd',description:'Write and locate the small file'}}
  if(next){const args=JSON.stringify(next.args);const call=ToolCallId(next.id)
   yield{type:'block-start',index:0,blockType:'tool-call'};yield{type:'tool-call-delta',index:0,id:call,name:next.name,argumentsDelta:args};yield{type:'block-end',index:0,block:{type:'tool-call',id:call,name:next.name,arguments:args}};yield{type:'finish',reason:{kind:'tool-calls'}}
  }else{yield{type:'block-start',index:0,blockType:'text'};yield{type:'block-end',index:0,block:{type:'text',text:'PERSONAL_DONE '+(input?.request_id??'')}};yield{type:'finish',reason:{kind:'stop'}}}
 }
}
export function apply(ctx:Context,config:Config={}){
 ctx.llm.registerAdapter(['personal-fixture'],new Adapter(config))
 // Fault injection only: native child cleanup cancels Bash immediately after
 // its turn. Delay the producer acknowledgement, not native cancellation, so
 // the test observes the real registry's stopping job until the gate opens.
 const start=ctx.jobs.start
 ctx.jobs.start=function(spec){
  const release=spec.label.includes('nested-child-start.txt')?config.nestedRelease:spec.label.includes('child-start.txt')?config.childRelease:undefined
  if(!release)return start.call(this,spec)
  return start.call(this,{...spec,run(job){
   const hooks=spec.run(job)
   return {...hooks,done:hooks.done.then(async outcome=>{await waitForFile(release);return outcome})}
  }})
 }
 ctx.effect(()=>()=>{ctx.jobs.start=start})
}
