import type { Context } from '@deepseek-ai/cordis'
import { LlmAdapter, ToolCallId, type GenerateOptions, type StreamChunk } from '@deepseek-ai/dsh-llm'

export const name='directory-fixture', inject=['llm']
const quote=(value:string)=>"'"+value.replaceAll("'","'\\''")+"'"
class Adapter extends LlmAdapter {
  async *stream(options:GenerateOptions):AsyncIterable<StreamChunk> {
    const values=options.messages.filter(m=>m.role==='user').flatMap(m=>m.content).flatMap(b=>{try{return b.type==='text'?[JSON.parse(b.text)]:[]}catch{return []}})
    const seen=(id:string)=>options.messages.some(m=>m.role==='tool'&&m.toolCallId===id)
    let call:{id:string;name:string;args:object}|undefined
    if(options.sessionId?.startsWith('relay-router-')) {
      const candidate=values.findLast(v=>v.kind==='candidate')
      if(candidate&&!seen('route-'+candidate.trigger_id))call={id:'route-'+candidate.trigger_id,name:'orchestrator_route',args:{decisions:[{kind:'accept',trigger_id:candidate.trigger_id,title:'Directory work',worktree_name:'directory',acknowledgement:'Plan first'}]}}
    } else if(!seen('plan')) call={id:'plan',name:'relay_plan',args:{goal:'Write directory evidence',scope:'Configured source directory',acceptance:['No overlapping ordinary-directory execution'],steps:['Write evidence'],completionTarget:'Files'}}
    else {
      const input=values.findLast(v=>v.trigger_id&&['RUN_DIRECTORY','CONTINUE_DIRECTORY'].includes(v.text))
      const writeId='directory-write-'+input?.trigger_id,continueId='directory-continue-'+input?.trigger_id
      if(input?.text==='CONTINUE_DIRECTORY'&&!seen(continueId))call={id:continueId,name:'relay_continue',args:{}}
      else if(input&&!seen(writeId)) {
      const system=JSON.stringify(options.messages.filter(m=>m.role==='system'))
      const source=/RELAY_SOURCE = \\"([^\\]+)\\"/.exec(system)?.[1]
      if(!source)throw new Error('Missing execution source: '+system.slice(-1000))
      const marker=options.sessionId+'-'+input.trigger_id
      call={id:writeId,name:'bash',args:{command:`cd -- ${quote(source)} && mkdir .directory-lock && printf start >> order.txt && printf start > ${quote(marker+'.start')} && sleep 4 && printf end >> order.txt && printf end > ${quote(marker+'.end')} && rmdir .directory-lock`,description:'Verify serialized actual Bash'}}
      }
    }
    if(call){const id=ToolCallId(call.id),args=JSON.stringify(call.args);yield{type:'block-start',index:0,blockType:'tool-call'};yield{type:'tool-call-delta',index:0,id,name:call.name,argumentsDelta:args};yield{type:'block-end',index:0,block:{type:'tool-call',id,name:call.name,arguments:args}};yield{type:'finish',reason:{kind:'tool-calls'}}}
    else {yield{type:'block-start',index:0,blockType:'text'};yield{type:'block-end',index:0,block:{type:'text',text:'DIRECTORY_IDLE'}};yield{type:'finish',reason:{kind:'stop'}}}
  }
}
export function apply(ctx:Context){ctx.llm.registerAdapter(['directory-fixture'],new Adapter())}
