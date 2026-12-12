// Read-only validation fixture, run on the configuration host over SSH.
// Never mounts production IM, writes configuration, or logs credential values.
import { createServer } from 'node:http';
import { readFile, chmod } from 'node:fs/promises';
import { isAbsolute } from 'node:path';

const [configPath, socketPath] = process.argv.slice(2);
if (!isAbsolute(configPath || '') || !isAbsolute(socketPath || '')) throw new Error('Absolute config and validation socket paths required');
const modelFields = ['id', 'name', 'contextWindow', 'maxTokens', 'input', 'reasoning', 'thinkingLevelMap', 'api', 'baseUrl', 'compat'];
const allowedHeaders = new Set(['user-agent', 'anthropic-version', 'openai-beta']);
const server = createServer(async (req, res) => {
  res.setHeader('content-type', 'application/json');
  res.setHeader('cache-control', 'no-store');
  try {
    const { providers } = JSON.parse(await readFile(configPath, 'utf8'));
    const url = new URL(req.url, 'http://fixture.local');
    if (req.method === 'POST' && url.pathname === '/v1/runtime-resources') {
      for await (const _ of req) {} // local refresh receipt only; no business mutation
      res.end('{"received":true}'); return;
    }
    if (req.method !== 'GET') { res.writeHead(405); res.end('{}'); return; }
    if (url.pathname === '/v1/access') {
      res.end(JSON.stringify({ actors: [{ id: 'live-owner', role: 'owner' }], projects: ['live'] }));
    } else if (url.pathname === '/v1/model-credential') {
      const provider = providers[url.searchParams.get('provider')];
      if (!provider || typeof provider.apiKey !== 'string' || provider.apiKey.startsWith('!')) throw new Error('Unsupported credential');
      res.end(JSON.stringify({ value: process.env[provider.apiKey] ?? provider.apiKey }));
    } else if (url.pathname === '/v1/models') {
      res.end(JSON.stringify({ providers: Object.entries(providers).map(([id, p]) => ({
        id, name: p.name, base_url: p.baseUrl, api: p.api, key_configured: !!p.apiKey, compat: p.compat,
        has_headers: Object.keys(p.headers || {}).some(name => !allowedHeaders.has(name.toLowerCase())),
        headers: Object.fromEntries(Object.entries(p.headers || {}).filter(([name]) => allowedHeaders.has(name.toLowerCase()))),
        models: (p.models || []).map(model => Object.fromEntries(modelFields.filter(name => name in model).map(name => [name, model[name]]))),
      })) }));
    } else { res.writeHead(404); res.end('{}'); }
  } catch { res.writeHead(503); res.end('{"error":"validation_platform_unavailable"}'); }
});
server.listen(socketPath, async () => { await chmod(socketPath, 0o600); console.log('Validation platform ready'); });
for (const signal of ['SIGINT', 'SIGTERM']) process.once(signal, () => server.close());

