import { readFile } from 'node:fs/promises';
import { lockRuntime } from './lifecycle.mjs';

// Private stdio lease used by the offline backup tool. EOF releases it; a
// failed/compromised lock exits nonzero and aborts the caller's operation.
const config = JSON.parse(await readFile(process.argv[2], 'utf8'));
let release;
try { release = await lockRuntime(config, true); }
catch (error) {
  if (error.code !== 'ELOCKED') throw error;
  process.stderr.write('Relay runtime is active or already held for maintenance.\n');
  process.exit(1);
}
try {
  process.stdout.write('relay-maintenance-ready\n');
  await new Promise(resolve => {
    process.stdin.resume();
    process.stdin.once('end', resolve);
    process.once('SIGTERM', resolve);
    process.once('SIGINT', resolve);
  });
} finally { await release(); }
