import { readFile } from 'node:fs/promises';
import { request } from 'node:http';
import { setTimeout as delay } from 'node:timers/promises';

// systemd's ExecStartPost waits for product bootstrap, not just a live PID.
// This is a bounded startup probe; it does not supervise or resume work.
const config = JSON.parse(await readFile(process.argv[2], 'utf8'));
if (typeof config.socketPath !== 'string' || !config.socketPath.startsWith('/')) throw new Error('Absolute runtime socketPath required');
const deadline = Date.now() + 90_000;
async function ready() {
  return new Promise(resolve => {
    const req = request({ socketPath: config.socketPath, path: '/v1/health', signal: AbortSignal.timeout(2000) }, response => {
      let body = '';
      response.setEncoding('utf8');
      response.on('data', chunk => { if (body.length < 4096) body += chunk; });
      response.on('error', () => resolve(false));
      response.on('end', () => {
        try { resolve(response.statusCode === 200 && JSON.parse(body).ready === true); }
        catch { resolve(false); }
      });
    });
    req.on('error', () => resolve(false));
    req.end();
  });
}
while (!await ready()) {
  if (Date.now() >= deadline) throw new Error('Relay DSH product bootstrap did not become ready');
  await delay(250);
}
