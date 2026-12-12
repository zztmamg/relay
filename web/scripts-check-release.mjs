import assert from 'node:assert/strict';
import { origin, token } from './test/verification-config.mjs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { mkdtemp, mkdir, writeFile } from 'node:fs/promises';
import { chromium } from '@playwright/test';
import { browserOptions } from './test/browser-options.mjs';

const output = process.env.RELAY_RELEASE_EVIDENCE || await mkdtemp(join(tmpdir(), 'relay-release-'));
await mkdir(output,{recursive:true,mode:0o700});
const browser=await chromium.launch({...browserOptions,
  ...(process.env.RELAY_RELEASE_PROXY ? {proxy:{server:process.env.RELAY_RELEASE_PROXY}} : {})});
const context=await browser.newContext({viewport:{width:1440,height:980}});
const checks=[],errors=[];
try {
  const login=await context.request.post(origin+'/api/login',{headers:{origin},data:{token}});
  assert.equal(login.status(),200,'public HTTPS login');
  const page=await context.newPage();
  page.on('pageerror',error=>errors.push(error.message));
  page.setDefaultTimeout(30_000);
  const get=async path=>{const response=await context.request.get(origin+path);assert.equal(response.status(),200,path);return response.json()};
  const stable=async name=>{
    await page.locator('.product-composer textarea').waitFor();
    // Let the existing responsive sidebar transition finish before measuring
    // or saving evidence; an in-transition screenshot is not the final layout.
    await page.waitForTimeout(350);
    assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth+1),'horizontal overflow');
    const rect=await page.locator('.product-composer').boundingBox();
    assert.ok(rect&&rect.y+rect.height<=page.viewportSize().height+1,'composer outside viewport');
    await page.screenshot({path:`${output}/${name}.png`,fullPage:true});
    checks.push(name);
  };
  await page.goto(origin);
  await page.getByRole('region',{name:'个人空间',exact:true}).waitFor();
  await page.getByRole('button',{name:'个人空间更多操作',exact:true}).waitFor();
  await page.locator('.product-timeline .product-message').first().waitFor();
  await page.locator('.product-timeline .product-message[data-own]').first().waitFor();
  checks.push('original personal conversation visible in the adopted workspace');
  assert.equal(Math.round((await page.locator('.workspace-navigation').boundingBox()).width),56);
  assert.equal(Math.round((await page.locator('.product-rail').boundingBox()).width),244);
  await stable('personal-desktop');
  await page.setViewportSize({width:390,height:844});
  await stable('personal-mobile');
  const mobileRail=await page.locator('.workspace-navigation').boundingBox();
  assert.ok(mobileRail.x+mobileRail.width<=1,'mobile rail must not occupy the conversation');
  await page.getByRole('button',{name:'打开导航与设置'}).click();
  await page.getByRole('button',{name:'项目管理',exact:true}).waitFor();
  await page.getByRole('button',{name:'关闭导航',exact:true}).click();
  const projects=(await get('/api/projects')).projects;
  let taskCount=0;
  for(const project of projects){
    const tasks=(await get(`/api/projects/${project.id}/tasks`)).tasks;
    await page.setViewportSize({width:1440,height:980});
    await page.goto(`${origin}/?view=superagent&project=${project.id}`);
    await page.getByRole('button',{name:'看板视图'}).waitFor();
    if(tasks.length)await page.locator('.project-issue-row').first().waitFor();
    assert.equal(await page.locator('.project-issue-row').count(),tasks.length);
    await page.screenshot({path:`${output}/project-${project.id}-list.png`,fullPage:true});
    await page.getByRole('button',{name:'看板视图'}).click();
    assert.equal(await page.locator('.project-issue-row').count(),tasks.length);
    await page.screenshot({path:`${output}/project-${project.id}-board.png`,fullPage:true});
    for(const task of tasks){
      await page.setViewportSize({width:1440,height:980});
      await page.goto(`${origin}/?view=superagent&project=${project.id}&task=${task.entry.id}`);
      await page.getByRole('heading',{name:task.entry.title,exact:true}).waitFor();
      // The task metadata resolves before its separately paginated Session.
      // Capture the original answers after that stream arrives, not its loader.
      await page.locator('.product-timeline .product-ai').first().waitFor();
      await stable(`task-discussion-${taskCount}`);
      const facts=await page.locator('.product-task-facts').boundingBox();
      const discussion=await page.locator('.product-conversation').boundingBox();
      assert.ok(facts.x>discussion.x&&Math.round(facts.width)===300,'task properties in right column');
      await page.getByRole('button',{name:'过程与工具',exact:true}).click();
      await page.getByText('原会话的公开过程与工具结果',{exact:true}).waitFor();
      await page.locator('.sa-action').first().waitFor();
      await page.screenshot({path:`${output}/task-${taskCount}.png`,fullPage:true});
      await page.getByRole('button',{name:'执行团队',exact:true}).click();
      await page.getByRole('dialog',{name:'执行团队成员'}).waitFor();
      await page.screenshot({path:`${output}/task-${taskCount}-team.png`,fullPage:true});
      await page.keyboard.press('Escape');
      await page.reload();
      await page.getByRole('heading',{name:task.entry.title,exact:true}).waitFor();
      taskCount++;
    }
  }
  checks.push(`${taskCount} existing task routes, public history and reloads`);
  const project=projects[0];
  assert.ok(project);
  await page.goto(`${origin}/?view=superagent&project=${project.id}&section=group`);
  await page.getByRole('button',{name:'项目群',exact:true}).waitFor();
  await stable('group-desktop');
  await page.setViewportSize({width:390,height:844});
  await stable('group-mobile');
  await page.setViewportSize({width:1440,height:980});
  await page.goto(`${origin}/?view=superagent&project=${project.id}&section=sessions`);
  await page.getByRole('button',{name:'会话',exact:true}).waitFor();
  assert.ok((await get(`/api/projects/${project.id}/sessions`)).runtime.sessions);
  checks.push('project session directory');
  await get('/api/inbox');
  checks.push('inbox and automatic follow projection');
  assert.deepEqual(errors,[]);
  await writeFile(`${output}/checks.json`,JSON.stringify({origin,checks,pageErrors:errors,at:new Date().toISOString()},null,2),{mode:0o600});
  console.log(JSON.stringify({origin,checks,pageErrors:errors,evidence:output}));
} finally {await browser.close()}
