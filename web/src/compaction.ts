export type CompactionEvent = {
  seq: number
  time: number
  type: string
  data: {
    status?: string
    error?: string
    compactionId?: string
    shadowedItemCount?: number
    shadowedTokenCount?: number
  }
}

export type CompactionReceipt = {
  id: string
  seq: number
  time: number
  status: 'completed' | 'failed'
  error?: string
}

/** Completed/failed compaction results, kept where they happened in the timeline. */
export function compactionReceipts(events: CompactionEvent[]): CompactionReceipt[] {
  const receipts = new Map<string, CompactionReceipt>()
  for (const event of events) {
    if (event.type !== 'compaction/end') continue
    const failed = event.data.status === 'failed' || !!event.data.error
    const id = event.data.compactionId || `seq-${event.seq}`
    receipts.set(id, {
      id,
      seq: event.seq,
      time: event.time,
      status: failed ? 'failed' : 'completed',
      ...(failed && event.data.error ? { error: String(event.data.error) } : {}),
    })
  }
  return [...receipts.values()].sort((a, b) => a.seq - b.seq)
}

export type ActiveCompaction = {
  status: 'started' | 'summarizing'
  seq: number
  shadowedItemCount?: number
  shadowedTokenCount?: number
}

/** Only an open lifecycle is current; ended/pruned compactions are history. */
export function activeCompaction(events: CompactionEvent[]): ActiveCompaction | undefined {
  for (let index = events.length - 1; index >= 0; index--) {
    const event = events[index]
    if (event.type === 'compaction/prune') continue
    if (event.type === 'compaction/end') return undefined
    if (event.type === 'compaction/summary')
      return {
        status: 'summarizing',
        seq: event.seq,
        shadowedItemCount: event.data.shadowedItemCount,
        shadowedTokenCount: event.data.shadowedTokenCount,
      }
    if (event.type === 'compaction/start') return { status: 'started', seq: event.seq }
    // Unrelated events (jobs, tools, retries, messages) may be appended while a
    // compaction is open, so they do not close it. Restore and turn boundaries
    // do: an unmatched start before them belongs to a lifecycle that already
    // ended (for example, the process was interrupted mid-compaction).
    if (
      event.type === 'session/end-seed' ||
      event.type === 'turn/start' ||
      event.type === 'turn/end'
    )
      return undefined
  }
  return undefined
}
