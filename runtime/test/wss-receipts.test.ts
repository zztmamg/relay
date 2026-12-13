import test from 'node:test'
import assert from 'node:assert/strict'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import type { Context } from '@deepseek-ai/cordis'
import { ApiSessionNotFound } from '@deepseek-ai/dsh-api-session-controller'
import { Wss } from '../src/wss.ts'
import { projectSessionValues, sessionProjections } from '../src/session-experience.ts'

test('unreadable private Session receipts remain unknown without changing the original delivery queue', async () => {
  const directory = await mkdtemp(join(tmpdir(), 'relay-wss-receipt-'))
  let error: Error = new Error('fixture storage unavailable')
  const ctx = { on: () => () => {}, agents: { get: () => undefined }, sessionController: { inspect: async () => { throw error } } } as unknown as Context
  const wss = new Wss(ctx, { id: 'owner', role: 'owner' }, directory, () => [])
  try {
    await wss.receive({ id: 'saved', text: 'Original input', source: 'web' })
    assert.equal(wss.pendingInput('saved'), true, 'pending Effects hold undelivered input before queue actions read inbox')
    assert.equal(wss.pendingInput('absent'), false)
    const original = wss.store.db.prepare('SELECT * FROM effect').all()
    const unknown = await wss.inputReceipts(['saved', 'absent'])
    assert.deepEqual(unknown.map(receipt => receipt.state), ['unknown', 'unknown'])
    assert.match(unknown[0]!.reason!, /待核对/)
    error = new ApiSessionNotFound()
    assert.deepEqual((await wss.inputReceipts(['saved', 'absent'])).map(receipt => receipt.state), ['queued', 'unknown'])
    await assert.rejects(wss.files('.', 0, undefined, false), { status: 409, code: 'session_files_pending' })
    error = new Error('unrelated storage failure')
    await assert.rejects(wss.files('.', 0, undefined, false), error)
    assert.deepEqual(wss.store.db.prepare('SELECT * FROM effect').all(), original, 'read-only reconciliation cannot enqueue, drop or replace the original input')
  } finally { await wss.stop(); await rm(directory, { recursive: true, force: true }) }
})

test('project reply selects its exact dispatched input when Web and IM share one discussion',async()=>{
 const directory=await mkdtemp(join(tmpdir(),'relay-wss-origin-'))
 const ctx={on:()=>()=>{},agents:{get:()=>undefined}} as unknown as Context
 const project={config:{id:'p',ownerId:'owner',members:[]},list:()=>[]} as any
 const wss=new Wss(ctx,{id:'owner',role:'owner'},directory,()=>[project])
 try{
  await wss.receive({id:'web',text:'Web request',source:'web'})
  await wss.receive({id:'im',text:'IM followup',source:'im'})
  const {key}=await import('../vendor/superagent/src/core/ids.ts')
  const {record}=await import('../vendor/superagent/src/kv.ts')
  wss.store.set(record('dispatch:web'),{id:'web',requestId:'web',projectId:'p',threadId:'shared',triggerId:key('relay','p','project-web')})
  wss.store.set(record('dispatch:im'),{id:'im',requestId:'im',projectId:'p',threadId:'shared',triggerId:key('relay','p','project-im')})
  // Exercise delivery's durable attribution without running a model.
  ;(wss as any).effects.idle=async()=>{}
  await wss.deliver('p',{id:'answer',kind:'reply',purpose:'answer',text:'Full answer',channel:{source:'relay',thread:'shared',address:{actorId:'owner',inputId:'project-im'}}})
  const source=wss.store.get(record<any>('im:source:dsh-superagent:reply:p:answer'))
  assert.equal(source.channel,'im');assert.equal(source.requestId,'im')
  await assert.rejects(wss.deliver('p',{id:'wrong',kind:'reply',text:'Wrong',channel:{source:'relay',thread:'shared',address:{actorId:'owner',inputId:'unrelated'}}}),/不属于/)
 }finally{await wss.stop();await rm(directory,{recursive:true,force:true})}
})

test('projectSessionValues and sessionProjections keep only human_input inbox entries', async () => {
  const projected = projectSessionValues({
    contextPressure: { projectedTokens: 4100, contextWindow: 10000 },
    inbox: {
      'next-step': [
        { id: 'internal-1', content: [{ type: 'text', text: JSON.stringify({ kind: 'project_reply', text: 'ignore' }) }] },
        { id: 'human-1', content: [{ type: 'text', text: JSON.stringify({ kind: 'human_input', request_id: 'r1', text: 'hello' }) }] },
      ],
      'next-turn': [
        { id: 'malformed', content: [{ type: 'text', text: 'not json' }] },
      ],
    },
    secretInternalField: 'hidden',
  })
  assert.equal('secretInternalField' in projected, false)
  assert.deepEqual(projected.contextPressure, { projectedTokens: 4100, contextWindow: 10000 })
  assert.equal(projected.inbox?.['next-step'].length, 1)
  assert.equal(projected.inbox?.['next-step'][0].id, 'human-1')
  assert.equal(projected.inbox?.['next-turn'].length, 0)
  const ctx = {
    sessionController: {
      projections: async () => ({
        values: {
          inbox: { 'next-turn': [{ id: 'h2', content: [{ type: 'text', text: JSON.stringify({ kind: 'human_input', request_id: 'r2', text: 'ok' }) }] }] },
        },
      }),
    },
  } as unknown as Context
  const loaded = await sessionProjections(ctx, 'sess-1')
  assert.equal(loaded?.inbox?.['next-turn'][0].id, 'h2')
  const failingCtx = { sessionController: { projections: async () => { throw new Error('gone') } } } as unknown as Context
  assert.equal(await sessionProjections(failingCtx, 'missing'), undefined)
})
