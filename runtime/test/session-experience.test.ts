import test from 'node:test'
import assert from 'node:assert/strict'
import { mkdtemp, writeFile } from 'node:fs/promises'
import { join } from 'node:path'
import { request } from 'node:http'
import { fileURLToPath } from 'node:url'
import { build } from 'esbuild'
import { HarnessClient } from '@deepseek-ai/dsh-sdk-client'
import { setTimeout as delay } from 'node:timers/promises'

test(
  'live DSH text arrives before completion; files, queue, fork and private access use the original session',
  { timeout: 90000 },
  async () => {
    const root = fileURLToPath(new URL('../', import.meta.url)),
      dir = await mkdtemp('/tmp/relay-experience-'),
      socket = join(dir, 's.sock')
    const fixture = join(root, 'lib', `experience-${process.pid}.js`)
    await build({
      entryPoints: [join(root, 'test/experience-fixture.ts')],
      outfile: fixture,
      bundle: true,
      packages: 'external',
      platform: 'node',
      format: 'esm',
    })
    const patch = join(dir, 'patch.json')
    await writeFile(
      patch,
      JSON.stringify([
        {
          id: 'agent-default-model',
          config: { provider: 'experience', model: 'quick' },
        },
        {
          insert: [
            { id: 'experience', name: fixture },
            {
              id: 'relay-runtime',
              name: join(root, 'lib/plugin.js'),
              config: { stateDir: join(dir, 'state'), socketPath: socket },
            },
          ],
        },
      ]),
    )
    const client = new HarnessClient({
      profile: 'sdk',
      dshHome: join(dir, 'home'),
      processCwd: dir,
      patches: [
        join(root, 'profile.patch.yml'),
        join(
          root,
          'node_modules/@deepseek-ai/dsh-web-app/presets/standard.patch.yml',
        ),
        join(root, 'lib/presets.patch.yml'),
        patch,
      ],
    })
    const api = (
      method: string,
      path: string,
      body?: unknown,
      actor = 'owner',
    ): Promise<any> =>
      new Promise((resolve, reject) => {
        const req = request(
          {
            socketPath: socket,
            path: '/v1' + path,
            method,
            signal: AbortSignal.timeout(20000),
            headers: {
              'x-relay-actor': actor,
              'x-relay-role': actor === 'owner' ? 'owner' : 'member',
              'content-type': 'application/json',
            },
          },
          (res) => {
            let text = ''
            res
              .on('data', (s) => (text += s))
              .on('end', () => {
                try {
                  resolve({ status: res.statusCode, body: JSON.parse(text) })
                } catch (e) {
                  reject(e)
                }
              })
          },
        )
        req.on('error', reject)
        req.end(body ? JSON.stringify(body) : undefined)
      })
    let stream: ReturnType<typeof request> | undefined
    try {
      await client.initialize({
        cwd: dir,
        provider: 'experience',
        model: 'quick',
      })
      for (let i = 0; i < 50; i++) {
        try {
          await api('GET', '/health')
          break
        } catch {
          await delay(100)
        }
      }
      assert.equal(
        (
          await api('PUT', '/conversations/chat', {
            id: 'chat',
            sessionId: 'relay-chat-stream',
            kind: 'chat',
            owner: { id: 'owner', role: 'owner' },
            nodeId: 'local',
            cwd: dir,
            version: 1,
          })
        ).status,
        200,
      )
      await api('POST', '/conversations/chat/model', {
        provider: 'experience',
        model: 'quick',
      })
      const frames: any[] = []
      await new Promise<void>((resolve, reject) => {
        stream = request(
          {
            socketPath: socket,
            path: '/v1/sessions/relay-chat-stream/follow',
            headers: { 'x-relay-actor': 'owner', 'x-relay-role': 'owner' },
          },
          (res) => {
            assert.equal(res.statusCode, 200)
            let buffer = ''
            res.on('data', (chunk) => {
              buffer += chunk
              let end
              while ((end = buffer.indexOf('\n\n')) >= 0) {
                const row = buffer.slice(0, end)
                buffer = buffer.slice(end + 2)
                const data = row
                  .split('\n')
                  .find((line) => line.startsWith('data: '))
                if (data) frames.push(JSON.parse(data.slice(6)))
              }
              if (frames.some((f) => f.type === 'snapshot')) resolve()
            })
          },
        )
        stream.on('error', reject)
        stream.end()
      })
      assert.equal(
        (
          await api('POST', '/conversations/chat/inputs', {
            id: 'first',
            text: 'Explain',
            source: 'web',
          })
        ).status,
        202,
      )
      for (
        let i = 0;
        i < 100 &&
        !frames.some(
          (f) => f.type === 'stream' && JSON.stringify(f).includes('正在分析'),
        );
        i++
      )
        await delay(30)
      assert.ok(
        frames.some(
          (f) => f.type === 'stream' && JSON.stringify(f).includes('正在分析'),
        ),
        'partial text before final message',
      )
      assert.ok(
        !frames.some(
          (f) =>
            f.type === 'events' &&
            f.events.some((e: any) => e.type === 'assistant/message'),
        ),
        'first partial precedes committed answer',
      )
      await api('POST', '/conversations/chat/inputs', {
        id: 'second',
        text: 'Queued follow-up',
        source: 'web',
        mode: 'queue',
      })
      let edited = await api('POST', '/conversations/chat/queue', {
        itemId: 'dsh-superagent:second',
        action: 'edit',
        text: 'Edited follow-up',
      })
      if (edited.status === 409) {
        assert.equal(edited.body.error, 'delivery_pending', JSON.stringify(edited))
        for (let i = 0; i < 40; i++) {
          const view = await api('GET', '/conversations/chat')
          if (
            view.body.projections?.inbox?.['next-turn']?.some(
              (item: any) => item.id === 'dsh-superagent:second',
            )
          )
            break
          await delay(25)
        }
        edited = await api('POST', '/conversations/chat/queue', {
          itemId: 'dsh-superagent:second',
          action: 'edit',
          text: 'Edited follow-up',
        })
      }
      assert.equal(edited.status, 200, JSON.stringify(edited))
      const queuedView = await api('GET', '/conversations/chat')
      assert.ok(
        queuedView.body.projections?.inbox?.['next-turn']?.some(
          (item: any) =>
            item.id === 'dsh-superagent:second' &&
            JSON.stringify(item).includes('Edited follow-up'),
        ),
        'inspect exposes queued human_input in projections.inbox',
      )
      const removed = await api('POST', '/conversations/chat/queue', {
        itemId: 'dsh-superagent:second',
        action: 'remove',
      })
      assert.equal(removed.status, 200, JSON.stringify(removed))
      const alreadyConsumed = await api('POST', '/conversations/chat/queue', {
        itemId: 'dsh-superagent:second',
        action: 'remove',
      })
      assert.equal(alreadyConsumed.status, 409, JSON.stringify(alreadyConsumed))
      assert.equal(alreadyConsumed.body.error, 'already_consumed')
      assert.match(alreadyConsumed.body.message, /已经读到/)
      const receipts = await api('GET', '/conversations/chat/inputs?id=second')
      assert.equal(receipts.status, 200, JSON.stringify(receipts))
      assert.equal(receipts.body.receipts[0].state, 'withdrawn')
      await delay(1100)
      assert.ok(
        frames.some(
          (f) =>
            f.type === 'events' &&
            f.events.some((e: any) => e.type === 'assistant/message'),
        ),
      )
      stream?.destroy()
      const upload = await api('POST', '/media', {
        name: 'note.txt',
        mediaType: 'text/plain',
        data: Buffer.from('example').toString('base64'),
      })
      assert.equal(upload.status, 200, JSON.stringify(upload))
      assert.equal(
        (await api('GET', '/media/' + upload.body.id, undefined, 'member'))
          .status,
        404,
      )
      assert.equal(
        (await api('GET', '/media/' + upload.body.id)).body.name,
        'note.txt',
      )
      const binary = await new Promise<{ status: number; body: Buffer }>(
        (resolve, reject) => {
          const req = request(
            {
              socketPath: socket,
              path: '/v1/media/' + upload.body.id + '/content',
              headers: { 'x-relay-actor': 'owner', 'x-relay-role': 'owner' },
            },
            (res) => {
              const chunks: Buffer[] = []
              res
                .on('data', (chunk) => chunks.push(chunk))
                .on('end', () =>
                  resolve({
                    status: res.statusCode!,
                    body: Buffer.concat(chunks),
                  }),
                )
            },
          )
          req.on('error', reject)
          req.end()
        },
      )
      assert.equal(binary.body.toString(), 'example')
      const waitAnswer = async (text: string) => {
        let result: any
        for (let i = 0; i < 100; i++) {
          result = (await api('GET', '/conversations/chat?limit=200')).body
          if (!result.running && JSON.stringify(result.events).includes(text))
            return result
          await delay(100)
        }
        throw new Error(JSON.stringify(result))
      }
      await api('POST', '/conversations/chat/inputs', {
        id: 'read-file',
        text: 'READ_ATTACHMENT',
        source: 'web',
        attachments: [upload.body.id],
      })
      const fileRead = await waitAnswer('ATTACHMENT_READ_DONE')
      assert.ok(
        fileRead.events.some(
          (e: any) =>
            e.type === 'tool/result' && JSON.stringify(e).includes('example'),
        ),
      )
      const png =
        'iVBORw0KGgoAAAANSUhEUgAAAAIAAAACCAIAAAD91JpzAAAAD0lEQVR4nGNgaPgPQhAKACX2Bf2gcp/LAAAAAElFTkSuQmCC'
      const picture = await api('POST', '/media', {
        name: 'screenshot.png',
        mediaType: 'image/png',
        data: png,
      })
      assert.equal(picture.status, 200, JSON.stringify(picture))
      await api('POST', '/conversations/chat/inputs', {
        id: 'image-input',
        text: 'IMAGE_INPUT',
        source: 'web',
        attachments: [picture.body.id],
      })
      await waitAnswer('IMAGE_RECEIVED')
      await api('POST', '/conversations/chat/model', {
        provider: 'experience',
        model: 'deep',
      })
      const fork = await api('POST', '/conversations/chat/fork', {
        id: 'branch',
      })
      assert.equal(fork.status, 200, JSON.stringify(fork))
      assert.notEqual(fork.body.sessionId, 'relay-chat-stream')
      assert.equal(
        (await api('GET', '/conversations/branch')).body.model.next.model,
        'deep',
      )
      assert.equal(
        (
          await api('POST', '/conversations/chat/fork', {
            id: 'branch',
            atSeq: 1,
          })
        ).status,
        409,
      )
      assert.equal(
        (await api('GET', '/conversations/branch', undefined, 'member')).status,
        404,
      )
      for (let i = 0; i < 25; i++) {
        await api('POST', '/conversations/chat/inputs', {
          id: `fast-${i}`,
          text: `FAST_${i}`,
          source: 'web',
        })
        await waitAnswer(`FAST_${i}`)
      }
      const last = (
        await api('GET', '/conversations/chat?limit=200')
      ).body.events
        .filter((e: any) => e.type === 'assistant/message')
        .at(-1)
      const recovered: any[] = []
      await new Promise<void>((resolve, reject) => {
        stream = request(
          {
            socketPath: socket,
            path: '/v1/sessions/relay-chat-stream/follow?after=-1',
            signal: AbortSignal.timeout(10000),
            headers: { 'x-relay-actor': 'owner', 'x-relay-role': 'owner' },
          },
          (res) => {
            let buffer = ''
            res.on('data', (chunk) => {
              buffer += chunk
              let end
              while ((end = buffer.indexOf('\n\n')) >= 0) {
                const row = buffer.slice(0, end)
                buffer = buffer.slice(end + 2)
                const data = row
                  .split('\n')
                  .find((line) => line.startsWith('data: '))
                if (data) {
                  const frame = JSON.parse(data.slice(6))
                  recovered.push(...(frame.events ?? []))
                  if (frame.type === 'snapshot') resolve()
                }
              }
            })
          },
        )
        stream.on('error', reject)
        stream.end()
      })
      assert.ok(
        JSON.stringify(recovered).includes('正在分析。'),
        'reconnect recovers events before the latest 40-message window',
      )
      assert.ok(
        recovered.some((e) => e.seq === last.seq),
        'reconnect contains durable completed answer',
      )
      stream?.destroy()
    } finally {
      stream?.destroy()
      await client.close()
    }
  },
)
