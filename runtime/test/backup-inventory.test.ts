import { test } from 'node:test'
import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import { execFile } from 'node:child_process'
import { promisify } from 'node:util'
import { mkdtemp, mkdir, writeFile, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'

test('offline recovery inventory keeps original records and omits message and effect payloads', async () => {
  const dir = await mkdtemp(join(tmpdir(), 'relay-recovery-inventory-'))
  try {
    await mkdir(join(dir, 'projects/p'), { recursive: true })
    const registry = new DatabaseSync(join(dir, 'registry.sqlite'))
    registry.exec('CREATE TABLE kv(key TEXT PRIMARY KEY, value TEXT NOT NULL)')
    const set = registry.prepare('INSERT INTO kv VALUES(?, ?)')
    set.run('relay:project:p', JSON.stringify({ id: 'p', nodeId: 'remote', directory: '/remote/tasks' }))
    set.run('relay:project-deletion:deleted', JSON.stringify({ actorId: 'owner', at: '2026-11-03T00:00:00Z', closed: true }))
    registry.close()
    const db = new DatabaseSync(join(dir, 'projects/p/orchestrator.sqlite'))
    db.exec('CREATE TABLE ticket(id TEXT PRIMARY KEY, value TEXT NOT NULL); CREATE TABLE kv(key TEXT PRIMARY KEY, value TEXT NOT NULL); CREATE TABLE effect(kind TEXT, key TEXT, value TEXT, seq INTEGER)')
    const privateText = 'PRIVATE_ORIGINAL_BODY'
    db.prepare('INSERT INTO ticket VALUES(?, ?)').run('ticket', JSON.stringify({ id: 'ticket', title: privateText, execution: { directory: '/remote/tasks/ticket' } }))
    db.prepare('INSERT INTO kv VALUES(?, ?)').run('relay:plan:ticket', JSON.stringify({ version: 3, goal: privateText, approval: { actorId: 'owner', at: '2026-11-03T00:00:00Z' } }))
    db.prepare('INSERT INTO kv VALUES(?, ?)').run('relay:github-create:ticket:branch', JSON.stringify({ state: 'unknown', planVersion: 3, head: 'agent/branch', body: privateText }))
    db.prepare('INSERT INTO effect VALUES(?, ?, ?, ?)').run('prompt', 'input-id', JSON.stringify({ text: privateText }), 1)
    db.close()
    const config = join(dir, 'config.json')
    await writeFile(config, JSON.stringify({ stateDir: dir }))
    const { stdout } = await promisify(execFile)(process.execPath, [fileURLToPath(new URL('../backup-inventory.mjs', import.meta.url)), config, '--recovery'])
    assert.ok(!stdout.includes(privateText))
    const report = JSON.parse(stdout)
    assert.equal(report.projects[0].tickets[0].planVersion, 3)
    assert.equal(report.projects[0].tickets[0].ended, null)
    assert.equal(report.projects[0].effects[0].key, 'input-id')
    assert.equal(report.projects[0].githubOperations[0].state, 'unknown')
    assert.equal(report.deletions[0].projectId, 'deleted')
    const verify = new DatabaseSync(join(dir, 'projects/p/orchestrator.sqlite'), { readOnly: true })
    assert.ok(String(verify.prepare('SELECT value FROM effect').get()!.value).includes(privateText))
    assert.ok(String(verify.prepare('SELECT value FROM kv').get()!.value).includes(privateText))
    verify.close()
  } finally { await rm(dir, { recursive: true, force: true }) }
})
