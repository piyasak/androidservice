import { reactive } from 'vue'

export interface Toast {
  id: number
  text: string
  kind: 'info' | 'error'
  at: number
}

export const toasts = reactive<Toast[]>([])
let seq = 0

export function toast(text: string, kind: Toast['kind'] = 'info', ttl = 4000): void {
  const id = ++seq
  toasts.push({ id, text, kind, at: Date.now() })
  setTimeout(() => dismiss(id), ttl)
}

export function dismiss(id: number): void {
  const i = toasts.findIndex((t) => t.id === id)
  if (i >= 0) toasts.splice(i, 1)
}

/**
 * Drops info toasts when the user moves to another page, so they do not follow them around. Errors stay
 * until they expire. A toast shown just before the navigation it caused (under a second ago) is kept.
 */
export function clearOnNavigate(now = Date.now()): void {
  for (const t of [...toasts]) if (t.kind === 'info' && now - t.at >= 1000) dismiss(t.id)
}
