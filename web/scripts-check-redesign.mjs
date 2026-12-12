import assert from 'node:assert/strict';
import {readFile,mkdir,writeFile} from 'node:fs/promises';
import {chromium,expect} from '@playwright/test';
import {browserOptions} from './test/browser-options.mjs';

const metadata=JSON.parse(await readFile(process.env.RELAY_UI_PREVIEW_METADATA,'utf8'));
const origin=process.env.RELAY_UI_URL || 'http://127.0.0.1:5179';
assert.ok(['127.0.0.1','localhost'].includes(new URL(origin).hostname));
const output='/tmp/relay-ui-redesign-20261108-final';
await mkdir(output,{recursive:true});
const browser=await chromium.launch(browserOptions);
const context=await browser.newContext({viewport:{width:1440,height:980}});
const page=await context.newPage(),errors=[],checks=[];
page.on('pageerror',e=>errors.push(e.message));page.setDefaultTimeout(15000);
async function api(path,body){const response=await context.request.fetch(origin+path,{method:body?'POST':'GET',headers:{origin},...(body?{data:body}:{})});assert.ok(response.ok(),`${path}: ${response.status()}`);return response.json()}
async function shot(name){await page.waitForTimeout(400);assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth+1),name+' overflow');await page.screenshot({path:`${output}/${name}.png`,fullPage:true})}
async function composer(){const box=await page.locator('.product-composer').boundingBox();assert.ok(box&&box.y>=0&&box.y+box.height<=page.viewportSize().height+1,'composer in viewport');assert.ok(box.height<140,'compact composer');return box}
try{
 await api('/api/login',{token:metadata.ownerToken});
 const projects=(await api('/api/projects')).projects,project=projects[0];
 const tasks=(await api(`/api/projects/${project.id}/tasks`)).tasks;
 const pending=tasks.find(t=>t.runtime?.plan&&!t.runtime.plan.approval&&!t.runtime.ended);
 const completed=tasks.find(t=>t.runtime?.ended?.outcome==='completed');
 assert.ok(pending&&completed,'run product live flow first');
 const spaces=(await api('/api/workspaces')).workspaces;
 const space=spaces.filter(s=>s.name.startsWith('同名空间')).at(-1) || spaces[0];
 const chats=(await api(`/api/chats?workspaceId=${space.id}`)).chats;
 const chat=chats.at(-1);
 assert.ok(chat);
 await page.goto(`${origin}/?view=superagent&project=@private&workspace=${space.id}&chat=${chat.id}`);
 await page.locator('.product-message').first().waitFor();
 await composer();
 assert.equal(Math.round((await page.locator('.workspace-navigation').boundingBox()).width),56);
 assert.equal(Math.round((await page.locator('.product-rail').boundingBox()).width),244);
 await shot('personal-1440');checks.push('56px rail, 244px session column, compact aligned composer');
 await page.getByRole('button',{name:'个人空间更多操作'}).click();await expect(page.getByRole('button',{name:'重命名',exact:true})).toBeVisible();await page.keyboard.press('Escape');
 await page.goto(`${origin}/?view=superagent&project=${project.id}`);
 await page.locator('.project-issue-row').first().waitFor();await shot('tasks-list-1440');
 const rowCount=await page.locator('.project-issue-row').count();
 await page.getByRole('button',{name:'看板视图'}).click();await expect(page.locator('.project-issue-row')).toHaveCount(rowCount);await shot('tasks-board-1440');
 await page.getByLabel('搜索项目任务').fill('no-such-task');await expect(page.locator('.project-issue-row')).toHaveCount(0);await page.getByLabel('搜索项目任务').fill('');
 checks.push('list and board share actual tasks; search filters without changing state');
 await page.goto(`${origin}/?view=superagent&project=${project.id}&task=${pending.entry.id}`);
 await page.getByRole('button',{name:'批准这版方案',exact:true}).waitFor();await composer();
 const facts=await page.locator('.product-task-facts').boundingBox(),discussion=await page.locator('.product-conversation').boundingBox();
 assert.ok(facts.x>discussion.x&&facts.width<=310&&discussion.width>550,'right properties and primary discussion');
 await shot('task-plan-1440');
 await page.getByRole('button',{name:'任务资料',exact:true}).click();await expect(page.locator('.product-task-facts')).toBeHidden();await composer();await page.getByRole('button',{name:'任务资料',exact:true}).click();
 await page.getByRole('button',{name:'更多任务操作'}).click();await expect(page.getByRole('button',{name:'编辑事项资料',exact:true})).toBeVisible();await page.keyboard.press('Escape');
 checks.push('plan stays inspectable; properties and actions can be opened and closed');
 await page.goto(`${origin}/?view=superagent&project=${project.id}&task=${completed.entry.id}`);
 await page.getByRole('button',{name:'过程与工具',exact:true}).click();await page.locator('.sa-action').first().waitFor();
 await page.getByRole('button',{name:'执行团队',exact:true}).click();await expect(page.getByRole('dialog',{name:'执行团队成员'})).toBeVisible();await shot('execution-team-1440');await page.keyboard.press('Escape');
 checks.push('DSH team opens alongside actual public tool history');
 for(const width of [1280,390]){
  await page.setViewportSize({width,height:844});
  await page.goto(`${origin}/?view=superagent&project=@private&workspace=${space.id}&chat=${chat.id}`);
  await page.locator('.product-message').first().waitFor();await composer();await shot(`personal-${width}`);
  if(width===390){
   const rail=await page.locator('.workspace-navigation').boundingBox();assert.ok(rail.x+rail.width<=1,'mobile navigation is actually offscreen');
   await page.getByRole('button',{name:'打开导航与设置'}).click();await expect(page.getByRole('button',{name:'项目管理',exact:true})).toBeVisible();await page.getByRole('button',{name:'关闭导航',exact:true}).click();
   await page.getByRole('button',{name:/空间与会话/}).click();await expect(page.getByRole('button',{name:'新建私人 Chat'})).toBeVisible();await page.getByRole('button',{name:'收起空间与会话'}).click({position:{x:380,y:120}});
  }
  await page.goto(`${origin}/?view=superagent&project=${project.id}&section=group`);
  await page.locator('.product-message').first().waitFor();await composer();await shot(`project-group-${width}`);
  await page.goto(`${origin}/?view=superagent&project=${project.id}&task=${pending.entry.id}`);
  await page.getByRole('heading',{name:pending.entry.title,exact:true}).waitFor();await composer();
  if(width===390){await expect(page.locator('.product-task-facts')).toBeHidden();await page.getByRole('button',{name:'任务资料',exact:true}).click();await expect(page.getByRole('button',{name:'批准这版方案',exact:true})).toBeVisible();await shot('task-plan-mobile-details');await page.getByRole('button',{name:'任务资料',exact:true}).click()}
  await shot(`task-${width}`);
 }
 checks.push('1280px and 390px content, navigation, task details and composer verified');
 assert.deepEqual(errors,[]);await writeFile(`${output}/checks.json`,JSON.stringify({checks,errors},null,2));console.log(JSON.stringify({checks,output},null,2));
}catch(error){await page.screenshot({path:`${output}/failure.png`,fullPage:true});console.error((await page.locator('body').innerText()).slice(-2500));throw error}
finally{await browser.close()}
