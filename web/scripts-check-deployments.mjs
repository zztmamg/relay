import assert from 'node:assert/strict';
import { createServer } from 'vite';
import { chromium } from '@playwright/test';
import { fileURLToPath } from 'node:url';

const server = await createServer({ root: fileURLToPath(new URL('.', import.meta.url)), server: { host: '127.0.0.1', port: 0 } });
await server.listen();
const browser = await chromium.launch({ headless: true, channel: 'chrome' });
const page = await browser.newPage();
page.setDefaultTimeout(15_000);
const errors = [], requests = [];
page.on('pageerror', error => errors.push(error.message));
const origin = `http://127.0.0.1:${server.httpServer.address().port}`;
let candidate, fail = false;
const stamp = '2026-11-03T00:00:00Z';
const initial = () => ({ id: 'release', status: 'running', manifest: { id: 'release', resource_id: 'web', node_id: 'remote', plan_version: 1,
  pipeline_version: 'pipeline-1', source_revision: 'snapshot-1', previous_release: 'previous', files: null, created_at: stamp, migration_from: 0, migration_to: 1 } });
const settle = () => page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
const boxes = () => page.evaluate(() => Object.fromEntries(['.sa-deployment-picker', '.sa-deployment-metadata', '.sa-deployment-file-picker', '.sa-deployment-file', '.sa-deployment-controls'].map(selector => {
  const rect = document.querySelector(selector).getBoundingClientRect(); return [selector, { x: rect.x, y: rect.y, width: rect.width, height: rect.height }];
})));
const dismiss = async () => {
  const close = page.getByRole('button', { name: '收起发布反馈' });
  if (await close.isVisible()) { await close.click(); await settle(); }
};
try {
  await page.route('**/api/**', async route => {
    const url = new URL(route.request().url());
    if (url.pathname.endsWith('/files')) {
      await route.fulfill({ json: { path: 'index.html', offset: Number(url.searchParams.get('offset') || 0), size: 8, data: Buffer.from('artifact').toString('base64') } }); return;
    }
    if (route.request().method() === 'POST') {
      requests.push(route.request().postDataJSON());
      if (fail) { await route.fulfill({ status: 409, json: { error: '候选版本变化，请核对实际状态。'.repeat(100) } }); return; }
      candidate = { ...candidate, status: 'approved', approval: { actor_id: 'owner', decision: 'approve', allow_rollback: true, expires_at: '2099-01-01T00:00:00Z' } };
      await route.fulfill({ json: candidate }); return;
    }
    await route.fulfill({ json: { resources: [{ id: 'web', name: '隔离验证服务', node_id: 'remote', environment: 'validation', enabled: true }], deployments: [candidate] } });
  });
  for (const viewport of [{ width: 1280, height: 900 }, { width: 390, height: 844 }]) {
    candidate = initial(); fail = false;
    await page.setViewportSize(viewport);
    await page.goto(`${origin}/test/superagent.html?deployments`);
    await page.getByText('尚无节点执行回执。').waitFor();
    await dismiss();
    assert.equal(errors.length, 0, 'null staging file list renders');
    const before = await boxes();
    candidate = { ...candidate, status: 'awaiting_approval', manifest: { ...candidate.manifest, files: [{ path: 'index.html', size: 8 }], service_plan: { unit: 'validation.service', long: '服务定义'.repeat(500) }, migrations: [{ path: '1.up.sql', version: 1, sql: 'select 1;\n'.repeat(200) }] } };
    await page.getByRole('button', { name: '批准此候选', exact: true }).waitFor();
    await page.waitForFunction(() => ![...document.querySelectorAll('button')].find(button => button.textContent === '批准此候选').disabled);
    assert.deepEqual(await boxes(), before, 'loading candidate details preserves control positions');
    await page.getByText('服务配置与迁移内容', { exact: true }).click();
    const opened = await boxes();
    candidate = { ...candidate, manifest: { ...candidate.manifest, source_revision: 'source-'.repeat(150) }, approval: { actor_id: '很长的审批人名称'.repeat(100), decision: 'approve', allow_rollback: true, expires_at: '2099-01-01T00:00:00Z' }, status: 'unknown', error: '节点连接中断。'.repeat(120),
      operations: [{ id: 'step', operation: 'switch', state: 'unknown', error: '节点结果未知。'.repeat(160) }] };
    await page.getByText(/节点连接中断/).waitFor();
    assert.deepEqual(await boxes(), opened, 'long actor, errors and multiple feedback messages preserve layout');
    await dismiss();
    assert.deepEqual(await boxes(), opened, 'dismissal preserves layout');
    candidate = { ...candidate, error: undefined, operations: [], approval: undefined, status: 'awaiting_approval' };
    await page.waitForFunction(() => ![...document.querySelectorAll('button')].find(button => button.textContent === '批准此候选').disabled);
    await page.getByText('服务配置与迁移内容', { exact: true }).click();
    await page.locator('.sa-deployment-content').evaluate(el => { el.scrollTop = 0; });
    fail = true;
    const stable = await boxes();
    await page.getByRole('button', { name: '批准此候选', exact: true }).click();
    await page.getByText(/候选版本变化，请核对实际状态/).waitFor();
    assert.deepEqual(await boxes(), stable, 'rejected approval preserves layout');
    const panel = await page.getByLabel('发布反馈', { exact: true }).boundingBox();
    const controls = await page.locator('.sa-deployment-controls').boundingBox();
    assert.ok(panel.x >= 0 && panel.x + panel.width <= viewport.width && panel.y >= 0 && panel.y + panel.height <= viewport.height);
    assert.ok(panel.y + panel.height <= controls.y + 1, 'feedback does not cover approval controls');
    await page.screenshot({ path: `/tmp/relay-deployments-${viewport.width}.png`, fullPage: true });
    await dismiss(); fail = false;
    await page.getByRole('button', { name: '批准此候选', exact: true }).click();
    await page.getByText(/具体候选的决定已记录/).waitFor(); await dismiss();
    await page.getByRole('combobox', { name: '选择候选文件' }).click();
    await page.getByRole('option', { name: /index.html/ }).click();
    await page.getByText('artifact', { exact: true }).waitFor();
    const download = page.waitForEvent('download');
    await page.getByRole('button', { name: '下载文件' }).click();
    assert.equal((await download).suggestedFilename(), 'index.html');
    await dismiss();
    await page.getByRole('button', { name: '关闭设置窗口', exact: true }).click();
    await page.getByRole('button', { name: '打开发布' }).waitFor();
  }
  assert.equal(errors.length, 0, errors.join('\n'));
  assert.ok(requests.every(value => value.decision === 'approve' && value.actor_id === undefined));
  console.log('Deployment browser validation passed: null staging, bound decisions, frozen file/download, wide/narrow viewport and stable long/multiple feedback.');
} finally { await browser.close(); await server.close(); }
