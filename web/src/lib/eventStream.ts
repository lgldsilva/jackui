import { load } from './storage'

const ACCESS_KEY = 'jackui.auth.access'
const MIN_BACKOFF_MS = 2000
const MAX_BACKOFF_MS = 30000

type EventHandler = (data: unknown) => void

const listeners = new Map<string, Set<EventHandler>>()
let controller: AbortController | null = null
let reconnectTimer: ReturnType<typeof setTimeout> | null = null
let backoffMs = MIN_BACKOFF_MS
let connected = false
let visBound = false

export function isServerEventsConnected(): boolean {
  return connected
}

function hasSubscribers(): boolean {
  for (const set of listeners.values()) {
    if (set.size > 0) return true
  }
  return false
}

function dispatchSSE(eventName: string, rawData: string): void {
  const set = listeners.get(eventName)
  if (!set || set.size === 0) return
  let parsed: unknown = rawData
  try {
    parsed = JSON.parse(rawData)
  } catch {
    // Keep raw string if payload isn't JSON
  }
  for (const fn of set) {
    try { fn(parsed) } catch { /* isolate listener errors */ }
  }
}

export function parseSSEChunk(buffer: string, onFrame: (event: string, data: string) => void): string {
  const blocks = buffer.split('\n\n')
  const remainder = blocks.pop() ?? ''
  for (const block of blocks) {
    let eventName = 'message'
    const dataLines: string[] = []
    for (const line of block.split('\n')) {
      if (!line || line.startsWith(':')) continue
      if (line.startsWith('event:')) eventName = line.slice(6).trim()
      else if (line.startsWith('data:')) dataLines.push(line.slice(5).trim())
    }
    if (dataLines.length > 0) {
      onFrame(eventName, dataLines.join('\n'))
    }
  }
  return remainder
}

function scheduleReconnect(): void {
  if (reconnectTimer || !hasSubscribers() || (typeof document !== 'undefined' && document.hidden)) return
  const delay = backoffMs
  backoffMs = Math.min(backoffMs * 2, MAX_BACKOFF_MS)
  reconnectTimer = setTimeout(() => {
    reconnectTimer = null
    startStream()
  }, delay)
}

function stopStream(): void {
  connected = false
  if (reconnectTimer) {
    clearTimeout(reconnectTimer)
    reconnectTimer = null
  }
  if (controller) {
    controller.abort()
    controller = null
  }
}

function startStream(): void {
  if (controller || !hasSubscribers()) return
  if (typeof document !== 'undefined' && document.hidden) return
  if (typeof fetch !== 'function') return

  const ac = new AbortController()
  controller = ac
  const headers: Record<string, string> = { Accept: 'text/event-stream' }
  const token = load<string>(ACCESS_KEY, '')
  if (token) headers.Authorization = `Bearer ${token}`

  void (async () => {
    try {
      const resp = await fetch('/api/events', { headers, signal: ac.signal })
      if (!resp.ok || !resp.body) {
        throw new Error(`SSE status ${resp.status}`)
      }
      connected = true
      backoffMs = MIN_BACKOFF_MS
      const reader = resp.body.getReader()
      const decoder = new TextDecoder()
      let buf = ''
      while (!ac.signal.aborted) {
        const { done, value } = await reader.read()
        if (done) break
        buf += decoder.decode(value, { stream: true })
        buf = parseSSEChunk(buf, dispatchSSE)
      }
    } catch {
      // Aborted or transient network error — reconnect if still subscribed
    } finally {
      if (controller === ac) {
        controller = null
        connected = false
        if (!ac.signal.aborted && hasSubscribers()) {
          scheduleReconnect()
        }
      }
    }
  })()
}

function ensureVisibilityHook(): void {
  if (visBound || typeof document === 'undefined') return
  visBound = true
  document.addEventListener('visibilitychange', () => {
    if (document.hidden) {
      stopStream()
    } else if (hasSubscribers()) {
      backoffMs = MIN_BACKOFF_MS
      startStream()
    }
  })
}

/**
 * Subscribe to a named server-sent event on `/api/events`.
 * Returns an unsubscribe function; when the last subscriber leaves, the SSE
 * connection closes automatically.
 */
export function subscribeServerEvent(eventName: string, handler: EventHandler): () => void {
  let set = listeners.get(eventName)
  if (!set) {
    set = new Set()
    listeners.set(eventName, set)
  }
  set.add(handler)
  ensureVisibilityHook()
  startStream()
  return () => {
    set?.delete(handler)
    if (!hasSubscribers()) {
      stopStream()
    }
  }
}
