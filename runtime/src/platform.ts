import { request } from 'node:http'
import { isAbsolute } from 'node:path'
import { RelayError } from './contracts.ts'

// Host-only product calls. No credential, actor or socket is supplied by a tool.
export class Platform {
  constructor(readonly socket: string) {
    if (!isAbsolute(socket)) throw new Error('Platform socket must be absolute')
  }
  request<T>(path: string, signal?: AbortSignal, body?: unknown): Promise<T> {
    return new Promise((resolve, reject) => {
      const req = request({ socketPath: this.socket, method: body === undefined ? 'GET' : 'POST', path,
        headers: body === undefined ? {} : { 'content-type': 'application/json' },
        signal: signal ? AbortSignal.any([signal, AbortSignal.timeout(30_000)]) : AbortSignal.timeout(30_000) }, response => {
        const chunks: Buffer[] = []
        let size = 0
        response.on('error', reject).on('data', chunk => {
          size += chunk.length
          if (size > (path.startsWith('/v1/deployments/') ? 8_388_608 : 1_048_576)) req.destroy(new Error('Platform response exceeds limit'))
          else chunks.push(Buffer.from(chunk))
        }).on('end', () => {
          try {
            const value = JSON.parse(Buffer.concat(chunks).toString('utf8'))
            if ((response.statusCode ?? 500) >= 400) { reject(new RelayError(response.statusCode ?? 503, 'platform_rejected', typeof value.error === 'string' ? value.error : '平台请求失败。')); return }
            resolve(value)
          }
          catch { reject(new Error('Invalid platform response')) }
        })
      })
      req.on('error', reject)
      req.end(body === undefined ? undefined : JSON.stringify(body))
    })
  }
}
