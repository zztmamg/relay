import assert from 'node:assert/strict';
import {createServer} from 'vite';
import {chromium} from '@playwright/test';
import {fileURLToPath} from 'node:url';
import {browserOptions} from './test/browser-options.mjs';

// Drives the real Wiki page against a fixture API: enable, read, follow a
// link, search, history, view a change, undo it.
const server=await createServer({root:fileURLToPath(new URL('.',import.meta.url)),server:{host:'127.0.0.1',port:0}});
await server.listen();
const browser=await chromium.launch(browserOptions);
const page=await browser.newPage();page.setDefaultTimeout(8000);
const origin=`http://127.0.0.1:${server.httpServer.address().port}`;
const errors=[];page.on('pageerror',e=>errors.push(e.message));
const project={id:'p',name:'核查项目',path:'/p',node_id:'local',ownerId:'owner',accessVersion:1,members:[],admins:[],resources:[]};
const bodies={
  'index.md':'---\ntitle: 首页\n---\n# 项目 Wiki\n\n- [[deploy|部署方式]]\n- [数据库](db/postgres.md)\n- [外部文档](https://example.invalid/doc)\n- [原始决定](../care/decision.md)\n- [缺失](absent.md)\n- [坏编码](%E0%A4.md)\n- `[[deploy]]`\n',
  'deploy.md':'# 部署\n\n生产用 systemd 管理，发布前必须先固化候选版本。\n\n| 项 | 值 |\n|---|---|\n| 端口 | 7700 |\n',
  'db/postgres.md':'# 数据库\n\nPostgreSQL 18，只监听本机。\n\n[[../deploy.md|上级目录页面]]\n',
  'care/decision.md':'# 同名的其他决定',
  'inbox/2026-11-17-ab12-3.md':'一条待整理的笔记。\n',
};
const change={commit:'1234567890abcdef1234567890abcdef12345678',author:'任务助手',at:'2026-11-17T08:00:00Z',subject:'记录部署方式和原因',files:['deploy.md','index.md']};
let status={enabled:false,canManage:true},reverted=false,failRead=false,configured,previews=0;
await page.route('**/api/**',async route=>{
  const req=route.request(),url=new URL(req.url()),path=url.pathname,json=v=>route.fulfill({json:v});
  if(path==='/api/events')return route.fulfill({contentType:'text/event-stream',body:': fixture\n\n'});
  if(path==='/api/state')return json({actor:{id:'owner',name:'所有者',role:'owner'},revision:1,projects:[project],settings:{},health:{}});
  if(path==='/api/workspaces')return json({workspaces:[{id:'space',name:'个人空间',ownerId:'owner',version:1,assistantId:'assistant',createdAt:new Date().toISOString()}]});
  if(path==='/api/workspaces/space/projects')return json({projects:[{workspaceId:'space',projectId:'p',pinned:false}]});
  if(path==='/api/projects/p')return json(project);
  if(path==='/api/projects/p/tasks')return json({tasks:[]});
  if(path==='/api/projects/p/assistant')return json({id:'router',kind:'project_assistant',projectId:'p',title:'项目助手',context:{},version:1});
  if(path==='/api/conversations/router/session')return json({sessionId:'answer',events:[],nextAfter:0,hasMore:false});
  if(path==='/api/conversations/router/messages')return json({messages:[],next:0,hasMore:false,replies:[{id:'answer',kind:'answer',createdAt:'2026-11-17T08:00:00Z',text:'[[deploy|查看部署]] 和 [deploy.md](deploy.md)，[原文](../care/decision.md)，[未知来源](missing.md)。'}]});
  if(path==='/api/connections')return json({providers:[],nodes:[],local_node_name:'控制主机',local_node_visible:true,dingtalk:{enabled:false}});
  if(path==='/api/inbox')return json({notifications:[],unavailableProjects:[]});
  if(path==='/api/accounts')return json({accounts:[{id:'owner',username:'owner',name:'所有者',role:'owner'}]});
  if(path==='/api/projects/p/wiki')return json(status);
  if(path==='/api/projects/p/wiki/config'){configured=req.postDataJSON();status={enabled:configured.enabled,nodeId:configured.nodeId,directory:configured.directory,canManage:true};return json(status);}
  if(path==='/api/projects/p/wiki/pages'){
    if(url.searchParams.get('preview')==='true')previews++;
    return json({protocol:1,pages:Object.keys(bodies).filter(p=>!(reverted&&p==='deploy.md')).map(p=>({path:p,size:bodies[p].length,modified:'2026-11-17T08:00:00Z'}))});
  }
  if(path==='/api/projects/p/wiki/page'){
    const p=url.searchParams.get('path');
    if(failRead||!bodies[p])return route.fulfill({status:404,json:{error:'没有找到这个页面，它可能已被改名或删除。'.repeat(6)}});
    return json({protocol:1,path:p,body:bodies[p]});
  }
  if(path==='/api/projects/p/wiki/search')return json({protocol:1,hits:url.searchParams.get('query')==='systemd'?[{path:'deploy.md',line:3,snippet:'生产用 systemd 管理，发布前必须先固化候选版本。',matches:1}]:[]});
  if(path==='/api/projects/p/wiki/history')return json({protocol:1,changes:[...(reverted?[{...change,commit:'ffffffffffffffffffffffffffffffffffffffff',author:'所有者',subject:'Revert "记录部署方式和原因"'}]:[]),change,{...change,commit:'0000000000000000000000000000000000000000',author:'Relay',subject:'建立 Wiki',files:['index.md']}]});
  if(path==='/api/projects/p/wiki/change')return json({protocol:1,commit:change.commit,body:'任务助手 2026-11-17T08:00:00Z\n记录部署方式和原因\n\n deploy.md | 3 +++\n\n--- /dev/null\n+++ b/deploy.md\n@@ -0,0 +1,3 @@\n+# 部署\n+\n+生产用 systemd 管理。\n'});
  if(path==='/api/projects/p/wiki/revert'){assert.deepEqual(req.postDataJSON(),{commit:change.commit});reverted=true;return json({protocol:1});}
  if(path.startsWith('/api/superagent/projects/'))return json({project:{routerModel:null,workerModel:null}});
  return route.fulfill({status:404,json:{error:'fixture unavailable'}});
});
const box=s=>page.locator(s).boundingBox();
try{
  for(const width of [1280,390]){
    status={enabled:false,canManage:true};reverted=false;failRead=false;
    await page.setViewportSize({width,height:900});
    await page.goto(origin+'/?view=superagent&project=p&section=wiki');
    await page.getByText('这个项目还没有启用 Wiki',{exact:true}).waitFor();
    await page.getByRole('button',{name:'启用 Wiki',exact:true}).click();
    const dialog=page.getByRole('dialog',{name:'Wiki 设置',exact:true});
    const submit=dialog.getByRole('button',{name:'启用 Wiki',exact:true});
    assert.equal(await submit.isDisabled(),true,'a relative directory must not be accepted');
    await dialog.getByRole('textbox').fill('/srv/wiki/p');
    await submit.click();await dialog.waitFor({state:'hidden'});
    assert.deepEqual(configured,{enabled:true,nodeId:'local',directory:'/srv/wiki/p'});
    // Reading: the index shows without front matter, Obsidian links work.
    await page.getByRole('heading',{name:'项目 Wiki',exact:true}).waitFor();
    assert.equal(await page.getByText('title: 首页').count(),0,'front matter is not page content');
    assert.equal(await page.getByRole('link',{name:'外部文档'}).getAttribute('href'),'https://example.invalid/doc');
    assert.equal(await page.locator('.wiki-source').count(),3);
    assert.match(await page.locator('.wiki-source').first().innerText(),/\.\.\/care\/decision.md/);
    assert.equal(await page.locator('.wiki-markdown code').innerText(),'[[deploy]]');
    await page.getByText('待整理的笔记',{exact:true}).waitFor();
    await page.getByRole('link',{name:'数据库',exact:true}).click();
    await page.getByRole('link',{name:'上级目录页面'}).click();
    await page.getByRole('heading',{name:'部署',exact:true}).waitFor();
    await page.goBack();
    await page.getByRole('heading',{name:'数据库',exact:true}).waitFor();
    await page.reload();
    await page.getByRole('heading',{name:'数据库',exact:true}).waitFor();
    await page.goBack();
    await page.getByRole('heading',{name:'项目 Wiki',exact:true}).waitFor();
    const layoutBefore=await box('.wiki-layout');
    await page.getByRole('link',{name:'部署方式',exact:true}).click();
    await page.getByRole('heading',{name:'部署',exact:true}).waitFor();
    await page.getByRole('cell',{name:'7700',exact:true}).waitFor();
    assert.equal(await page.getByRole('link',{name:'外部文档'}).count(),0);
    // A failed read reports in the fixed status line; nothing moves.
    failRead=true;
    await page.locator('.wiki-nav').getByRole('button',{name:'postgres.md',exact:true}).click();
    await page.locator('.wiki-status.is-error').waitFor();
    assert.deepEqual(await box('.wiki-layout'),layoutBefore,'an error moved the reading panes');
    failRead=false;
    await page.locator('.wiki-nav').getByRole('button',{name:'index.md',exact:true}).click();
    await page.getByRole('heading',{name:'项目 Wiki',exact:true}).waitFor();
    assert.deepEqual(await box('.wiki-layout'),layoutBefore,'clearing the error moved the reading panes');
    // Search.
    await page.getByRole('textbox',{name:'查找页面内容'}).fill('systemd');
    await page.getByRole('textbox',{name:'查找页面内容'}).press('Enter');
    await page.locator('.wiki-nav').getByText('生产用 systemd 管理',{exact:false}).click();
    await page.getByRole('heading',{name:'部署',exact:true}).waitFor();
    await page.getByText('deploy.md · 第 3 行').waitFor();
    await page.locator('[data-wiki-hit]').filter({hasText:'systemd'}).waitFor();
    await page.getByRole('button',{name:'清除查找'}).click();
    await page.screenshot({path:`/tmp/relay-wiki-page-${width}.png`,fullPage:true});
    // History, one change, undo.
    await page.getByRole('button',{name:'全部修改记录'}).click();
    await page.getByRole('button',{name:/记录部署方式和原因/}).click();
    await page.locator('.wiki-diff .is-added').first().waitFor();
    await page.screenshot({path:`/tmp/relay-wiki-change-${width}.png`,fullPage:true});
    await page.getByRole('button',{name:'撤销这次修改'}).click();
    const confirm=page.getByRole('dialog',{name:'撤销这次修改',exact:true});
    await confirm.getByRole('button',{name:'撤销',exact:true}).click();
    await confirm.waitFor({state:'hidden'});
    await page.getByRole('button',{name:/Revert/}).waitFor();
    assert.equal(await page.locator('.wiki-nav').getByRole('button',{name:'deploy.md',exact:true}).count(),0,'the undone page is gone from the list');
    assert.deepEqual(await box('.wiki-layout'),layoutBefore,'undo feedback moved the reading panes');
    const doc=await page.evaluate(()=>document.documentElement.scrollWidth-document.documentElement.clientWidth);
    assert.ok(doc<=1,`page scrolls sideways at ${width}px`);
    reverted=false;previews=0;
    await page.goto(origin+'/?view=superagent&project=p&workspace=space&section=assistant');
    const linked=page.getByRole('link',{name:'查看部署',exact:true});
    await linked.waitFor();
    assert.equal(previews,1,'all citations must share a single read-only catalogue request');
    const citation=await linked.getAttribute('href');
    assert.equal(await page.getByRole('link',{name:'deploy.md',exact:true}).getAttribute('href'),citation);
    assert.equal(await page.locator('.wiki-source').count(),2);
    assert.deepEqual(Object.fromEntries(new URL(citation,origin).searchParams),{view:'superagent',project:'p',workspace:'space',section:'wiki',wikiPage:'deploy.md'});
    await linked.click();
    await page.getByRole('heading',{name:'部署',exact:true}).waitFor();
    await page.goBack();
    await linked.waitFor();
    console.log(`PASS wiki citations, reading, search, history and undo at ${width}px`);
  }
  assert.deepEqual(errors,[]);
}finally{await browser.close();await server.close();}
