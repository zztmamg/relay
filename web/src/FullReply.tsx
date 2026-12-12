import { useEffect, useState } from 'react'
import { request } from './api'
import { MarkdownMessage } from './Conversation'
export function FullReply({
  text,
  truncated,
  endpoint,
  sequence,
}: {
  text: string
  truncated?: boolean
  endpoint: string
  sequence: number
}) {
  const [full, setFull] = useState(''),
    [error, setError] = useState('')
  useEffect(() => {
    setFull('')
    setError('')
    if (!truncated) return
    const controller = new AbortController()
    void (async () => {
      try {
        let offset: number | null = 0,
          raw = ''
        while (offset !== null) {
          const page: { text: string; next_offset: number | null } =
            await request<{ text: string; next_offset: number | null }>(
              `${endpoint}/events/${sequence}?offset=${offset}&limit=20000`,
              { signal: controller.signal },
            )
          if (page.next_offset !== null && page.next_offset <= offset)
            throw new Error('cursor')
          raw += page.text
          offset = page.next_offset
        }
        const value = JSON.parse(raw)
        setFull(
          value.data.content
            .map((block: { text?: string }) => block.text || '')
            .join('\n'),
        )
      } catch {
        if (!controller.signal.aborted) setError('完整回答暂不可读取，请重试。')
      }
    })()
    return () => controller.abort()
  }, [truncated, endpoint, sequence])
  return (
    <>
      <MarkdownMessage text={full || text} />
      {error && <span role="status">{error}</span>}
    </>
  )
}
