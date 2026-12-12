import assert from 'node:assert/strict';
import { createServer } from 'vite';
import { chromium } from '@playwright/test';
import { fileURLToPath } from 'node:url';
import { browserOptions } from './test/browser-options.mjs';

const server = await createServer({ root: fileURLToPath(new URL('.', import.meta.url)), server: { host: '127.0.0.1', port: 0 } });
await server.listen();
const browser = await chromium.launch(browserOptions);
const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
let failure = true;
const sent = [];
const state = { actor: { id: 'owner', role: 'owner', name: '所有者' }, revision: 1, projects: [], tasks: [], agents: [], approvals: [], events: [], messages: [], settings: {}, health: {}, capabilities: {} };
try {
  await page.route('**/api/**', async route => {
    const path = new URL(route.request().url()).pathname;
    if (path === '/api/state') { await route.fulfill({ json: state }); return; }
    if (path === '/api/events') { await route.fulfill({ status: 200, contentType: 'text/event-stream', body: ': fixture\n\n' }); return; }
    if (path === '/api/connections') { await route.fulfill({ json: { nodes: [{ id: 'node-one', name: '资料节点', ssh_host: 'fixture' }] } }); return; }
    if (path === '/api/commands') {
      const command = route.request().postDataJSON(); sent.push(command);
      if (failure) { await route.fulfill({ status: 409, json: { error: '节点目录尚未就绪，请核对配置的项目根目录。'.repeat(30) } }); return; }
      state.projects = [{ id: 'created', name: command.payload.name, node_id: command.payload.node_id, workspace_only: true, path: '/node/project-created', branch: '' }];
      state.revision++;
      await route.fulfill({ json: { ok: true, id: 'created' } }); return;
    }
    if (path.endsWith('/tasks')) { await route.fulfill({ json: {tasks:[]} }); return; }
    if (path === '/api/superagent/models') { await route.fulfill({ json: {catalog:{groups:[],failures:[]},unavailable:[]} }); return; }
    await route.fulfill({ json: {project:{routerModel:null,workerModel:null}} });
  });
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/?view=projects`);
  await page.getByRole('button', { name: '接入项目', exact: true }).first().click();
  const dialog = page.getByRole('dialog', { name: '接入项目' });
  await dialog.getByRole('textbox', { name: '项目名称' }).fill('资料研究');
  assert.ok(await dialog.getByRole('button', { name: '接入项目', exact: true }).isDisabled());
  const before = await dialog.locator('.modal-foot').boundingBox();
  await dialog.getByRole('combobox', { name: '项目类型' }).click();
  await page.getByRole('option', { name: '无仓库项目', exact: true }).click();
  assert.deepEqual(await dialog.locator('.modal-foot').boundingBox(), before, 'type hints preserve controls');
  assert.ok(!await dialog.getByRole('button', { name: '接入项目', exact: true }).isDisabled());
  await dialog.getByRole('combobox', { name: '执行主机' }).click();
  await page.getByRole('option', { name: '资料节点 · fixture' }).click();
  await dialog.getByRole('button', { name: '接入项目', exact: true }).click();
  await page.getByText(/节点目录尚未就绪，请核对配置的项目根目录。/).waitFor();
  assert.deepEqual(await dialog.locator('.modal-foot').boundingBox(), before, 'long errors preserve controls');
  assert.equal(sent[0].type, 'project.initialize');
  assert.equal(sent[0].payload.workspace_only, true);
  assert.equal(sent[0].payload.existing_path, '');
  assert.equal(sent[0].payload.node_id, 'node-one');
  await page.setViewportSize({ width: 390, height: 844 });
  if (!await page.getByRole('button', { name: '收起操作结果' }).count()) await page.getByRole('button', { name: '查看操作结果' }).click();
  await page.getByRole('button', { name: '收起操作结果' }).click();
  const visibleForm = await dialog.getByRole('textbox', { name: '项目名称' }).evaluate(element => {
    const rect = element.getBoundingClientRect();
    return document.elementFromPoint(rect.x + rect.width / 2, rect.y + rect.height / 2) === element;
  });
  assert.ok(visibleForm, 'navigation and feedback must not cover the project form');
  assert.ok(await dialog.getByRole('button', { name: '接入项目', exact: true }).evaluate(element => {
    const rect = element.getBoundingClientRect();
    return element.contains(document.elementFromPoint(rect.right - 5, rect.top + 5));
  }), 'collapsed feedback must not cover the submit control');
  await page.screenshot({ path: '/tmp/relay-project-directory-mobile.png', fullPage: true });
  failure = false;
  await dialog.getByRole('button', { name: '接入项目', exact: true }).click();
  await page.getByRole('region', { name: '对话与任务' }).waitFor();
  assert.equal(sent[1].payload.request_id, sent[0].payload.request_id, 'unchanged retry reuses initialization receipt');
  await page.getByRole('button', { name: '打开导航与设置' }).click();
  await page.getByRole('button', { name: '项目管理', exact: true }).click();
  await page.getByRole('heading', { name: '资料研究', exact: true }).waitFor();
  await page.getByText('资料目录', { exact: true }).waitFor();
  assert.equal(await page.getByText('main', { exact: true }).count(), 0, 'directory project has no fabricated branch');
  console.log('Project UI: explicit repository/directory choice, stable feedback, unchanged retry and directory result passed');
} catch (error) { await page.screenshot({path:'/tmp/relay-project-failure.png',fullPage:true}); throw error; }
finally { await browser.close(); await server.close(); }
