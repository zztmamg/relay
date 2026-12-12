import { realpath } from 'node:fs/promises';
import { basename, dirname, join, isAbsolute } from 'node:path';
import { lock } from 'proper-lockfile';

// These locks live beside the persistent roots so a cold restore can create
// the roots while still excluding a launcher. Keep stale/update identical to
// the plugin's existing lock. The plugin retains ownership of its Store lock.
async function target(path) {
  if (!isAbsolute(path)) throw new Error('Runtime persistence paths must be absolute');
  try { return await realpath(path); }
  catch (error) {
    if (error.code !== 'ENOENT') throw error;
    return join(await realpath(dirname(path)), basename(path));
  }
}

export async function lockRuntime(config, maintenance = false) {
  const state = await target(config.stateDir);
  const home = await target(config.dshHome);
  const roots = [...new Set([state, home])].sort();
  const releases = [];
  try {
    for (const root of roots) {
      releases.push(await lock(root + '.relay-lifecycle', { realpath: false, stale: 30_000, retries: 0 }));
    }
    // Also refuse a pre-launcher SDK/plugin instance. This is not a substitute
    // for stopping DSH: its other persistence plugins may predate this lock.
    if (maintenance) releases.push(await lock(state, { realpath: false, stale: 30_000, retries: 0 }));
  } catch (error) {
    await Promise.allSettled(releases.reverse().map(release => release()));
    throw error;
  }
  return async () => {
    const results = await Promise.allSettled(releases.reverse().map(release => release()));
    const failed = results.find(result => result.status === 'rejected');
    if (failed) throw failed.reason;
  };
}
