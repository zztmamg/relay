import test from 'node:test'
import assert from 'node:assert/strict'
import { mkdtemp, writeFile, rm } from 'node:fs/promises'
import { join } from 'node:path'
import { Context } from '@deepseek-ai/cordis'
import { LocalFileSystem } from '@deepseek-ai/dsh-fs-local'
import type { Nodes } from '../src/nodes.ts'
import { nodeFileTools } from '../src/node-files.ts'

test('node references read the selected filesystem without uploading or using the current node', async () => {
  const root = await mkdtemp('/tmp/relay-node-read-'),
    ctx = new Context()
  const fs = ctx.plugin(LocalFileSystem, { cwd: root })
  await fs.await()
  const input = join(root, 'source.txt')
  await writeFile(input, 'node-owned source')
  let selected = '',
    disposed = 0
  ctx.provide('agentPresets')
  ctx.set('agentPresets', {
    acquireScope: async (preset: string) => {
      selected = preset
      return {
        key: undefined,
        [Symbol.asyncDispose]: async () => {
          disposed++
        },
      }
    },
    serviceFor: (_scope: unknown, name: string) =>
      name === 'fs' ? ctx.fs : undefined,
  })
  const nodes = {
    configs: [{ id: 'remote-id', ssh: { host: 'root@shared-node' } }],
    preset: (id: string, role: string) => `relay-${role}-${id}`,
  } as Nodes
  const definitions = nodeFileTools(
    ctx,
    nodes,
    async (id) => id === 'remote-id',
  )
  const reader = definitions.find((tool) => tool.name === 'relay_node_read')!
  try {
    const result = (await reader.execute(
      reader.schema.parse({
        nodeId: 'shared-node',
        path: input,
        offset: 0,
        limit: 6,
      }),
      AbortSignal.timeout(10000),
    )) as any
    assert.equal(result.text, 'node-o')
    assert.equal(result.nodeId, 'remote-id')
    assert.equal(selected, 'relay-standard-remote-id')
    assert.equal(disposed, 1)
    await assert.rejects(
      reader.execute(
        reader.schema.parse({ nodeId: 'local', path: input }),
        AbortSignal.timeout(10000),
      ),
      /未向当前项目共享/,
    )
    assert.equal(disposed, 1, 'denied reads do not touch another filesystem')
  } finally {
    await fs.dispose()
    await rm(root, { recursive: true, force: true })
  }
})
