import { useSyncExternalStore } from 'react'
import type { Session } from './live-conversation'

export type StreamLink = 'idle' | 'live' | 'retrying' | 'ended'
export type EndedReason = 'unauthorized' | 'forbidden' | 'not_found' | 'error'

export type StreamState = {
  events: Session['events']
  live?: {
    attempt: string
    content: { type: string; text?: string; attachment?: unknown }[]
  }
  projections?: Record<string, any>
  children?: Session['children']
  running?: boolean
  link: StreamLink
  endedReason?: EndedReason
  lastFrameAt?: number
  resumedAt?: number
  offline: boolean
}

const isOnline = () => typeof navigator === 'undefined' || navigator.onLine !== false
const isHidden = () => typeof document !== 'undefined' && document.hidden
const empty = (): StreamState => ({
  events: [],
  link: 'idle',
  offline: !isOnline(),
})
const merge = (a: Session['events'], b: Session['events']) =>
  [...new Map([...a, ...b].map((event) => [event.seq, event])).values()].sort(
    (a, b) => a.seq - b.seq,
  )

const STALL_MS = 15_000
const BACKOFF_MAX_MS = 30_000

class SessionFeed {
  state: StreamState = empty()
  listeners = new Set<() => void>()
  source?: EventSource
  cursor?: string
  terminal = false
  failures = 0
  openedAt?: number
  reconnectTimer?: ReturnType<typeof setTimeout>
  stallTimer?: ReturnType<typeof setInterval>
  probeController?: AbortController
  cleanup?: ReturnType<typeof setTimeout>

  constructor(readonly id: string) {}

  snapshot = () => this.state

  publish(state: StreamState) {
    this.state = state
    this.listeners.forEach((listener) => listener())
  }

  private clearTimers() {
    clearTimeout(this.reconnectTimer)
    this.reconnectTimer = undefined
    clearInterval(this.stallTimer)
    this.stallTimer = undefined
    this.probeController?.abort()
    this.probeController = undefined
  }

  private closeSource() {
    this.source?.close()
    this.source = undefined
  }

  private terminate(reason: EndedReason) {
    this.terminal = true
    this.clearTimers()
    this.closeSource()
    this.publish({
      events: [],
      live: undefined,
      children: [],
      running: undefined,
      projections: undefined,
      link: 'ended',
      endedReason: reason,
      lastFrameAt: this.state.lastFrameAt,
      resumedAt: this.state.resumedAt,
      offline: !isOnline(),
    })
  }

  private scheduleReconnect() {
    if (this.terminal || !this.listeners.size || isHidden() || !isOnline()) return
    if (this.reconnectTimer) return
    const delay = Math.min(BACKOFF_MAX_MS, 1000 * 2 ** Math.min(this.failures, 5))
    this.failures += 1
    this.reconnectTimer = setTimeout(() => {
      this.reconnectTimer = undefined
      this.open()
    }, delay)
  }

  private async verifyClosedAndReconnect() {
    if (this.terminal || !this.listeners.size || isHidden() || !isOnline()) return
    if (typeof fetch !== 'function') {
      this.scheduleReconnect()
      return
    }
    this.probeController?.abort()
    const controller = (this.probeController = new AbortController())
    try {
      const response = await fetch(
        `/api/sessions/${encodeURIComponent(this.id)}/events?limit=1`,
        { credentials: 'include', signal: controller.signal },
      )
      if (this.probeController !== controller || this.terminal) return
      if (response.status === 401) {
        this.terminate('unauthorized')
        return
      }
      if (response.status === 403 || response.status === 404) {
        this.terminate(response.status === 403 ? 'forbidden' : 'not_found')
        return
      }
    } catch {
      if (controller.signal.aborted || this.terminal) return
    } finally {
      if (this.probeController === controller) this.probeController = undefined
    }
    this.scheduleReconnect()
  }

  private startStallWatchdog() {
    clearInterval(this.stallTimer)
    this.stallTimer = setInterval(() => {
      if (!this.source || isHidden() || !isOnline() || this.terminal) return
      const since = Math.max(this.state.lastFrameAt ?? 0, this.openedAt ?? 0)
      if (Date.now() - since < STALL_MS) return
      this.closeSource()
      this.publish({
        ...this.state,
        link: 'retrying',
        offline: false,
      })
      void this.verifyClosedAndReconnect()
    }, 3000)
  }

  onVisibilityChange = () => {
    if (isHidden()) {
      this.clearTimers()
      this.closeSource()
      return
    }
    this.failures = 0
    this.publish({
      ...this.state,
      resumedAt: Date.now(),
      offline: !isOnline(),
    })
    this.open()
  }

  onOnline = () => {
    this.failures = 0
    this.publish({
      ...this.state,
      offline: false,
      resumedAt: Date.now(),
    })
    this.open()
  }

  onOffline = () => {
    this.clearTimers()
    this.closeSource()
    this.publish({
      ...this.state,
      link: this.terminal ? 'ended' : 'retrying',
      offline: true,
    })
  }

  open = () => {
    this.clearTimers()
    this.closeSource()
    if (this.terminal || !this.listeners.size || isHidden()) return
    if (!isOnline()) {
      this.publish({
        ...this.state,
        link: 'retrying',
        offline: true,
      })
      return
    }
    this.openedAt = Date.now()
    const source = (this.source = new EventSource(
      `/api/sessions/${encodeURIComponent(this.id)}/follow${this.cursor ? `?after=${encodeURIComponent(this.cursor)}` : ''}`,
    ))
    this.startStallWatchdog()
    const CLOSED =
      typeof EventSource !== 'undefined' && typeof EventSource.CLOSED === 'number'
        ? EventSource.CLOSED
        : 2

    // A proxy may accept the connection without forwarding any data. Keep
    // HTTP recovery and the interrupted state until an actual frame arrives.
    source.onerror = () => {
      if (this.source !== source) return
      const closed = source.readyState === CLOSED
      if (closed) {
        this.closeSource()
        clearInterval(this.stallTimer)
        this.stallTimer = undefined
      }
      this.publish({
        ...this.state,
        link: 'retrying',
        offline: !isOnline(),
      })
      if (closed) void this.verifyClosedAndReconnect()
    }

    source.onmessage = (event) => {
      if (this.source !== source) return
      const value = JSON.parse(event.data)
      if (event.lastEventId) this.cursor = event.lastEventId
      const now = Date.now()
      if (value.type !== 'error') this.failures = 0
      const state: StreamState = {
        ...this.state,
        link: 'live',
        offline: false,
        lastFrameAt: now,
        resumedAt: this.state.link === 'retrying' ? now : this.state.resumedAt,
      }
      switch (value.type) {
        case 'snapshot':
          this.publish({
            ...state,
            live: undefined,
            running: undefined,
            events: merge(state.events, value.events),
            projections: value.projections,
          })
          break
        case 'events':
          this.publish({
            ...state,
            events: value.events.length
              ? merge(state.events, value.events)
              : state.events,
          })
          break
        case 'stream':
          this.publish({
            ...state,
            live: { attempt: value.attempt, content: value.content },
            running: true,
          })
          break
        case 'stream-end':
          this.publish({ ...state, live: undefined })
          break
        case 'status':
          this.publish({
            ...state,
            projections: value.projections,
            running: value.running,
            children: value.children,
          })
          break
        case 'error':
          if (value.terminal) {
            this.terminate('forbidden')
            return
          }
          this.closeSource()
          this.publish({
            ...this.state,
            link: 'retrying',
          })
          this.scheduleReconnect()
      }
    }
  }

  subscribe = (listener: () => void) => {
    clearTimeout(this.cleanup)
    this.listeners.add(listener)
    if (this.listeners.size === 1) {
      if (typeof document !== 'undefined')
        document.addEventListener('visibilitychange', this.onVisibilityChange)
      if (typeof window !== 'undefined') {
        window.addEventListener('online', this.onOnline)
        window.addEventListener('offline', this.onOffline)
      }
      this.open()
    }
    return () => {
      this.listeners.delete(listener)
      if (!this.listeners.size) {
        if (typeof document !== 'undefined')
          document.removeEventListener('visibilitychange', this.onVisibilityChange)
        if (typeof window !== 'undefined') {
          window.removeEventListener('online', this.onOnline)
          window.removeEventListener('offline', this.onOffline)
        }
        this.cleanup = setTimeout(() => {
          this.clearTimers()
          this.closeSource()
          feeds.delete(this.id)
        }, 0)
      }
    }
  }
}

// Conversation and trajectory share one connection and one reconnect cursor.
const feeds = new Map<string, SessionFeed>()
const noop = () => () => {}
const IDLE = empty()

export function useSessionStream(id?: string) {
  let feed = id ? feeds.get(id) : undefined
  if (id && !feed) {
    feed = new SessionFeed(id)
    feeds.set(id, feed)
  }
  return useSyncExternalStore(
    feed?.subscribe ?? noop,
    feed?.snapshot ?? (() => IDLE),
  )
}
