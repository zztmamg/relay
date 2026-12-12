// Production release checks. Credentials remain in process memory; complete
// task/history snapshots stay in the operator's private release directory.
import assert from 'node:assert/strict';
import { readFile, writeFile, mkdir, open } from 'node:fs/promises';
import { join, isAbsolute } from 'node:path';
import { spawnSync } from 'node:child_process';

const [mode, release] = process.argv.slice(2);
assert.ok(['before', 'after', 'backup-db'].includes(mode) && release && isAbsolute(release));
const env = await readFile('/opt/relay/control/data/mvp/config/service.env', 'utf8');
const variables = Object.fromEntries(env.split('\n').filter(line => /^[A-Z_]+=/.test(line)).map(line => {
  const at = line.indexOf('=');
  let value = line.slice(at + 1);
  if ((value.startsWith('"') && value.endsWith('"')) || (value.startsWith("'") && value.endsWith("'"))) value = value.slice(1, -1);
  return [line.slice(0, at), value];
}));
await mkdir(release, { recursive: true, mode: 0o700 });
if (mode === 'backup-db') {
  const dsn = new URL(variables.RELAY_DB_DSN);
  const output = await open(join(release, 'database-before.dump'), 'wx', 0o600);
  try {
    const result = spawnSync('docker', ['exec', '-i', '-e', 'PGUSER', '-e', 'PGPASSWORD', '-e', 'PGDATABASE', 'relay-postgres', 'pg_dump', '-Fc'], {
      env: { ...process.env, PGUSER: decodeURIComponent(dsn.username), PGPASSWORD: decodeURIComponent(dsn.password), PGDATABASE: decodeURIComponent(dsn.pathname.slice(1)) },
      stdio: ['ignore', output.fd, 'pipe'], timeout: 120_000,
    });
    assert.equal(result.status, 0, 'PostgreSQL backup failed; services must not switch');
    assert.ok((await output.stat()).size > 0, 'Empty database backup');
    console.log('PostgreSQL cold backup completed.');
  } finally { await output.close(); }
  process.exit(0);
}
async function api(path) {
  const response = await fetch('http://127.0.0.1:7700' + path, {
    headers: { authorization: `Bearer ${variables.RELAY_OWNER_TOKEN}` }, signal: AbortSignal.timeout(30_000),
  });
  assert.equal(response.status, 200, `GET ${path}: HTTP ${response.status}`);
  return response.json();
}
async function history(path) {
  const events = [];
  let after = -1;
  for (;;) {
    const page = await api(`${path}?after=${after}&limit=200`);
    events.push(...page.events);
    if (!page.hasMore) return { sessionId: page.sessionId, events };
    assert.ok(page.nextAfter > after, 'History cursor did not advance');
    after = page.nextAfter;
  }
}
function preserved(expected, actual, label) {
  if (expected === null || typeof expected !== 'object') { assert.deepEqual(actual, expected, label); return; }
  if (Array.isArray(expected)) {
    assert.ok(Array.isArray(actual), label);
    assert.equal(actual.length, expected.length, `${label} length`);
    expected.forEach((value, index) => preserved(value, actual[index], `${label}[${index}]`));
    return;
  }
  assert.ok(actual && typeof actual === 'object', label);
  for (const [key, value] of Object.entries(expected)) preserved(value, actual[key], `${label}.${key}`);
}
const state = await api('/api/state');
const health = await api('/api/superagent/health');
assert.equal(health.ready, true);
assert.equal(health.runtime, 'dsh');
assert.equal((state.tasks ?? []).length, 0);
assert.equal((state.agents ?? []).length, 0);
const projects = [];
for (const project of state.projects) {
  const tasks = (await api(`/api/superagent/projects/${project.id}/tasks`)).tasks;
  assert.ok(tasks.every(task => task.ended), 'Wait for active tasks before deployment');
  const histories = [];
  for (const task of tasks) histories.push({ taskId: task.id, ...await history(`/api/superagent/projects/${project.id}/sessions/${task.sessionId}`) });
  projects.push({ project, tasks, histories });
}
const personal = await history('/api/superagent/wss');
const snapshot = { revision: state.revision, projects, personal };
if (mode === 'before') await writeFile(join(release, 'before.json'), JSON.stringify(snapshot), { mode: 0o600, flag: 'wx' });
else {
  const before = JSON.parse(await readFile(join(release, 'before.json'), 'utf8'));
  preserved(before.projects, projects, 'projects/tasks/history');
  preserved(before.personal, personal, 'personal/history');
  const workspaces = (await api('/api/workspaces')).workspaces;
  assert.ok(workspaces.length > 0);
  const assistant = await api(`/api/workspaces/${workspaces[0].id}/assistant`);
  assert.equal(assistant.sessionId, personal.sessionId, 'Default workspace must adopt the original personal Session');
  const adopted = await history(`/api/conversations/${assistant.id}/session`);
  preserved(personal, adopted, 'adopted personal history');
  for (const project of projects) {
    const projected = await api(`/api/projects/${project.project.id}/tasks`);
    assert.equal(projected.tasks.length, project.tasks.length, 'Product task projection lost a Ticket');
    await api(`/api/projects/${project.project.id}/sessions`);
  }
  await api('/api/inbox');
  await writeFile(join(release, 'after.json'), JSON.stringify(snapshot), { mode: 0o600 });
}
console.log(JSON.stringify({ mode, revision: state.revision, projects: projects.length, tasks: projects.reduce((sum, p) => sum + p.tasks.length, 0),
  taskEvents: projects.reduce((sum, p) => sum + p.histories.reduce((n, h) => n + h.events.length, 0), 0), personalEvents: personal.events.length, ready: health.ready }));
