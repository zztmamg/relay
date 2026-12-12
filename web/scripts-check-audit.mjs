import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import { readFile, mkdir, writeFile } from 'node:fs/promises';
import { chromium } from 'playwright-core';
import { browserOptions } from './test/browser-options.mjs';

const base = new URL('.', import.meta.url);
const evidence = new URL('file://' + (process.env.RELAY_AUDIT_EVIDENCE || '/tmp/relay-audit-ui-evidence') + '/');
const server = createServer(async (req, res) => {
  const path = new URL(req.url, 'http://localhost').pathname;
  try {
    const file = await readFile(new URL(`dist${path === '/' ? '/index.html' : path}`, base));
    res.setHeader('Content-Type', path.endsWith('.css') ? 'text/css' : path.endsWith('.js') ? 'text/javascript' : 'text/html');
    res.end(file);
  } catch { res.writeHead(404); res.end(); }
});
await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
const browser = await chromium.launch(browserOptions);
await mkdir(new URL('screenshots', evidence), {recursive:true});

const errors=[],requests=[];
const project={id:'p',name:'协作项目',path:'/work',node_id:'remote',ownerId:'owner',members:[],admins:[],accessVersion:1};
const conversation={id:'discussion',kind:'task',projectId:'p',taskId:'task',title:'审计修复',context:{},version:1};
const task={entry:{id:'task',projectId:'p',ownerId:'owner',title:'审计修复',goal:'修复问题',version:1},conversationId:'discussion',allowedActions:['dispatch'],runtimeStatus:'unbound'};
const messages=[];let previewCalls=0,nodeWrites=0,nameWrites=0;
const context=await browser.newContext({viewport:{width:1280,height:900},locale:'zh-CN'});
const page=await context.newPage();page.setDefaultTimeout(12000);page.on('pageerror',e=>errors.push(e.message));
await page.addInitScript(()=>{window.EventSource=class extends EventTarget {constructor(){super();queueMicrotask(()=>this.onopen?.())}close(){}};});
await page.route('**/api/**',async route=>{
 const req=route.request(),url=new URL(req.url()),path=url.pathname;requests.push([req.method(),path]);const ok=json=>route.fulfill({json});
 if(path==='/api/state')return ok({revision:1,actor:{id:'owner',name:'owner',role:'owner'},projects:[project],settings:{},health:{im:{}}});
 if(path==='/api/workspaces')return ok({workspaces:[{id:'space',name:'工作空间',ownerId:'owner',version:1,assistantId:'assistant'}]});
 if(path==='/api/workspaces/space/projects')return ok({projects:[{projectId:'p',pinned:true}]});
 if(path==='/api/connections')return ok({local_node:{id:'local',can_manage:true},nodes:[{id:'remote',name:'work-node',ssh_host:'root@work-node',binary:'/opt/relay/node/bin/relay-node',can_manage:true,name_customized:true,owner_id:'owner'}]});
 if(path==='/api/nodes')return ok({nodes:[{id:url.searchParams.get('node'),name:url.searchParams.get('node')==='local'?'控制主机':'work-node',hostname:'work-node',status:'online',os:'linux',arch:'amd64',user:'root',cpus:2,pi:{available:false},git:true}]});
 if(path.endsWith('/shares'))return ok({shares:[]});
 if(path==='/api/connections/node'){nodeWrites++;return route.fulfill({status:503,json:{error:'连接保存失败，请重试。'}})}
 if(path==='/api/connections/node/name'){nameWrites++;return ok({ok:true})}
 if(path==='/api/projects/p')return ok(project);
 if(path==='/api/projects/p/tasks')return ok({tasks:[task]});
 if(path==='/api/conversations/discussion')return ok(conversation);
 if(path==='/api/conversations/discussion/messages/preview'){previewCalls++;return route.fulfill({status:503,json:{error:'预览暂不可用'}})}
 if(path==='/api/conversations/discussion/messages'){
  if(req.method()==='POST'){const m={...req.postDataJSON(),actorId:'owner',sequence:messages.length+1,createdAt:new Date().toISOString(),effect:'discussion_only',deliveryState:'saved'};messages.push(m);return ok(m)}
  return ok({messages:messages.filter(m=>m.sequence>Number(url.searchParams.get('after')||0)),next:messages.length,hasMore:false})
 }
 if(path==='/api/inbox')return ok({notifications:[],unavailableProjects:[]});
 if(path==='/api/chats')return ok({chats:[]});
 return route.fulfill({status:404,json:{error:'fixture missing '+path}});
});
const capture=async name=>{await page.screenshot({path:new URL(`screenshots/${name}.png`,evidence).pathname,fullPage:true});assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth));};
try {
 await page.goto(`http://127.0.0.1:${server.address().port}/?view=nodes&workspace=space`);
 const row=page.locator('.node-row').filter({has:page.getByRole('textbox',{name:'work-node 的名称'})});
 await row.locator('summary').click();
 const field=row.getByRole('textbox',{name:'work-node 的名称'});
 const hint=await field.getAttribute('aria-description');
 assert.match(hint,/SSH 别名.*不能含点号.*最多 63 个字符/);
 assert.equal(await field.getAttribute('maxlength'),'63');
 for(const invalid of ['研发服务器','alias.invalid','-leading']){
  await field.fill(invalid);await field.press('Enter');
  await page.getByText('work-node：'+hint,{exact:true}).waitFor();
  assert.equal(await field.getAttribute('aria-invalid'),'true');
  assert.equal(nameWrites,0,'invalid remote name is rejected before the request');
  await page.keyboard.press('Escape');
  await field.focus();await field.press('Escape');
 }
 for(const width of [1280,390]){
  await page.setViewportSize({width,height:900});
  await row.getByRole('button',{name:'编辑连接'}).click();
  const dialog=page.getByRole('dialog',{name:'编辑远程主机'});
  await dialog.waitFor();
  const save=dialog.getByRole('button',{name:'保存并检查连接'});
  const before=await save.boundingBox();
  await save.click();await dialog.getByRole('alert').filter({hasText:'连接保存失败，请重试。'}).waitFor();
  assert.deepEqual(await save.boundingBox(),before,'save feedback cannot move controls');
  assert.ok(await page.evaluate(()=>document.querySelector('dialog').contains(document.querySelector('.ui-feedback-panel'))),'feedback remains inside dialog');
  await capture(`node-dialog-${width}`);
  await dialog.getByRole('button',{name:'收起主机配置反馈'}).click();
  await page.keyboard.press('Escape');await dialog.waitFor({state:'detached'});
  assert.ok(await row.getByRole('button',{name:'编辑连接'}).evaluate(el=>el===document.activeElement),'closing dialog restores trigger focus');
 }
 await page.setViewportSize({width:1280,height:900});
 await page.evaluate(()=>{window.auditSentinel='same-document'});
 await row.getByRole('link',{name:'协作项目',exact:true}).click();
 await page.getByRole('button',{name:/审计修复/}).waitFor();
 assert.equal(await page.evaluate(()=>window.auditSentinel),'same-document','SPA link retains the document');
 assert.equal(new URL(page.url()).searchParams.get('workspace'),'space');
 await page.goBack();await row.waitFor();await row.locator('summary').click();
 assert.equal(await page.evaluate(()=>window.auditSentinel),'same-document');
 await row.getByRole('link',{name:'协作项目',exact:true}).click();
 await page.getByRole('button',{name:/审计修复/}).click();
 const input=page.getByRole('textbox',{name:'消息内容'});
 await input.fill('预览失败也能保存');
 await page.getByText('预览暂不可用',{exact:true}).waitFor();
 const previews=previewCalls;
 await page.getByRole('button',{name:'发送',exact:true}).click();
 await page.getByText('预览失败也能保存',{exact:true}).waitFor();
 assert.equal(messages.length,1,'message saved despite preview failure');assert.equal(previewCalls,previews,'send did not add another preview request');
 await capture('preview-failure-send');
 await page.goto(`http://127.0.0.1:${server.address().port}/?view=nodes&workspace=space`);
 const alias='a_1-'+'x'.repeat(59);
 await field.fill(alias);await field.press('Enter');
 await page.getByRole('textbox',{name:alias+' 的名称'}).waitFor();
 assert.equal(nameWrites,1,'63-character alias is saved once');
 assert.deepEqual(errors,[]);
 await writeFile(new URL('screenshots/checks.json',evidence),JSON.stringify({errors,previewCalls,nodeWrites,nameWrites,messages:messages.length},null,2));
 console.log(JSON.stringify({errors,previewCalls,nodeWrites,nameWrites,messages:messages.length}));
}catch(error){await page.screenshot({path:new URL('screenshots/failure.png',evidence).pathname,fullPage:true});console.error((await page.locator('body').innerText()).slice(-3000));throw error}
finally{await browser.close();await new Promise(resolve=>server.close(resolve));}
