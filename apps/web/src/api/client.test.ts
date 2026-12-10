import { afterEach, describe, expect, it, vi } from 'vitest'
import { ApiError, api, configureClient, qs, setWsBase, wsURL } from './client'

afterEach(() => vi.restoreAllMocks())

function mockFetch(status: number, body: unknown) {
  return vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response(body === undefined ? null : JSON.stringify(body), { status }))
}

describe('api client', () => {
  it('sends auth, tenant and idempotency headers on mutations', async () => {
    configureClient(() => ({ token: 'tok', tenantId: 'ten' }), () => {})
    const f = mockFetch(202, { ok: true })
    await api.post('/devices', { name: 'x' })
    const [url, init] = f.mock.calls[0]
    const h = init!.headers as Record<string, string>
    expect(url).toBe('/api/v1/devices')
    expect(h.Authorization).toBe('Bearer tok')
    expect(h['X-Tenant-ID']).toBe('ten')
    expect(h['Idempotency-Key']).toBeTruthy()
  })
  it('does not send an idempotency key on GET', async () => {
    configureClient(() => ({ token: 'tok', tenantId: null }), () => {})
    const f = mockFetch(200, { items: [] })
    await api.get('/devices')
    expect((f.mock.calls[0][1]!.headers as Record<string, string>)['Idempotency-Key']).toBeUndefined()
  })
  it('normalises structured errors', async () => {
    configureClient(() => ({ token: 'tok', tenantId: null }), () => {})
    mockFetch(422, { error: { code: 'unsupported_or_no_capacity', message: 'no worker', request_id: 'r1', details: [] } })
    const err = (await api.post('/devices', {}).catch((e: unknown) => e)) as ApiError
    expect(err).toBeInstanceOf(ApiError)
    expect(err.code).toBe('unsupported_or_no_capacity')
    expect(err.unsupported).toBe(true)
    expect(err.requestId).toBe('r1')
  })
  it('signals expiry on 401 when a token was sent', async () => {
    const onUnauth = vi.fn()
    configureClient(() => ({ token: 'tok', tenantId: null }), onUnauth)
    mockFetch(401, { error: { code: 'unauthorized', message: 'expired' } })
    await api.get('/me').catch(() => {})
    expect(onUnauth).toHaveBeenCalled()
  })
  it('reports network failures distinctly', async () => {
    configureClient(() => ({ token: null, tenantId: null }), () => {})
    vi.spyOn(globalThis, 'fetch').mockRejectedValue(new TypeError('Failed to fetch'))
    const err = (await api.get('/x').catch((e: unknown) => e)) as ApiError
    expect(err.code).toBe('network_error')
  })
  it('builds query strings without empty values', () => {
    expect(qs({ a: 'x', b: '', c: undefined, d: 2 })).toBe('?a=x&d=2')
    expect(qs({})).toBe('')
  })
})

describe('wsURL', () => {
  afterEach(() => setWsBase(null))
  it('uses the page origin by default', () => {
    expect(wsURL('/api/v1/events?ticket=t', { protocol: 'https:', host: 'fleet.example' })).toBe('wss://fleet.example/api/v1/events?ticket=t')
    expect(wsURL('/api/v1/stream', { protocol: 'http:', host: '127.0.0.1:8080' })).toBe('ws://127.0.0.1:8080/api/v1/stream')
  })
  it('uses the desktop loopback base when configured', () => {
    setWsBase('ws://127.0.0.1:53111/')
    expect(wsURL('/api/v1/stream?ticket=x', { protocol: 'wails:', host: 'wails' })).toBe('ws://127.0.0.1:53111/api/v1/stream?ticket=x')
  })
})
