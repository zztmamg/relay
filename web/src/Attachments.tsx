import { useEffect, useState } from 'react'
import { Paperclip, X } from 'lucide-react'
import { request } from './api'
import { Button } from './ui/Button'
export type Attachment = {
  id: string
  name: string
  bytes: number
  type: string
}
export async function uploadFiles(
  files: FileList | File[],
  onAdd: (files: Attachment[]) => void,
  onError: (message: string) => void,
  remaining = 10,
) {
  try {
    if (files.length > remaining)
      throw new Error(`最多添加 10 个附件，还可添加 ${remaining} 个。`)
    const result: Attachment[] = []
    for (const file of Array.from(files)) {
      if (file.size > 20 * 1024 * 1024) throw new Error('单个附件最大 20 MB')
      const data = await new Promise<string>((resolve, reject) => {
        const reader = new FileReader()
        reader.onload = () => resolve(String(reader.result).split(',')[1])
        reader.onerror = reject
        reader.readAsDataURL(file)
      })
      result.push(
        await request<Attachment>('/api/media', {
          method: 'POST',
          body: JSON.stringify({ name: file.name, mediaType: file.type, data }),
        }),
      )
    }
    onAdd(result)
  } catch (error) {
    onError(error instanceof Error ? error.message : '附件上传失败')
  }
}
export function Attachments({ ids }: { ids: string[] }) {
  return (
    <div className="message-attachments">
      {ids.map((id) => (
        <AttachmentView key={id} id={id} />
      ))}
    </div>
  )
}
function AttachmentView({ id }: { id: string }) {
  const [value, setValue] = useState<{
      name: string
      type: string
      url: string
    }>(),
    [error, setError] = useState('')
  useEffect(() => {
    const controller = new AbortController()
    request<Attachment>(`/api/media/${encodeURIComponent(id)}`, {
      signal: controller.signal,
    })
      .then((v) =>
        setValue({ ...v, url: `/api/media/${encodeURIComponent(id)}/content` }),
      )
      .catch(() => {
        if (!controller.signal.aborted) setError('附件暂不可读取')
      })
    return () => controller.abort()
  }, [id])
  return value ? (
    <a href={value.url} download={value.name}>
      {value.type === 'image' ? (
        <img
          src={value.url}
          alt={value.name}
          style={{ maxWidth: '100%', maxHeight: 260, borderRadius: 8 }}
        />
      ) : (
        <Paperclip size={14} />
      )}{' '}
      {value.name}
    </a>
  ) : (
    <span>{error || '读取附件…'}</span>
  )
}
export function PendingAttachments({
  items,
  onRemove,
}: {
  items: Attachment[]
  onRemove: (id: string) => void
}) {
  return (
    <div className="message-attachments">
      {items.map((item) => (
        <span key={item.id}>
          {item.name}
          <Button
            variant="icon"
            aria-label={`移除 ${item.name}`}
            onClick={() => onRemove(item.id)}
          >
            <X size={12} />
          </Button>
        </span>
      ))}
    </div>
  )
}

export function SessionImages({
  sessionId,
  content,
}: {
  sessionId: string
  content?: {
    type: string
    attachment?: { attachmentId: string; name?: string }
  }[]
}) {
  return (
    <div className="message-attachments">
      {content
        ?.filter((block) => block.type === 'image' && block.attachment)
        .map((block, index) => (
          <a
            key={index}
            href={`/api/sessions/${encodeURIComponent(sessionId)}/attachments/${encodeURIComponent(block.attachment!.attachmentId)}`}
            target="_blank"
            rel="noreferrer"
          >
            <img
              src={`/api/sessions/${encodeURIComponent(sessionId)}/attachments/${encodeURIComponent(block.attachment!.attachmentId)}`}
              alt={block.attachment?.name || '助手提供的图片'}
              style={{ maxWidth: '100%', maxHeight: 360 }}
            />
          </a>
        ))}
    </div>
  )
}
