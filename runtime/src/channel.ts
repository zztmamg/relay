import type { OutboundMessage } from '../vendor/superagent/src/core/index.ts'
import type { Store } from '../vendor/superagent/src/app/store.ts'
import { Later } from '../vendor/superagent/src/app/effects.ts'
import type { Effects } from '../vendor/superagent/src/app/effects.ts'
import type { Outbox } from '../vendor/superagent/src/app/outbox.ts'
import { record } from '../vendor/superagent/src/kv.ts'
import type { Platform } from './platform.ts'

export type RelayDelivery = (message: OutboundMessage) => Promise<void>
type DeliveredMessage = OutboundMessage & { deliveredAt?: string }

// The old receipt-only adapter never scheduled these messages. Retire them
// through upstream withdrawal, retaining their exact content for audit. Replaying
// old acknowledgements/questions now would misrepresent the current task.
export function retireLegacyReceipts(store: Store, effects: Effects, outbox: Outbox): void {
  const marker = record<boolean>('relay:receipt-only-adapter-retired-v1')
  if (store.get(marker)) return
  store.atomic(() => {
    for (const receipt of store.receipts.waiting()) {
      if (effects.pending('reply', receipt.id)) continue
      store.set(record(`relay:legacy-unsent-receipt:${receipt.id}`), { receipt, reason: 'receipt_only_adapter_retired', at: new Date().toISOString() })
      outbox.withdraw(receipt.id)
    }
    store.set(marker, true)
  })
}

// This is a Source transport adapter. The upstream Outbox remains the owner of
// scheduling, ordering, retries and withdrawal; Go never generates task replies.
export class RelayChannel {
  constructor(private readonly store: Store, private readonly projectId: string, private readonly platform?: Platform, private readonly toWss?: RelayDelivery) {}
  async send(message: OutboundMessage): Promise<'sent' | 'gone'> {
    // Old channels lacked entry/inputId. Only an unambiguous persisted source
    // may recover their transport; never infer it from current project members.
    if (!message.channel.address.entry) {
      const triggers = this.store.read.threadTriggers(`relay:${message.channel.thread}`, 1000)
        .filter(trigger => trigger.channel?.address.actorId === message.channel.address.actorId)
      const entries = new Set(triggers.map(trigger => trigger.meta.channel))
      if (entries.size !== 1 || typeof triggers[0]?.meta.channel !== 'string') throw new Later('Original source metadata is unavailable')
      message = { ...message, channel: { ...message.channel, address: { ...message.channel.address, entry: triggers[0].meta.channel } } }
    }
    const presentation=this.store.get(record<{purpose:string;summary?:string}>(`relay:reply-purpose:${message.id}`))
    const entry = message.channel.address.entry
    if (!['web', 'im', 'wss'].includes(entry!)) throw new Later('Original source is unavailable')
    if (entry === 'im') {
      if (!this.platform) throw new Later('IM transport is unavailable')
      const result = await this.platform.request<{ status: 'sent' | 'gone' | 'waiting' }>(`/v1/source-reply/${encodeURIComponent(this.projectId)}`, undefined, { ...message, ...presentation })
      if (result.status === 'waiting') throw new Later('Original IM source is not ready')
      if (result.status === 'gone') return 'gone'
      if (result.status !== 'sent') throw new Error('IM transport did not confirm delivery')
    }
    if (entry === 'wss') {
      if (!this.toWss) throw new Later('Private WSS transport is unavailable')
      await this.toWss({ ...message, ...presentation })
    }
    // For Web the persisted source message is its delivery destination. For
    // WSS it is also the project-side read projection, not another model turn.
    const name = record<DeliveredMessage>(`relay:channel-message:${message.id}`)
    this.store.set(name, { ...message, deliveredAt: this.store.get(name)?.deliveredAt ?? new Date().toISOString() })
    return 'sent'
  }
  messages(ticketId?: string): OutboundMessage[] {
    return this.store.keys('relay:channel-message:').flatMap(name => this.store.get(record<DeliveredMessage>(name)) ?? [])
      .filter(message => !ticketId || message.ticketId === ticketId)
      .sort((a, b) => (a.deliveredAt ?? '').localeCompare(b.deliveredAt ?? ''))
  }
}
