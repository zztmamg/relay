import assert from 'node:assert/strict'
import { createServer } from 'vite'
import { chromium } from '@playwright/test'
import { fileURLToPath } from 'node:url'
import { browserOptions } from './browser-options.mjs'

const server = await createServer({root:fileURLToPath(new URL('../',import.meta.url)),server:{host:'127.0.0.1',port:0}})
await server.listen()
const origin = 'http://127.0.0.1:'+server.httpServer.address().port
const browser = await chromium.launch(browserOptions)
try {
  for (const width of [1280,390]) {
    const page = await browser.newPage({viewport:{width,height:850}})
    page.setDefaultTimeout(7000)
    const errors = [], actions = []
    page.on('pageerror',e=>errors.push(e.message))
    const project = {id:'p',name:'服务项目',path:'/srv/demo',ownerId:'owner',members:['alice'],admins:[],accessVersion:1,node_id:'local',resources:[]}
    const draft = {id:'access-one',projectId:'p',projectName:project.name,ticketId:'ticket',nodeName:'生产机器',nodeId:'extra',
      triggerId:'user-request',requesterId:'alice',shareVersion:1,planVersion:1,version:1,minutes:10,reason:'核对订单状态',state:'draft',
      createdAt:new Date().toISOString(),canForward:true,canDecide:false,canCancel:true}
    let actor = 'alice', item = draft
    await page.route('**/api/**',async route=>{
      const req = route.request(), path = new URL(req.url()).pathname, ok = json=>route.fulfill({json})
      if(path==='/api/events')return route.fulfill({contentType:'text/event-stream',body:': test\n\n'})
      if(path==='/api/state')return ok({actor:{id:actor,role:actor==='owner'?'owner':'member'},revision:1,projects:[project],settings:{},health:{}})
      if(path==='/api/workspaces')return ok({workspaces:[{id:'a',ownerId:actor,name:'工作',version:1,assistantId:'assistant',createdAt:draft.createdAt}]})
      if(path==='/api/workspaces/a/projects')return ok({projects:[{projectId:'p',workspaceId:'a',pinned:false}]})
      if(path==='/api/accounts')return ok({accounts:[{id:'alice',name:'小林',role:'member'},{id:'owner',name:'小陈',role:'owner'}]})
      if(path==='/api/connections')return ok({nodes:[],providers:[{models:[{id:'m'}]}],local_node_visible:true})
      if(path==='/api/inbox')return ok({notifications:actor==='alice'?[{kind:'node_access',id:'alert',projectId:'p',nodeAccess:item,read:false,text:item.reason}]:[],unavailableProjects:[],messages:[]})
      if(path==='/api/projects/p')return ok(project)
      if(path==='/api/projects/p/tasks')return ok({tasks:[]})
      if(path==='/api/projects/p/group')return ok({id:'group',projectId:'p',kind:'project_group',title:'项目群',context:{},version:1})
      if(path==='/api/conversations/group/messages')return ok({next:0,messages:[],replies:[],hasMore:false})
      if(path==='/api/node-access')return ok({requests:item.sentAt?[{...item,canDecide:actor==='owner'&&item.state==='pending',canCancel:false}]:[]})
      if(path==='/api/node-access/access-one'&&req.method()==='POST'){
        const {action,expectedVersion}=req.postDataJSON()
        assert.equal(expectedVersion,item.version)
        actions.push(action)
        if(action==='forward'){
          assert.equal(actor,'alice')
          item={...item,state:'pending',version:2,canForward:false,sentAt:draft.createdAt}
        }else{
          assert.equal(actor,'owner')
          item={...item,state:'approved',decidedBy:actor,version:3,canDecide:false}
        }
        return ok(item)
      }
      if(path==='/api/chats')return ok({chats:[]})
      return route.fulfill({status:404,json:{error:'fixture missing'}})
    })
    const button = name=>page.getByRole('button',{name,exact:true})
    await page.goto(origin+'/?view=superagent&project=@private&workspace=a&section=inbox')
    await button('同意发到项目群').waitFor()
    assert.equal(await button('批准节点访问').count(),0)
    assert.equal(await button('直接批准，不发群').count(),0)
    assert.deepEqual(actions,[])
    await button('同意发到项目群').click()
    await page.getByText('已发到项目群，等待审批',{exact:true}).waitFor()
    assert.deepEqual(actions,['forward'])
    actor='owner'
    await page.goto(origin+'/?view=superagent&project=p&section=group&workspace=a')
    await button('节点申请，1 条待审批').click()
    await button('批准节点访问').waitFor()
    assert.equal(await button('同意发到项目群').count(),0)
    await button('批准节点访问').click()
    await page.getByText('已批准，尚未建立连接',{exact:true}).waitFor()
    assert.deepEqual(actions,['forward','approve'])
    assert.deepEqual(errors,[])
    assert.equal(await page.locator('dialog').evaluate(d=>d.scrollWidth<=d.clientWidth+1),true)
    assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),true)
    await page.close()
    console.log('PASS requester inbox, group approval and no implied connection at '+width+'px')
  }
} finally {await browser.close();await server.close()}
