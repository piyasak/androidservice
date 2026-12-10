export function relTime(iso: string | null | undefined, now: number = Date.now()): string {
  if (!iso) return '—'
  const t = new Date(iso).getTime()
  if (Number.isNaN(t)) return '—'
  const s = Math.round((now - t) / 1000)
  const abs = Math.abs(s)
  const fmt = (v: number, u: string) => (s >= 0 ? `${v}${u} ago` : `in ${v}${u}`)
  if (abs < 5) return 'just now'
  if (abs < 60) return fmt(abs, 's')
  if (abs < 3600) return fmt(Math.round(abs / 60), 'm')
  if (abs < 86400) return fmt(Math.round(abs / 3600), 'h')
  return fmt(Math.round(abs / 86400), 'd')
}

export function dateTime(iso: string | null | undefined): string {
  if (!iso) return '—'
  const d = new Date(iso)
  return Number.isNaN(d.getTime()) ? '—' : d.toLocaleString()
}

export function bytes(n: number | null | undefined): string {
  if (n === null || n === undefined) return '—'
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let v = n
  let i = 0
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024
    i++
  }
  return `${v < 10 && i > 0 ? v.toFixed(1) : Math.round(v)} ${units[i]}`
}

export function mb(n: number | null | undefined): string {
  return n === null || n === undefined ? '—' : bytes(n * 1024 * 1024)
}

export function duration(start: string | null | undefined, end: string | null | undefined, now: number = Date.now()): string {
  if (!start) return '—'
  const ms = (end ? new Date(end).getTime() : now) - new Date(start).getTime()
  if (ms < 1000) return `${Math.max(0, ms)}ms`
  if (ms < 60000) return `${(ms / 1000).toFixed(1)}s`
  return `${Math.floor(ms / 60000)}m ${Math.round((ms % 60000) / 1000)}s`
}

export function labelsToText(l: Record<string, string> | null | undefined): string {
  return Object.entries(l ?? {})
    .map(([k, v]) => `${k}=${v}`)
    .join(', ')
}

// parseLabels parses "a=b, c=d" into a map; returns an error string for invalid input.
export function parseLabels(text: string): Record<string, string> | string {
  const out: Record<string, string> = {}
  for (const part of text.split(',').map((p) => p.trim()).filter(Boolean)) {
    const m = /^([a-zA-Z0-9_.\-/]{1,63})=([a-zA-Z0-9_.\-]{0,63})$/.exec(part)
    if (!m) return `invalid label "${part}" (use key=value)`
    out[m[1]] = m[2]
  }
  return out
}
