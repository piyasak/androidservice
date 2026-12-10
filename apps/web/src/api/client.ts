// Thin typed API client. Every mutation carries an Idempotency-Key so a retried click
// never creates two devices or runs; errors are normalised into ApiError.

export class ApiError extends Error {
  constructor(
    public status: number,
    public code: string,
    message: string,
    public requestId?: string,
    public details?: unknown,
  ) {
    super(message)
  }
  get forbidden(): boolean {
    return this.status === 403
  }
  get unsupported(): boolean {
    return this.code === 'unsupported_or_no_capacity' || this.code === 'unsupported' || this.code === 'feature_disabled'
  }
}

export interface Page<T> {
  items: T[]
  next_cursor?: string | null
}

type TokenSource = () => { token: string | null; tenantId: string | null }
let source: TokenSource = () => ({ token: null, tenantId: null })
let onUnauthorized: () => void = () => {}

export function configureClient(src: TokenSource, unauthorized: () => void): void {
  source = src
  onUnauthorized = unauthorized
}

// WebSocket base: same origin by default; the desktop app supplies a loopback ws:// base (ADR 0006).
let wsBase: string | null = null

export function setWsBase(base: string | null | undefined): void {
  wsBase = base ? base.replace(/\/+$/, '') : null
}

export function wsURL(path: string, loc: Pick<Location, 'protocol' | 'host'> = location): string {
  if (wsBase) return `${wsBase}${path}`
  const proto = loc.protocol === 'https:' ? 'wss' : 'ws'
  return `${proto}://${loc.host}${path}`
}

export function newIdempotencyKey(): string {
  if (globalThis.crypto?.randomUUID) return globalThis.crypto.randomUUID()
  return `${Date.now()}-${Math.random().toString(36).slice(2)}`
}

export interface RequestOptions {
  idempotencyKey?: string
  signal?: AbortSignal
  raw?: boolean
}

export async function request<T>(method: string, path: string, body?: unknown, opts: RequestOptions = {}): Promise<T> {
  const { token, tenantId } = source()
  const headers: Record<string, string> = { Accept: 'application/json' }
  let payload: BodyInit | undefined
  if (body instanceof FormData) {
    payload = body
  } else if (body !== undefined) {
    headers['Content-Type'] = 'application/json'
    payload = JSON.stringify(body)
  }
  if (token) headers.Authorization = `Bearer ${token}`
  if (tenantId) headers['X-Tenant-ID'] = tenantId
  if (method !== 'GET') headers['Idempotency-Key'] = opts.idempotencyKey ?? newIdempotencyKey()
  let resp: Response
  try {
    resp = await fetch(`/api/v1${path}`, { method, headers, body: payload, signal: opts.signal })
  } catch (e) {
    if ((e as Error).name === 'AbortError') throw e
    throw new ApiError(0, 'network_error', 'Cannot reach the control plane. Check that it is running.')
  }
  if (resp.status === 401 && token) onUnauthorized()
  if (resp.status === 204) return undefined as T
  const text = await resp.text()
  let data: unknown = undefined
  if (text) {
    try {
      data = JSON.parse(text)
    } catch {
      data = text
    }
  }
  if (!resp.ok) {
    const err = (data as { error?: { code?: string; message?: string; request_id?: string; details?: unknown } } | undefined)?.error
    throw new ApiError(resp.status, err?.code ?? 'http_' + resp.status, err?.message ?? resp.statusText, err?.request_id, err?.details)
  }
  return data as T
}

export const api = {
  get: <T>(path: string, opts?: RequestOptions) => request<T>('GET', path, undefined, opts),
  post: <T>(path: string, body?: unknown, opts?: RequestOptions) => request<T>('POST', path, body ?? {}, opts),
  put: <T>(path: string, body?: unknown, opts?: RequestOptions) => request<T>('PUT', path, body ?? {}, opts),
  patch: <T>(path: string, body?: unknown, opts?: RequestOptions) => request<T>('PATCH', path, body ?? {}, opts),
  del: <T>(path: string, opts?: RequestOptions) => request<T>('DELETE', path, undefined, opts),
}

export function qs(params: Record<string, string | number | undefined | null>): string {
  const u = new URLSearchParams()
  for (const [k, v] of Object.entries(params)) {
    if (v !== undefined && v !== null && v !== '') u.set(k, String(v))
  }
  const s = u.toString()
  return s ? `?${s}` : ''
}
