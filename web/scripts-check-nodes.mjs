import assert from 'node:assert/strict';
import {createServer} from 'vite';
import {chromium, expect} from '@playwright/test';
import {fileURLToPath} from 'node:url';
import {browserOptions} from './test/browser-options.mjs';

const server=await createServer({root:fileURLToPath(new URL('.',import.meta.url)),server:{host:'127.0.0.1',port:0}});
await server.listen();
const browser=await chromium.launch(browserOptions);
const page=await browser.newPage({viewport:{width:1280,height:900}});
const errors=[];page.on('pageerror',error=>errors.push(error.message));
let failTasks=false, slowRequests=0, releaseFirst, releaseTimeout;
let holdTimeout=false;
const firstHeld=new Promise(resolve=>{releaseFirst=resolve});
const timeoutHeld=new Promise(resolve=>{releaseTimeout=resolve});
const projects=[{id:'p',node_id:'fast',name:'在线项目',path:'/project'}, {id:'q',node_id:'slow',name:'离线项目',path:'/other'}];
const state={actor:{id:'owner',name:'Owner',role:'owner'},revision:1,projects,tasks:[],agents:[],settings:{},health:{},capabilities:{}};
const config=[{id:'fast',name:'在线节点',ssh_host:'fast',binary:'/node'},{id:'slow',name:'离线节点',ssh_host:'slow',binary:'/node'}];
const info=(id,status='online')=>({id,name:{local:'本机',fast:'在线节点',slow:'离线节点'}[id],hostname:id,status,user:'root',cpus:2,os:'linux',arch:'amd64',pi:{available:false},sandbox:false,git:true,observed_at:'2026-11-09T00:00:00Z',...(status==='offline'?{error:'SSH 连接失败或节点未安装'}:{})});
const task={entry:{id:'ticket',projectId:'p',ownerId:'owner',title:'真实 DSH 任务',start:{inputId:'start'},version:1},conversationId:'c',runtime:{id:'ticket',sessionId:'worker',nodeId:'fast',questions:[]},allowedActions:['input'],runtimeStatus:'available'};
try{
 await page.route('**/api/**',async route=>{
  const url=new URL(route.request().url()),path=url.pathname;
  if(path==='/api/events')return route.fulfill({contentType:'text/event-stream',body:': fixture\n\n'});
  if(path==='/api/state')return route.fulfill({json:state});
  if(path==='/api/connections')return route.fulfill({json:{nodes:config}});
  if(path==='/api/nodes'){
   const id=url.searchParams.get('node');
   assert.ok(id,'node page must not call the aggregate endpoint');
   if(id==='slow'){
    slowRequests++;
    if(slowRequests===1){await firstHeld;return route.fulfill({json:{nodes:[info(id)]}}).catch(()=>{})}
    if(holdTimeout){await timeoutHeld;return route.fulfill({json:{nodes:[info(id)]}}).catch(()=>{})}
    return route.fulfill({json:{nodes:[info(id,'offline')]}}).catch(()=>{});
   }
   return route.fulfill({json:{nodes:[info(id)]}}).catch(()=>{});
  }
  if(/^\/api\/nodes\/[^/]+\/shares$/.test(path))return route.fulfill({json:{shares:[]}});
  if(path==='/api/projects/p/tasks')return route.fulfill(failTasks?{status:503,json:{error:'任务暂不可读，请核对连接。'.repeat(70)}}:{json:{tasks:[task]}});
  if(path==='/api/projects/q/tasks')return route.fulfill({json:{tasks:[]}});
  return route.fulfill({json:{events:[],history:[],models:[],providers:{},runtimes:{}}});
 });
 await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/?view=nodes`);
 const fast=page.locator('.node-card').filter({has:page.getByRole('heading',{name:'在线节点',exact:true})});
 const slow=page.locator('.node-card').filter({has:page.getByRole('heading',{name:'离线节点',exact:true})});
 const link=fast.getByRole('link',{name:'真实 DSH 任务'});
 await expect(fast.getByText('节点在线',{exact:true})).toBeVisible({timeout:4000});
 await expect(slow.getByText('检查中',{exact:true})).toBeVisible();
 await expect(link).toBeVisible();
 assert.equal(await link.getAttribute('href'),'?view=superagent&project=p&task=ticket');
 assert.equal(await page.getByRole('button',{name:'检查连接',exact:true}).isDisabled(),false,'slow SSH must not disable retry');
 assert.equal(await fast.getByText('Pi',{exact:true}).count(),0);

 // Refresh while the first slow request is still pending. Its late result must
 // never overwrite the newer offline observation.
 await page.getByRole('button',{name:'检查连接',exact:true}).click();
 await expect(slow.getByText('未连接',{exact:true})).toBeVisible();
 releaseFirst();
 await page.waitForTimeout(100);
 await expect(slow.getByText('未连接',{exact:true})).toBeVisible();
 await page.getByRole('button',{name:'收起节点反馈'}).click();

 for(const width of [1280,390]){
  await page.setViewportSize({width,height:900});
  const before=await link.boundingBox(),toolbar=await page.locator('.page-toolbar').boundingBox();
  failTasks=true;await page.getByRole('button',{name:'检查连接',exact:true}).click();
  const feedback=page.getByRole('dialog',{name:'节点反馈'});
  await expect(feedback.getByText(/任务暂不可读/)).toBeVisible();
  assert.deepEqual(await link.boundingBox(),before,'failed refresh must retain task and its position');
  assert.deepEqual(await page.locator('.page-toolbar').boundingBox(),toolbar,'feedback must not move controls');
  await page.getByRole('button',{name:'收起节点反馈'}).click();
  await page.screenshot({path:`/tmp/relay-node-independent-${width}.png`,fullPage:true});
  failTasks=false;await page.getByRole('button',{name:'检查连接',exact:true}).click();
  await expect(fast.getByText('节点在线',{exact:true})).toBeVisible();
  await expect(link).toBeVisible();
  assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth+1),'horizontal overflow');
  const close=page.getByRole('button',{name:'收起节点反馈'});
  if(await close.isVisible())await close.click();
 }

 // Exercise the actual 25-second bound using the browser clock, with one node
 // still blocked and the other node and task independently available.
 holdTimeout=true;
 await page.clock.install();
 await page.getByRole('button',{name:'检查连接',exact:true}).click();
 await expect(slow.getByText('检查中',{exact:true})).toBeVisible();
 await expect(fast.getByText('节点在线',{exact:true})).toBeVisible();
 await expect(link).toBeVisible();
 await page.clock.fastForward(25_100);
 await expect(slow.getByText('状态待确认',{exact:true})).toBeVisible();
 await expect(page.getByRole('dialog',{name:'节点反馈'}).getByText(/读取超时/)).toBeVisible();
 assert.equal(await page.getByRole('button',{name:'检查连接',exact:true}).isDisabled(),false);
 releaseTimeout();
 assert.deepEqual(errors,[]);
 console.log('PASS independent node cards, task links, retry, stale responses, bounded timeout and 1280/390 feedback layout');
}finally{
 releaseFirst();releaseTimeout();await browser.close();await server.close();
}
