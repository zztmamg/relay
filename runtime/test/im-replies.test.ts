import {test} from 'node:test'
import assert from 'node:assert/strict'
import {projectIMEvent,type IMProjection,type IMSource} from '../src/im-replies.ts'

test('IM final answer waits for completion and retains input across pages/restart',()=>{
 let state:IMProjection={cursor:-1}
 const sources:Record<string,IMSource>={one:{requestId:'one',channel:'im',purpose:'answer'}}
 const feed=(type:string,data:any={},seq=state.cursor+1)=>projectIMEvent(state,{type,data,seq,time:1} as any,id=>sources[id])
 feed('turn/start');feed('user/message',{id:'one'})
 assert.deepEqual(feed('assistant/message',{message:{content:[{type:'text',text:'正在检查'},{type:'tool-call'}]}}),[])
 state=JSON.parse(JSON.stringify(state))
 assert.deepEqual(feed('assistant/message',{message:{content:[{type:'text',text:'完整详细答案'}]}}),[])
 assert.deepEqual(feed('turn/end',{reason:{kind:'completed'}}).map(r=>r.text),['完整详细答案'])
 assert.deepEqual(feed('turn/end',{reason:{kind:'completed'}}),[])
})
test('project IM result is independent of later Web chat; Web answer never echoes to IM',()=>{
 const state:IMProjection={cursor:-1}
 const sources:Record<string,IMSource>={web:{requestId:'web',channel:'web',purpose:'answer'},result:{requestId:'old-im',channel:'im',purpose:'result',projectId:'p',ticketId:'t',text:'完整结果',summary:'已完成，有一项限制'}}
 const feed=(type:string,data:any={})=>projectIMEvent(state,{type,data,seq:state.cursor+1,time:1} as any,id=>sources[id])
 feed('turn/start');feed('user/message',{id:'web'})
 const result=feed('user/message',{id:'result'});assert.equal(result[0]!.requestId,'old-im');assert.equal(result[0]!.text,'已完成，有一项限制')
 feed('assistant/message',{message:{content:[{type:'text',text:'网页回答'}]}})
 assert.deepEqual(feed('turn/end',{reason:{kind:'completed'}}),[])
})
test('a question about progress is answered, interrupted work is never labelled complete',()=>{
 const state:IMProjection={cursor:-1};const source=()=>({requestId:'progress',channel:'im' as const,purpose:'answer'})
 const feed=(type:string,data:any={})=>projectIMEvent(state,{type,data,seq:state.cursor+1,time:1} as any,source)
 feed('turn/start');feed('user/message',{id:'progress'});feed('assistant/message',{message:{content:[{type:'text',text:'还差一步'}]},interrupted:true})
 assert.deepEqual(feed('turn/end',{reason:{kind:'completed'}}),[])
 feed('turn/start');feed('user/message',{id:'progress'});assert.equal(feed('turn/end',{reason:{kind:'error'}})[0]!.purpose,'failure')
})
