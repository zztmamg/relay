import { readFile, writeFile, mkdir, lstat } from 'node:fs/promises';
import { resolve, isAbsolute, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { HarnessClient } from '@deepseek-ai/dsh-sdk-client';
import { request } from 'node:http';
import { lockRuntime } from './lifecycle.mjs';

// Deployment-owned configuration. Providers/credentials stay in the selected
// DSH home and explicit profile patches; browser requests never supply them.
const configPath = process.argv[2] || process.env.RELAY_DSH_CONFIG;
if (!configPath) throw new Error('Usage: node runtime/start.mjs /absolute/runtime-config.json');
const config = JSON.parse(await readFile(resolve(configPath), 'utf8'));
if (!!config.provider !== !!config.model) throw new Error('provider and model must be configured together');
for (const name of ['stateDir', 'socketPath', 'dshHome', 'cwd']) {
  if (typeof config[name] !== 'string' || !isAbsolute(config[name])) throw new Error(`${name} must be an absolute path`);
}
const root = fileURLToPath(new URL('.', import.meta.url));
// Lock before generated profiles, DSH credentials/session stores, or plugins
// can write. The lease spans SDK shutdown and its final persistence flush.
await mkdir(resolve(config.stateDir, '..'), { recursive: true, mode: 0o700 });
await mkdir(resolve(config.dshHome, '..'), { recursive: true, mode: 0o700 });
const release = await lockRuntime(config);
try {
  try {
    await lstat(config.stateDir + '.restore-pending.json');
    throw new Error('Restored runtime requires deletion, credential and external-operation reconciliation before startup');
  } catch (error) { if (error.code !== 'ENOENT') throw error; }
  await mkdir(config.stateDir, { recursive: true, mode: 0o700 });
  const patch = join(config.stateDir, 'relay.profile.patch.yml');
  await writeFile(patch, JSON.stringify([
    ...(config.provider ? [{ id: 'agent-default-model', config: { provider: config.provider, model: config.model } }] : []),
    { insert: [{ id: 'relay-runtime', name: join(root, 'lib/plugin.js'),
      config: { stateDir: config.stateDir, socketPath: config.socketPath, nodes: config.nodes || [],
        ...(config.platformSocket ? { platformSocket: config.platformSocket } : {}) } }] },
  ]), { mode: 0o600 });
  const client = new HarnessClient({ profile: 'sdk', dshHome: config.dshHome, processCwd: config.cwd,
    patches: [join(root, 'profile.patch.yml'), join(root, 'node_modules/@deepseek-ai/dsh-web-app/presets/standard.patch.yml'),
      join(root, 'lib/presets.patch.yml'), ...(config.patches || []), patch], initializeTimeoutMs: 60_000, disposeEofGraceMs: 30_000, disposeGraceMs: 10_000 });
  let stop;
  const stopped = new Promise(resolve => { stop = resolve; });
  process.once('SIGTERM', stop);
  process.once('SIGINT', stop);
  try {
    // The SDK transport requires a bootstrap selection before platform routes
    // are available. Product Sessions use their persisted/role/default selection;
    // no SDK prompt is submitted on this transport-only session.
    await client.initialize({ cwd: config.cwd, provider: 'deepseek-official', model: 'deepseek-flash' });
    await new Promise((resolve, reject) => {
      const req = request({ socketPath: config.socketPath, method: 'POST', path: '/v1/bootstrap', signal: AbortSignal.timeout(60_000) }, response => {
        let detail = '';
        response.setEncoding('utf8').on('data', chunk => { if (detail.length < 4000) detail += chunk; });
        response.on('end', () => {
          if (response.statusCode === 200) { resolve(); return; }
          let message = '';
          try { message = JSON.parse(detail).message || ''; } catch {}
          reject(new Error(`Relay platform bootstrap failed (${response.statusCode})${message ? ': ' + message : ''}`));
        });
      });
      req.on('error', reject); req.end();
    });
    console.log(`Relay DSH bridge ready: ${config.socketPath}`);
    await stopped;
  } finally { await client.close(); }
} finally { await release(); }
