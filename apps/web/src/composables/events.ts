import { onBeforeUnmount } from 'vue'
import { api } from '@/api/client'

export interface TenantEvent {
  type: string
  id: string
  data?: Record<string, unknown>
}

type Listener = (e: TenantEvent) => void
const listeners = new Set<Listener>()
let socket: WebSocket | null = null
let retry = 0
let stopped = true

// Live tenant events over a ticketed WebSocket; views still poll, so events only make them snappier.
async function connect(): Promise<void> {
  if (stopped) return
  try {
    const { ticket } = await api.post<{ ticket: string }>('/events/ticket')
    const proto = location.protocol === 'https:' ? 'wss' : 'ws'
    socket = new WebSocket(`${proto}://${location.host}/api/v1/events?ticket=${encodeURIComponent(ticket)}`)
    socket.onopen = () => (retry = 0)
    socket.onmessage = (m) => {
      try {
        const ev = JSON.parse(String(m.data)) as TenantEvent
        listeners.forEach((l) => l(ev))
      } catch {
        /* ignore malformed */
      }
    }
    socket.onclose = () => schedule()
  } catch {
    schedule()
  }
}

function schedule(): void {
  socket = null
  if (stopped) return
  retry = Math.min(retry + 1, 6)
  setTimeout(() => void connect(), 500 * 2 ** retry)
}

export function startEvents(): void {
  if (!stopped) return
  stopped = false
  void connect()
}

export function stopEvents(): void {
  stopped = true
  socket?.close()
  socket = null
}

export function onTenantEvent(fn: Listener): void {
  listeners.add(fn)
  onBeforeUnmount(() => listeners.delete(fn))
}
