import assert from 'node:assert/strict';
import { readFile, writeFile } from 'node:fs/promises';
import { execFile } from 'node:child_process';
import { promisify } from 'node:util';
import { setTimeout as delay } from 'node:timers/promises';
import { join } from 'node:path';

// Explicitly isolated deployment fixture; never load real model or IM config.
const [mode, root, address] = process.argv.slice(2);
assert.match(root, /^\/opt\/relay\/dsh-validation-20261102\/managed-[0-9]+$/);
assert.match(address, /^http:\/\/127\.0\.0\.1:[0-9]+$/);
const proofPath = join(root, 'test-proof.json');
const tracePath = join(root, 'requests.jsonl');
async function api(method, path, value, owner = false) {
  const response = await fetch(address + path, { method, headers: { authorization: `Bearer fixture-${owner ? 'owner' : 'member'}`, 'content-type': 'application/json' },
    ...(value === undefined ? {} : { body: JSON.stringify(value) }), signal: AbortSignal.timeout(15_000) });
  const body = await response.json();
  assert.ok(response.ok, `${method} ${path}: ${response.status} ${JSON.stringify(body)}`);
  return body;
}
async function until(read, label) {
  const deadline = Date.now() + 60_000;
  while (Date.now() < deadline) { if (await read()) return; await delay(150); }
  throw new Error(`Timed out: ${label}`);
}
const trace = async () => (await readFile(tracePath, 'utf8')).trim().split('\n').filter(Boolean).length;
async function complete(projectId, source) {
  const prefix = '/api/superagent/projects/' + projectId;
  let task;
  const readTask = async () => { task = (await api('GET', prefix + '/tasks')).tasks[0]; return task; };
  await until(async () => (await readTask())?.plan, 'initial plan');
  assert.ok(!task.plan.approval);
  await api('POST', prefix + '/tasks/' + task.id + '/approval', { version: task.plan.version, decision: 'approve' });
  await until(async () => (await readTask())?.ended?.outcome === 'completed', 'verified delivery');
  assert.ok(JSON.stringify(task.completion).includes('call-code-execute'));
  assert.ok((await readFile(join(source, 'sum.mjs'), 'utf8')).includes('a-b'));
  await delay(2000);
  await writeFile(proofPath, JSON.stringify({ projectId, taskId: task.id, sessionId: task.sessionId, planVersion: task.plan.version, completion: task.completion, traceCount: await trace() }), { mode: 0o600 });
  console.log('Managed Go -> DSH -> real Git worktree/test -> completed Ticket verified:', projectId, task.id);
}
if (mode === 'create') {
  await api('POST', '/api/commands', { type: 'settings.update', payload: { local_project_root: join(root, 'projects') } }, true);
  const project = await api('POST', '/api/commands', { type: 'project.initialize', payload: { request_id: 'managed-project', name: 'Managed service validation', workspace_only: false, node_id: 'local' } }, true);
  const state = await api('GET', '/api/state');
  const record = state.projects.find(value => value.id === project.id);
  assert.ok(record && record.path.startsWith(root + '/projects/'));
  assert.equal(state.orchestration.new_tasks, 'dsh');
  assert.equal((state.tasks ?? []).length + (state.agents ?? []).length, 0);
  await writeFile(join(record.path, 'sum.mjs'), 'export const sum = (a,b) => a-b;\n');
  await writeFile(join(record.path, 'sum.test.mjs'), "import test from 'node:test'; import assert from 'node:assert/strict'; import {sum} from './sum.mjs'; test('sum',()=>assert.equal(sum(2,3),5));\n");
  const exec = promisify(execFile);
  await exec('git', ['-C', record.path, 'add', 'sum.mjs', 'sum.test.mjs']);
  await exec('git', ['-C', record.path, '-c', 'user.name=Relay fixture', '-c', 'user.email=fixture@localhost', 'commit', '-qm', 'Managed fixture source']);
  const prefix = '/api/superagent/projects/' + project.id;
  await api('PUT', prefix, { routerModel: { provider: 'relay-test', model: 'router-test' }, workerModel: { provider: 'relay-test', model: 'worker-test' } }, true);
  await api('POST', prefix + '/drafts', { id: 'managed-draft', expectedVersion: 0, title: 'Fix the fixture sum', goal: `CODE_TASK ${record.path}`, acceptance: 'Actual test passes', delivery: 'Verified worktree', constraints: 'Only the isolated test project' });
  assert.deepEqual((await api('GET', prefix + '/tasks')).tasks, []);
  await api('POST', prefix + '/drafts/managed-draft/start', { version: 1 });
  await complete(project.id, record.path);
} else if (mode === 'resume') {
  const state = await api('GET', '/api/state');
  const project = state.projects.find(value => value.path.startsWith(root + '/projects/'));
  assert.ok(project);
  const prefix = '/api/superagent/projects/' + project.id;
  const tasks = (await api('GET', prefix + '/tasks')).tasks;
  assert.equal(tasks.length, 1);
  assert.ok(!tasks[0].ended && !tasks[0].plan);
  await api('POST', prefix + '/inputs', { id: 'managed-toolchain-fixed', threadId: tasks[0].threadId, ticketId: tasks[0].id,
    text: `CODE_TASK ${project.path} — the isolated Git toolchain is now available; continue the same requested task and propose its plan.`, explicit: true });
  await complete(project.id, project.path);
} else if (mode === 'verify') {
  const proof = JSON.parse(await readFile(proofPath, 'utf8'));
  const prefix = '/api/superagent/projects/' + proof.projectId;
  const tasks = (await api('GET', prefix + '/tasks')).tasks;
  assert.equal(tasks.length, 1);
  const task = tasks[0];
  assert.equal(task.id, proof.taskId);
  assert.equal(task.plan.version, proof.planVersion);
  assert.equal(task.ended.outcome, 'completed');
  assert.deepEqual(task.completion, proof.completion);
  const transcript = await api('GET', prefix + '/sessions/' + proof.sessionId);
  assert.ok(JSON.stringify(transcript).includes('call-code-execute'));
  const files = await api('GET', prefix + '/tasks/' + task.id + '/files?path=worktree/sum.mjs');
  assert.ok(JSON.stringify(files).includes('a + b'));
  const state = await api('GET', '/api/state');
  assert.equal((state.tasks ?? []).length + (state.agents ?? []).length, 0);
  await delay(1000);
  assert.equal(await trace(), proof.traceCount, 'restart/read replayed a model request');
  console.log('Managed restart retained Ticket, approval, evidence and worktree without replay:', task.id);
} else throw new Error('Expected create, resume or verify');
