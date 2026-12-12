import test from 'node:test'
import assert from 'node:assert/strict'
import { PassThrough } from 'node:stream'
import type { Context } from '@deepseek-ai/cordis'
import type { Agent } from '@deepseek-ai/dsh-agent'
import { SshRpcPeer } from '@deepseek-ai/dsh-ssh/protocol'
import { z } from 'zod'
import { Nodes, type NodeConfig } from '../src/nodes.ts'

const node: NodeConfig = { id: 'remote', skillDirectories: [], mcp: [], ssh: {
  host: 'root@remote', workspace: '/workspace', helper: '/helper', helperHash: '0'.repeat(64),
  launch: { kind: 'executable' },
} }
const deferred = () => {
  let resolve!: () => void
  const promise = new Promise<void>(done => { resolve = done })
  return { promise, resolve }
}

// Exercise the fixed protocol's actual per-class capacity over framed streams.
// Holding a response makes both race orderings deterministic without timers.
for (const held of ['heartbeat', 'fs.lstat']) test(`stop confirmation coexists with pending ${held}`, { timeout: 5000 }, async () => {
  const upstream = new PassThrough(), downstream = new PassThrough()
  const entered = deferred(), release = deferred()
  const client = new SshRpcPeer(downstream, upstream, 65536, 128)
  const server = new SshRpcPeer(upstream, downstream, 65536, 128, async (method, params) => {
    assert.ok(method === 'heartbeat' || method === 'fs.lstat')
    if (method === 'fs.lstat') assert.deepEqual(params, { path: '/workspace' })
    if (method === held) { entered.resolve(); await release.promise }
    return null
  })
  const agent = {} as Agent
  const ctx = { agentPresets: { serviceFor: (owner: Agent, service: string) => {
    assert.equal(owner, agent); assert.equal(service, 'ssh'); return client
  } } } as unknown as Context
  const nodes = new Nodes(ctx, [node])
  const heartbeat = () => client.request('heartbeat', {}, z.null())
  const confirm = () => nodes.confirmStopConnection(agent, node.id)
  try {
    const pending = held === 'heartbeat' ? heartbeat() : confirm()
    pending.catch(() => {})
    await entered.promise
    if (held === 'heartbeat') {
      // Show that the old confirmation really would exhaust the management slot.
      await assert.rejects(heartbeat(), /pending request limit reached/)
      await confirm()
    } else await heartbeat()
    release.resolve()
    await pending
    await confirm()
    await heartbeat()
  } finally { release.resolve(); client.close(); server.close() }
})

test('stop confirmation cannot replace a failed original connection', async () => {
  const client = new SshRpcPeer(new PassThrough(), new PassThrough(), 65536, 128)
  const failure = new Error('SSH connection lost; remote cleanup unknown')
  client.close(failure)
  let lookups = 0
  const nodes = new Nodes({ agentPresets: { serviceFor: () => { lookups++; return client } } } as unknown as Context, [node])
  await assert.rejects(nodes.confirmStopConnection({} as Agent, node.id), error => error === failure)
  assert.equal(lookups, 1)
  await assert.rejects(nodes.confirmStopConnection(undefined, node.id), /原节点执行连接不可用/)
  await nodes.confirmStopConnection(undefined, 'local')
})
