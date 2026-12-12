import test from 'node:test'
import assert from 'node:assert/strict'
import { mkdtemp, readFile, writeFile, rm, mkdir } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { execFile } from 'node:child_process'
import { promisify } from 'node:util'
import { lockRuntime } from '../lifecycle.mjs'

const run = promisify(execFile)
test('cold maintenance excludes launch before profile and DSH writes', async () => {
  const dir = await mkdtemp(join(tmpdir(), 'relay-lifecycle-'))
  const config = { stateDir: join(dir, 'state'), dshHome: join(dir, 'dsh'), socketPath: join(dir, 'runtime.sock'), cwd: dir }
  await mkdir(config.stateDir)
  const patch = join(config.stateDir, 'relay.profile.patch.yml')
  await writeFile(patch, 'original profile')
  const configPath = join(dir, 'runtime.json')
  await writeFile(configPath, JSON.stringify(config))
  const release = await lockRuntime(config, true)
  try {
    await assert.rejects(run(process.execPath, ['start.mjs', configPath], { cwd: new URL('../', import.meta.url), timeout: 10_000 }), /already being held/)
    assert.equal(await readFile(patch, 'utf8'), 'original profile')
    await assert.rejects(readFile(join(config.dshHome, '.credentials.yaml')), { code: 'ENOENT' })
    await assert.rejects(lockRuntime({ ...config, stateDir: join(dir, 'other-state') }), /already being held/)
  } finally { await release() }
  // Restores create absent roots while the sibling locks remain held.
  await rm(config.stateDir, { recursive: true })
  const restored = await lockRuntime(config, true)
  try { await mkdir(config.stateDir); await assert.rejects(lockRuntime(config), /already being held/) }
  finally { await restored(); await rm(dir, { recursive: true }) }
})

test('failed multi-root acquisition releases the earlier lease', async () => {
  const dir = await mkdtemp(join(tmpdir(), 'relay-lifecycle-failure-'))
  const busy = { stateDir: join(dir, 'z-state'), dshHome: join(dir, 'home') }
  const release = await lockRuntime(busy)
  const contender = { stateDir: busy.stateDir, dshHome: join(dir, 'a-home') }
  try { await assert.rejects(lockRuntime(contender), /already being held/) }
  finally { await release() }
  const retry = await lockRuntime(contender)
  await retry()
  await rm(dir, { recursive: true })
})
