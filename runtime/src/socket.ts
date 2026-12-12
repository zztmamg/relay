import { lstat, unlink } from 'node:fs/promises'
import { createConnection } from 'node:net'

// Called while holding the runtime's existing exclusive state lock. Never
// remove a live listener, symlink, regular file or socket owned by another UID.
export async function prepareSocket(path: string) {
  const previous = await lstat(path).catch(error => { if (error.code === 'ENOENT') return; throw error })
  if (!previous) return
  if (!previous.isSocket() || previous.uid !== process.getuid?.()) throw new Error('Refusing to replace a non-owned Unix socket')
  const live = await new Promise<boolean>((resolve, reject) => {
    const socket = createConnection(path)
    socket.once('connect', () => { socket.destroy(); resolve(true) })
    socket.once('error', error => {
      if (['ECONNREFUSED', 'ENOENT'].includes((error as NodeJS.ErrnoException).code ?? '')) resolve(false)
      else reject(error)
    })
    socket.setTimeout(2000, () => socket.destroy(new Error('Existing socket did not answer; leave it intact')))
  })
  if (live) throw new Error('Configured Unix socket already has a live listener')
  const current = await lstat(path).catch(error => { if (error.code === 'ENOENT') return; throw error })
  if (!current) return
  if (!current.isSocket() || current.ino !== previous.ino || current.dev !== previous.dev) throw new Error('Unix socket changed during startup')
  await unlink(path)
}
