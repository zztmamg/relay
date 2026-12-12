import test from 'node:test'
import assert from 'node:assert/strict'
import { createServer } from 'node:net'
import { mkdtemp, readFile, writeFile, symlink, lstat } from 'node:fs/promises'
import { join } from 'node:path'
import { prepareSocket } from '../src/socket.ts'

test('startup preserves live Unix sockets and non-socket paths', async t => {
  const directory = await mkdtemp('/tmp/relay-socket-')
  const path = join(directory, 'live.sock')
  const server = createServer(socket => socket.end())
  await new Promise<void>(resolve => server.listen(path, resolve))
  t.after(() => new Promise<void>(resolve => server.close(() => resolve())))
  await assert.rejects(prepareSocket(path), /live listener/)
  assert.ok((await lstat(path)).isSocket())
  const regular = join(directory, 'keep.txt'), link = join(directory, 'link.sock')
  await writeFile(regular, 'preserve')
  await symlink(regular, link)
  await assert.rejects(prepareSocket(regular), /non-owned Unix socket/)
  await assert.rejects(prepareSocket(link), /non-owned Unix socket/)
  assert.equal(await readFile(regular, 'utf8'), 'preserve')
})
