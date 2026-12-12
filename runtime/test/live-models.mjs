// Explicit opt-in supplier check with a synthetic, isolated task. Not part of npm test.
import assert from 'node:assert/strict';
import { request } from 'node:http';
import { mkdtemp, writeFile, readFile } from 'node:fs/promises';
import { join } from 'node:path';
import { tmpdir } from 'node:os';
import { fileURLToPath } from 'node:url';
import { spawn } from 'node:child_process';
import { once } from 'node:events';

const platformSocket = process.env.RELAY_LIVE_PLATFORM_SOCKET;
if (!platformSocket) throw new Error('RELAY_LIVE_PLATFORM_SOCKET is required');
function route(name) {
  const value = process.env[name]?.trim() || '';
  const slash = value.indexOf('/');
  if (slash <= 0 || slash === value.length - 1) throw new Error(`${name} must be provider/model`);
  return { provider: value.slice(0, slash), model: value.slice(slash + 1) };
}
const routerModel = route('RELAY_LIVE_ROUTER');
const workerModel = route('RELAY_LIVE_WORKER');
const root = fileURLToPath(new URL('../', import.meta.url));
const directory = await mkdtemp(join(tmpdir(), 'relay-live-'));
const socketPath = join(directory, 'runtime.sock');
const configPath = join(directory, 'runtime.json');
await writeFile(join(directory, 'source.txt'), 'Synthetic validation source. Values: 17, 25. Expected sum: 42. Reference: source.txt.\n');
await writeFile(configPath, JSON.stringify({ stateDir: join(directory, 'state'), socketPath, platformSocket,
  dshHome: join(directory, 'dsh'), cwd: directory, ...routerModel }));
function call(method, path, body) {
  return new Promise((resolve, reject) => {
    const req = request({ socketPath, method, path, signal: AbortSignal.timeout(60_000),
      headers: { 'X-Relay-Actor': 'live-owner', 'X-Relay-Role': 'owner', 'content-type': 'application/json' } }, response => {
      let data = '';
      response.setEncoding('utf8').on('data', chunk => { data += chunk; }).on('end', () => {
        if (response.statusCode >= 400) { reject(new Error(`Runtime API ${path}: ${response.statusCode}`)); return; }
        try { resolve(JSON.parse(data)); } catch (error) { reject(error); }
      });
    });
    req.on('error', reject); req.end(body ? JSON.stringify(body) : undefined);
  });
}
async function until(read, check, timeout = 300_000) {
  for (const end = Date.now() + timeout; Date.now() < end;) {
    const value = await read();
    if (check(value)) return value;
    await new Promise(resolve => setTimeout(resolve, 1000));
  }
  throw new Error('Live validation timed out');
}
const { NODE_TEST_CONTEXT: _nodeTest, ...env } = process.env;
const child = spawn(process.execPath, [join(root, 'start.mjs'), configPath], { cwd: directory, env, stdio: ['ignore', 'pipe', 'pipe'] });
const exited = once(child, 'exit');
let startup = '';
child.stdout.on('data', value => { startup += value; });
child.stderr.on('data', value => { startup += value; });
console.log(JSON.stringify({ directory, routerModel, workerModel }));
try {
  await until(async () => {
    if (child.exitCode !== null) {
      await writeFile(join(directory, 'startup.log'), startup, { mode: 0o600 });
      throw new Error(`Runtime launcher exited before ready; diagnostics: ${join(directory, 'startup.log')}`);
    }
    return startup;
  }, value => value.includes('Relay DSH bridge ready:'), 90_000);
  const catalog = await call('GET', '/v1/models');
  for (const model of [routerModel, workerModel]) assert.ok(catalog.catalog.groups.some(group => group.id === model.provider && group.models.some(item => item.id === model.model)), `Missing configured route ${model.provider}/${model.model}`);
  await call('PUT', '/v1/projects/live', { id: 'live', name: 'Synthetic supplier validation', directory, nodeId: 'local',
    ownerId: 'live-owner', members: [], routerModel, workerModel });
  await call('POST', '/v1/projects/live/inputs', { id: 'live-request', threadId: 'live-thread', explicit: true,
    text: `这是明确的新任务：读取 ${join(directory, 'source.txt')}，提交方案。获批后计算两个数的和，将中文结果和来源写入你自己的任务工作目录下 result.md，再通过实际读取或命令核验文件。验收只有一项：该 result.md 包含正确的和 42 及 source.txt 来源。无需联网、安装依赖或提问；方案批准前只读。` });
  const task = (await until(() => call('GET', '/v1/projects/live/tasks'), value => value.tasks.some(task => task.plan))).tasks.find(task => task.plan);
  console.log(JSON.stringify({ stage: 'plan', ticketId: task.id, sessionId: task.sessionId, plan: task.plan }));
  await call('POST', `/v1/projects/live/tasks/${task.id}/approval`, { version: task.plan.version, decision: 'approve', actorId: 'live-owner', approvalId: 'live-test-approval' });
  const done = (await until(() => call('GET', '/v1/projects/live/tasks'), value => value.tasks.some(item => item.id === task.id && item.ended))).tasks.find(item => item.id === task.id);
  const transcript = await call('GET', `/v1/projects/live/sessions/${task.sessionId}?limit=200`);
  await writeFile(join(directory, 'public-worker-events.json'), JSON.stringify(transcript, null, 2));
  assert.equal(done.ended.outcome, 'completed');
  const artifact = await readFile(join(done.execution.directory, 'result.md'), 'utf8');
  assert.ok(artifact.includes('42') && artifact.includes('source.txt'));
  const summary = { stage: 'completed', routerModel, workerModel, ticketId: done.id, completion: done.completion, artifact,
    model: transcript.model,
    toolErrors: transcript.events.filter(event => event.type === 'tool/result' && event.data.isError).map(event => event.data),
    usage: transcript.events.filter(event => event.data.usage).map(event => ({ seq: event.seq, usage: event.data.usage })) };
  await writeFile(join(directory, 'result.json'), JSON.stringify(summary, null, 2));
  console.log(JSON.stringify(summary));
} finally {
  child.kill('SIGTERM');
  await exited;
}
