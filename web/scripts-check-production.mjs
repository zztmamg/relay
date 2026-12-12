import assert from 'node:assert/strict';
import {origin, token} from './test/verification-config.mjs';
import {readFileSync,writeFileSync} from 'node:fs';
import {chromium} from '@playwright/test';
import {browserOptions} from './test/browser-options.mjs';
assert.ok(process.env.RELAY_VERIFY_PROOF, 'Set RELAY_VERIFY_PROOF to a local JSON proof file');
const proof=JSON.parse(readFileSync(process.env.RELAY_VERIFY_PROOF, 'utf8'));
const browser=await chromium.launch(browserOptions);
const context=await browser.newContext({viewport:{width:1280,height:900}});
const errors=[];
let page;
try{
 const login=await context.request.post(origin+'/api/login',{headers:{origin},data:{token}});assert.equal(login.status(),200);
 page=await context.newPage();page.on('pageerror',e=>errors.push(e.message));page.setDefaultTimeout(30000);
 if(process.env.RELAY_VERIFY_CUTOVER==='1'){
  await page.goto(origin);await page.getByRole('region',{name:'对话与任务'}).waitFor();
  await page.getByRole('heading',{name:'个人对话',exact:true}).waitFor();
  const state=await (await context.request.get(origin+'/api/state')).json();
  assert.equal(state.orchestration.legacy_retired,true);assert.equal((state.tasks||[]).length,0);assert.equal((state.agents||[]).length,0);
  assert.equal(await page.getByText(/旧任务|旧 Workers|旧会话历史/).count(),0);
  for(const path of ['/api/agents/old/history','/api/tasks/old/changes','/api/runtimes'])assert.equal((await context.request.get(origin+path)).status(),410);
  for(const type of ['task.resume','task.create','session.create','supervisor.message'])assert.equal((await context.request.post(origin+'/api/commands',{headers:{origin},data:{type,payload:{id:'old',confirmed:true}}})).status(),409);
  let tasksChecked=0;
  for(const project of state.projects){
   const response=await context.request.get(`${origin}/api/superagent/projects/${project.id}/tasks`);assert.equal(response.status(),200);
   for(const task of (await response.json()).tasks){
    await page.goto(`${origin}/?view=superagent&project=${project.id}&task=${task.id}`);
    await page.getByRole('heading',{name:task.title,exact:true}).waitFor();
    await page.getByRole('button',{name:'查看 Router 会话',exact:true}).click();
    await page.getByRole('heading',{name:'项目 Router 会话',exact:true}).waitFor();
    assert.equal(new URL(page.url()).searchParams.get('task'),null);
    await page.reload();await page.getByRole('heading',{name:'项目 Router 会话',exact:true}).waitFor();
    await page.goBack();await page.getByRole('heading',{name:task.title,exact:true}).waitFor();
    tasksChecked++;
   }
  }
  await page.goto(`${origin}/?view=superagent&project=${state.projects[0].id}&task=nonexistent-audit-link`);
  await page.getByRole('heading',{name:'任务不可访问',exact:true}).waitFor();
  assert.equal(await page.getByRole('button',{name:'发送任务输入'}).isDisabled(),true);
  console.log(`Production click/reload/history checked for all ${tasksChecked} tasks; invalid task input disabled.`);
 }
 for(const p of proof.projects){
  console.log('Checking production task',p.node,p.task);
  await page.goto(`${origin}/?view=superagent&project=${p.id}&task=${p.task}`);
  await page.locator('.sa-task-header').waitFor();assert.ok((await page.locator('.sa-task-header').innerText()).includes(p.node));
  await page.locator('.sa-action').first().waitFor();
  await page.screenshot({path:`/tmp/relay-production-${p.node}-1280.png`,fullPage:true});
  await page.setViewportSize({width:390,height:844});
  await page.locator('.compact-navigation').waitFor({state:'visible'});
  await page.waitForTimeout(300);
  await page.screenshot({path:`/tmp/relay-production-${p.node}-390.png`,fullPage:true});
  await page.getByRole('button',{name:'查看任务文件',exact:true}).click();
  if(process.env.RELAY_VERIFY_CUTOVER==='1'){
   await page.getByRole('button',{name:'proof.json',exact:true}).click();
   await page.locator('pre').filter({hasText:'"uid": 0'}).first().waitFor();
   await page.screenshot({path:`/tmp/relay-production-${p.node}-artifact.png`,fullPage:true});
  }
  await page.setViewportSize({width:1280,height:900});
  await page.waitForTimeout(300);
 }
 if(process.env.RELAY_VERIFY_CUTOVER==='1'){
  await page.goto(origin+'/?view=nodes');await page.locator('.node-card').first().waitFor();
  if(process.env.RELAY_VERIFY_NODE)await page.locator('.node-card').filter({hasText:process.env.RELAY_VERIFY_NODE}).first().waitFor();
  assert.equal(await page.locator('.node-facts').getByText('Pi',{exact:true}).count(),0);
  assert.ok((await page.locator('.node-facts').allTextContents()).filter(t=>t.includes('root')).length>=2);
  await page.screenshot({path:'/tmp/relay-production-nodes.png',fullPage:true});
 }
 assert.deepEqual(errors,[]);console.log('Production browser login, exact task navigation, tool process, responsive view'+(process.env.RELAY_VERIFY_CUTOVER==='1'?', default DSH entry, artifacts and root nodes':'')+' verified.');
}catch(error){
 console.error('Browser errors:',errors);
 if(page){await page.screenshot({path:'/tmp/relay-production-retirement-failure.png',fullPage:true});writeFileSync('/tmp/relay-production-retirement-failure.txt',await page.locator('body').innerText(),{mode:0o600});}
 throw error;
}finally{await browser.close()}
