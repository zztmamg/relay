import test from 'node:test'
import assert from 'node:assert/strict'
import { mkdtempSync,readFileSync,rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { Store } from '../vendor/superagent/src/app/store.ts'
import { PersonalMemory,MemoryOperation } from '../src/personal-memory.ts'
import { TextIndex } from '../src/text-index.ts'

test('personal memory writes files, freezes sessions and rejects stale/ambiguous/capacity writes',()=>{
 const dir=mkdtempSync(join(tmpdir(),'relay-memory-')),store=new Store(join(dir,'state.sqlite'))
 try{const memory=new PersonalMemory(store,join(dir,'space'),'space');const initial=memory.read();memory.frozen('before')
 const op=MemoryOperation.parse({id:'one',expectedVersion:initial.version,target:'user',action:'add',content:'偏好中文回复'});const changed=memory.apply(op)
 assert.equal(readFileSync(join(dir,'space','USER.md'),'utf8'),'偏好中文回复');assert.equal(memory.frozen('before').user,'');assert.equal(memory.frozen('after').user,'偏好中文回复')
 assert.equal(memory.apply(op).version,changed.version)
 const same=MemoryOperation.parse({...op,id:'same',expectedVersion:changed.version});assert.equal(memory.apply(same).unchanged,true)
 assert.throws(()=>memory.apply({...same,content:'different'}),/已有不同内容/)
 assert.throws(()=>memory.apply(MemoryOperation.parse({...op,id:'stale',content:'别的'})),/版本/)
 assert.throws(()=>memory.apply(MemoryOperation.parse({...op,id:'capacity',expectedVersion:changed.version,content:'长'.repeat(1400)})),/超过/)
 memory.apply(MemoryOperation.parse({id:'patch',expectedVersion:changed.version,target:'user',action:'patch',oldText:'中文',content:'简体中文'}))
 assert.equal(memory.read().user,'偏好简体中文回复');assert.equal(new PersonalMemory(store,join(dir,'other'),'other').read().user,'')
 }finally{store.close();rmSync(dir,{recursive:true,force:true})}
})

test('FTS reaches full-text tails and Chinese short words; scope databases remain separate',()=>{
 const dir=mkdtempSync(join(tmpdir(),'relay-index-'));const index=new TextIndex(join(dir,'one.sqlite')),other=new TextIndex(join(dir,'two.sqlite'))
 try{index.put({id:'timeout',version:'1',title:'运行约定',body:'普通内容。'.repeat(2500)+'批处理例外超时120秒。',metadata:{}})
 assert.equal(index.search('超时')[0]?.id,'timeout');assert.equal(index.search('批处理例外')[0]?.id,'timeout');assert.equal(index.search('timeout')[0]?.id,'timeout');assert.deepEqual(other.search('超时'),[])
 index.put({id:'timeout',version:'2',title:'更正',body:'新规则',metadata:{}});assert.deepEqual(index.search('超时'),[]);index.retain([]);assert.deepEqual(index.catalog(),[])
 }finally{index.close();other.close();rmSync(dir,{recursive:true,force:true})}
})

