import { describe, expect, it, vi } from 'vitest'
import type { GoTrueClient } from '@supabase/auth-js'
import { createSupabaseAuth, SupabaseAuthError } from './supabase'

function fakeClient(over: Record<string, unknown> = {}) {
  const c = {
    initialize: vi.fn().mockResolvedValue({ error: null }),
    getSession: vi.fn().mockResolvedValue({ data: { session: { access_token: 'at-1' } }, error: null }),
    onAuthStateChange: vi.fn(),
    signInWithPassword: vi.fn().mockResolvedValue({ data: { session: { access_token: 'at-2' } }, error: null }),
    signInWithOtp: vi.fn().mockResolvedValue({ data: {}, error: null }),
    signOut: vi.fn().mockResolvedValue({ error: null }),
    ...over,
  }
  return c
}

const cfg = { url: 'https://ref.supabase.co', key: 'sb_publishable_x' }

describe('supabase auth', () => {
  it('completes any redirect before reading the session', async () => {
    const c = fakeClient()
    const a = await createSupabaseAuth(cfg, async () => c as unknown as GoTrueClient)
    expect((await a.session())?.access_token).toBe('at-1')
    expect(c.initialize.mock.invocationCallOrder[0]).toBeLessThan(c.getSession.mock.invocationCallOrder[0])
  })
  it('passes refreshed and cleared tokens on', async () => {
    const c = fakeClient()
    const a = await createSupabaseAuth(cfg, async () => c as unknown as GoTrueClient)
    const seen: (string | null)[] = []
    a.onToken((t) => seen.push(t))
    const cb = c.onAuthStateChange.mock.calls[0][0]
    cb('TOKEN_REFRESHED', { access_token: 'at-3' })
    cb('SIGNED_OUT', null)
    expect(seen).toEqual(['at-3', null])
  })
  it('signs in with a password and reports failures', async () => {
    const ok = await createSupabaseAuth(cfg, async () => fakeClient() as unknown as GoTrueClient)
    expect(await ok.signInWithPassword('a@b.c', 'pw')).toBe('at-2')
    const bad = await createSupabaseAuth(cfg, async () =>
      fakeClient({ signInWithPassword: vi.fn().mockResolvedValue({ data: { session: null }, error: { message: 'Invalid login credentials' } }) }) as unknown as GoTrueClient,
    )
    await expect(bad.signInWithPassword('a@b.c', 'x')).rejects.toThrow(SupabaseAuthError)
  })
  it('sends a sign-in link back to the app', async () => {
    const c = fakeClient()
    const a = await createSupabaseAuth(cfg, async () => c as unknown as GoTrueClient)
    await a.sendLink('a@b.c', 'https://fleet.example.com/login?next=%2Fdevices')
    expect(c.signInWithOtp).toHaveBeenCalledWith({
      email: 'a@b.c',
      options: { emailRedirectTo: 'https://fleet.example.com/login?next=%2Fdevices', shouldCreateUser: true },
    })
  })
  it('signs out of this browser only', async () => {
    const c = fakeClient()
    const a = await createSupabaseAuth(cfg, async () => c as unknown as GoTrueClient)
    await a.signOut()
    expect(c.signOut).toHaveBeenCalledWith({ scope: 'local' })
  })
})
