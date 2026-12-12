import assert from 'node:assert/strict';
import {createServer} from 'vite';
import {chromium} from '@playwright/test';
import {fileURLToPath} from 'node:url';
import {browserOptions} from './test/browser-options.mjs';

const server=await createServer({root:fileURLToPath(new URL('.',import.meta.url)),server:{host:'127.0.0.1',port:0}});
await server.listen();
const browser=await chromium.launch(browserOptions);
const page=await browser.newPage();page.setDefaultTimeout(8000);
const origin=`http://127.0.0.1:${server.httpServer.address().port}`;
const errors=[];page.on('pageerror',e=>errors.push(e.message));
const provider={id:'test',name:'测试供应商',base_url:'https://example.invalid/v1',api:'openai-responses',key_configured:false,models:[]};
const mcp={project_id:'p',id:'m',name:'资料服务',url:'https://example.invalid/mcp',transport:'streamable_http',enabled:true,revision:1,has_secret:false,roles:['worker']};
let saveFails=true,catalogFails=false,probeFails=true,releaseProbe;
const longError='连接尚未就绪，请核对配置后重试。'.repeat(45);
await page.route('**/api/**',async route=>{
  const req=route.request(),path=new URL(req.url()).pathname;
  if(path==='/api/events')return route.fulfill({contentType:'text/event-stream',body:': fixture\n\n'});
  if(path==='/api/state')return route.fulfill({json:{actor:{id:'owner',name:'所有者',role:'owner'},revision:1,projects:[{id:'p',name:'核查项目',path:'/p',node_id:'local',ownerId:'owner',accessVersion:1,members:[],admins:[],resources:[]}],settings:{},health:{}}});
  if(path==='/api/workspaces')return route.fulfill({json:{workspaces:[{id:'space',name:'个人空间',ownerId:'owner',version:1,assistantId:'assistant',createdAt:new Date().toISOString()}]}});
  if(path==='/api/workspaces/space/projects')return route.fulfill({json:{projects:[{workspaceId:'space',projectId:'p',pinned:false}]}});
  if(path==='/api/projects/p')return route.fulfill({json:{id:'p',name:'核查项目',path:'/p',node_id:'local',ownerId:'owner',accessVersion:1,members:[],admins:[],resources:[]}});
  if(path==='/api/accounts')return route.fulfill({json:{accounts:[{id:'owner',username:'owner',name:'所有者',role:'owner'}]}});
  if(path==='/api/accounts/invites')return route.fulfill({json:{invites:[]}});
  if(path==='/api/me')return route.fulfill({json:{actor:{id:'owner',name:'所有者',role:'owner'},passwordSet:true}});
  if(path==='/api/inbox')return route.fulfill({json:{notifications:[],unavailableProjects:[]}});
  if(path.startsWith('/api/superagent/projects/'))return route.fulfill({json:{project:{routerModel:null,workerModel:null}}});
  if(path==='/api/connections')return route.fulfill({json:{providers:[provider],nodes:[],dingtalk:{enabled:false},dingtalk_secret_configured:false}});
  if(path==='/api/connections/provider')return route.fulfill(saveFails?{status:409,json:{error:longError}}:{json:provider});
  if(path==='/api/connections/models')return route.fulfill(catalogFails?{status:409,json:{error:longError}}:{json:{models:[],fetched_at:new Date().toISOString(),warnings:['接口能力尚待核实。'.repeat(30)]}});
  if(path==='/api/projects/p/mcp')return route.fulfill(req.method()==='GET'?{json:{servers:[mcp]}}:{status:409,json:{error:longError}});
  if(path==='/api/projects/p/mcp/m/probe'){
    await new Promise(resolve=>{releaseProbe=resolve});
    return route.fulfill({json:{reports:[{server_id:'m',revision:1,status:probeFails?'failed':'ready',tool_count:probeFails?0:1,...(probeFails?{error:longError}:{tools:[{name:'read',description:'读取资料'}]})}],tools:[]}});
  }
  if(path==='/api/projects/p/wiki')return route.fulfill({json:{enabled:false,canManage:true}});
  return route.fulfill({status:404,json:{error:'fixture unavailable'}});
});
async function boxes(selectors){return Promise.all(selectors.map(s=>page.locator(s).boundingBox()));}
async function contained(label){const b=await page.getByRole('dialog',{name:label,exact:true}).boundingBox(),v=page.viewportSize();assert.ok(b&&b.x>=0&&b.y>=0&&b.x+b.width<=v.width+1&&b.y+b.height<=v.height+1,`${label} outside viewport`);}
try{
  for(const width of [1280,390]){
    await page.setViewportSize({width,height:900});saveFails=true;probeFails=true;
    await page.goto(origin+'/?view=settings');
    await page.getByRole('tab',{name:'模型与供应商',exact:true}).click();
    await page.getByRole('button',{name:'管理',exact:true}).click();
    const dialog=page.getByRole('dialog',{name:'测试供应商 · 供应商设置',exact:true});
    const before=await boxes(['.settings-dialog-head','.settings-dialog input[type="password"]','.settings-dialog-foot']);
    await dialog.getByRole('button',{name:'保存供应商',exact:true}).click();
    await page.getByRole('dialog',{name:'供应商反馈',exact:true}).getByRole('alert').waitFor();
    assert.deepEqual(await boxes(['.settings-dialog-head','.settings-dialog input[type="password"]','.settings-dialog-foot']),before,'provider error moved controls');
    await contained('供应商反馈');
    await page.getByRole('button',{name:'收起供应商反馈'}).click();
    assert.deepEqual(await boxes(['.settings-dialog-head','.settings-dialog input[type="password"]','.settings-dialog-foot']),before);
    saveFails=false;catalogFails=false;
    const discover=dialog.getByRole('button',{name:'保存连接并获取模型',exact:true});
    await discover.click();await page.getByText('从上游选择模型',{exact:true}).waitFor();
    await page.getByRole('dialog',{name:'供应商反馈',exact:true}).getByText(/接口能力尚待核实/).waitFor();
    await contained('供应商反馈');await page.getByRole('button',{name:'收起供应商反馈'}).click();
    await discover.scrollIntoViewIfNeeded();
    const catalogBefore=await boxes(['.catalog-heading button','.discovery-picker','.settings-dialog-foot']);
    catalogFails=true;await discover.click();
    await page.getByRole('dialog',{name:'供应商反馈',exact:true}).getByRole('alert').waitFor();
    assert.deepEqual(await boxes(['.catalog-heading button','.discovery-picker','.settings-dialog-foot']),catalogBefore,'catalog refresh error moved controls');
    await contained('供应商反馈');await page.getByRole('button',{name:'收起供应商反馈'}).click();
    await dialog.getByRole('button',{name:'保存供应商',exact:true}).click();
    await dialog.waitFor({state:'hidden'});
    await page.goto(origin+'/?view=superagent&project=p&section=settings');
    await page.getByRole('button',{name:'MCP 工具配置',exact:true}).click();
    const card=page.locator('.mcp-server-card');await card.waitFor();
    const stable=['.mcp-server-heading','.mcp-server-actions','.mcp-tool-list'];
    const cardBefore=await boxes(stable);
    await page.getByRole('button',{name:'探测工具',exact:true}).click();
    await page.getByText('正在探测',{exact:true}).waitFor();
    assert.deepEqual(await boxes(stable),cardBefore,'probe loading moved controls');
    while(!releaseProbe)await page.waitForTimeout(20);
    releaseProbe();releaseProbe=undefined;
    await page.getByRole('dialog',{name:'资料服务 探测反馈',exact:true}).getByRole('alert').waitFor();
    assert.deepEqual(await boxes(stable),cardBefore,'probe error moved controls');await contained('资料服务 探测反馈');
    await page.getByRole('button',{name:'收起资料服务 探测反馈'}).click();
    probeFails=false;await page.getByRole('button',{name:'探测工具',exact:true}).click();
    while(!releaseProbe)await page.waitForTimeout(20);
    releaseProbe();releaseProbe=undefined;
    await page.getByText('探测通过',{exact:true}).waitFor();
    assert.deepEqual(await boxes(stable),cardBefore,'probe success moved controls');
    await page.getByText('1 个工具已发现',{exact:true}).click();await card.getByText('read',{exact:true}).waitFor();
    await page.getByRole('button',{name:'编辑',exact:true}).click();
    const mcpDialog=page.getByRole('dialog',{name:'编辑项目 MCP 服务',exact:true});
    const editorBefore=await boxes(['.settings-dialog:has(.mcp-editor) .mcp-editor input[type="password"]','.settings-dialog:has(.mcp-editor) form > .settings-dialog-foot']);
    await mcpDialog.getByRole('button',{name:'保存配置',exact:true}).click();
    await page.getByRole('dialog',{name:'MCP 配置反馈',exact:true}).getByRole('alert').waitFor();
    assert.deepEqual(await boxes(['.settings-dialog:has(.mcp-editor) .mcp-editor input[type="password"]','.settings-dialog:has(.mcp-editor) form > .settings-dialog-foot']),editorBefore,'MCP error moved controls');
    await contained('MCP 配置反馈');
    await page.getByRole('button',{name:'收起MCP 配置反馈'}).click();
    await page.screenshot({path:`/tmp/relay-audit-configuration-${width}.png`,fullPage:true});
    await mcpDialog.getByRole('button',{name:'取消',exact:true}).click();
    console.log(`PASS configuration feedback and real form paths at ${width}px`);
  }
  assert.deepEqual(errors,[]);
}catch(error){await page.screenshot({path:'/tmp/relay-audit-configuration-failure.png',fullPage:true});throw error}
finally{await browser.close();await server.close()}
