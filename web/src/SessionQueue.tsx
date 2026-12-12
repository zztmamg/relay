import { useMemo, useState } from 'react'
import { Button } from './ui/Button'
import { request } from './api'
import { SettingsDialog } from './Connections'

export type RawInboxItem = {
  id: string
  content: { type: string; text?: string }[]
}

export type PendingInput = {
  item: RawInboxItem
  kind: 'next-step' | 'next-turn'
  requestId: string
  text: string
  channel?: string
}

function parseInboxPayload(item: RawInboxItem) {
  try {
    return JSON.parse(item.content.map((b) => b.text || '').join('')) as {
      kind?: string
      request_id?: string
      text?: string
      channel?: string
    }
  } catch {
    return {}
  }
}

export function resolvePendingInputs(inbox?: Record<string, RawInboxItem[]>) {
  if (!inbox) {
    return {
      known: false,
      items: [] as PendingInput[],
      byRequestId: new Map<string, PendingInput>(),
    }
  }
  const items: PendingInput[] = []
  const byRequestId = new Map<string, PendingInput>()
  for (const [kind, rows] of Object.entries(inbox)) {
    if (kind !== 'next-step' && kind !== 'next-turn') continue
    for (const item of rows || []) {
      const parsed = parseInboxPayload(item)
      if (parsed.kind !== 'human_input' || typeof parsed.request_id !== 'string')
        continue
      const entry: PendingInput = {
        item,
        kind,
        requestId: parsed.request_id,
        text: typeof parsed.text === 'string' ? parsed.text : '',
        channel: typeof parsed.channel === 'string' ? parsed.channel : undefined,
      }
      items.push(entry)
      byRequestId.set(entry.requestId, entry)
    }
  }
  return { known: true, items, byRequestId }
}

export function usePendingInputs(
  inbox?: Record<string, RawInboxItem[]>,
  messageIds?: Set<string>,
) {
  return useMemo(() => {
    const resolved = resolvePendingInputs(inbox)
    const orphanItems = messageIds
      ? resolved.items.filter((entry) => !messageIds.has(entry.requestId))
      : resolved.items
    return { ...resolved, orphanItems }
  }, [inbox, messageIds])
}

export async function performQueueAction(
  endpoint: string,
  item: RawInboxItem,
  action: 'remove' | 'steer' | 'edit',
  text?: string,
) {
  await request(endpoint, {
    method: 'POST',
    body: JSON.stringify({
      itemId: item.id,
      action,
      ...(text !== undefined ? { text } : {}),
    }),
  })
}

export function EditPendingDialog({
  entry,
  busy,
  onClose,
  onSave,
}: {
  entry: PendingInput
  busy: boolean
  onClose: () => void
  onSave: (text: string) => Promise<void>
}) {
  const [text, setText] = useState(entry.text)
  return (
    <SettingsDialog title="编辑待处理消息" onClose={onClose} busy={busy}>
      <div className="modal-form">
        <textarea
          aria-label="编辑消息内容"
          value={text}
          onChange={(e) => setText(e.target.value)}
          rows={5}
        />
        <footer className="product-inline-actions">
          <Button
            type="button"
            variant="secondary"
            disabled={busy}
            onClick={onClose}
          >
            取消
          </Button>
          <Button
            type="button"
            variant="primary"
            disabled={busy || !text.trim()}
            onClick={() => void onSave(text)}
          >
            保存
          </Button>
        </footer>
      </div>
    </SettingsDialog>
  )
}
