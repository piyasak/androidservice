import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { api, configureClient, setWsBase } from '@/api/client'
import { createSupabaseAuth, type SupabaseAuth } from '@/api/supabase'
import type { Me, Membership } from '@/api/types'

const TOKEN_KEY = 'df.token'
const TENANT_KEY = 'df.tenant'

// Session state. The access token lives in sessionStorage (cleared with the tab) and is
// short-lived (15 min); permissions come from the server's role mapping, never hard-coded.
export const useSession = defineStore('session', () => {
  const token = ref<string | null>(sessionStorage.getItem(TOKEN_KEY))
  const tenantId = ref<string | null>(sessionStorage.getItem(TENANT_KEY))
  const me = ref<Me | null>(null)
  const expired = ref(false)
  // Desktop app (ADR 0006): one implicit owner, no login; the shell authenticates API calls in-process.
  const localMode = ref(false)
  // AUTH_MODE=supabase: Supabase Auth signs the user in and refreshes the token; the server checks the invitation.
  const authMode = ref<'local' | 'supabase'>('local')
  // Why the last sign-in was refused (for example not_invited), shown on the login page.
  const authError = ref<unknown>(null)
  let supabase: SupabaseAuth | null = null
  let configLoaded: Promise<void> | null = null

  function setToken(t: string | null): void {
    token.value = t
    if (t) sessionStorage.setItem(TOKEN_KEY, t)
    else sessionStorage.removeItem(TOKEN_KEY)
  }

  configureClient(
    () => ({ token: token.value, tenantId: tenantId.value }),
    () => {
      expired.value = true
      logout()
    },
  )

  const tenant = computed<Membership | null>(() => me.value?.memberships.find((m) => m.id === tenantId.value) ?? me.value?.memberships[0] ?? null)
  const role = computed(() => tenant.value?.role ?? null)
  const permissions = computed(() => new Set(role.value && me.value ? (me.value.role_permissions[role.value] ?? []) : []))

  // loadConfig reads /auth/config once per page load. Failure leaves the normal (login) behaviour.
  function loadConfig(): Promise<void> {
    configLoaded ??= api
      .get<{ mode: string; local_mode?: boolean; ws_base?: string; supabase_url?: string; supabase_publishable_key?: string }>('/auth/config')
      .then(async (c) => {
        localMode.value = c.local_mode === true
        setWsBase(localMode.value ? c.ws_base : null)
        if (c.mode === 'supabase' && c.supabase_url && c.supabase_publishable_key) {
          authMode.value = 'supabase'
          await startSupabase({ url: c.supabase_url, key: c.supabase_publishable_key })
        }
      })
      .catch(() => {
        configLoaded = null
      })
    return configLoaded ?? Promise.resolve()
  }

  // startSupabase completes a sign-in link in the URL, if any, and follows the session from then on.
  async function startSupabase(cfg: { url: string; key: string }): Promise<void> {
    supabase = await createSupabaseAuth(cfg)
    try {
      setToken((await supabase.session())?.access_token ?? null)
    } catch (e) {
      authError.value = e
      setToken(null)
    }
    supabase.onToken((t) => {
      if (t !== token.value) setToken(t)
    })
  }

  function can(perm: string): boolean {
    return permissions.value.has(perm)
  }

  async function login(email: string, password: string): Promise<void> {
    authError.value = null
    if (supabase) {
      setToken(await supabase.signInWithPassword(email, password))
    } else {
      const out = await api.post<{ access_token: string }>('/auth/login', { email, password })
      setToken(out.access_token)
    }
    expired.value = false
    await loadMe()
  }

  // sendSignInLink emails a one-time sign-in link (Supabase mode). The link returns to /login.
  async function sendSignInLink(email: string, next: string): Promise<void> {
    if (!supabase) throw new Error('Sign-in links need Supabase authentication')
    authError.value = null
    const back = new URL('/login', location.origin)
    if (next !== '/') back.searchParams.set('next', next)
    await supabase.sendLink(email, back.toString())
  }

  async function loadMe(): Promise<void> {
    me.value = await api.get<Me>('/me')
    if (!tenantId.value || !me.value.memberships.some((m) => m.id === tenantId.value)) {
      selectTenant(me.value.memberships[0]?.id ?? null)
    }
  }

  function selectTenant(id: string | null): void {
    tenantId.value = id
    if (id) sessionStorage.setItem(TENANT_KEY, id)
    else sessionStorage.removeItem(TENANT_KEY)
  }

  function logout(): void {
    setToken(null)
    me.value = null
    // Also end the Supabase session, or the next page load would sign straight back in.
    void supabase?.signOut().catch(() => {})
  }

  const authenticated = computed(() => !!token.value || localMode.value)

  return {
    token,
    tenantId,
    me,
    tenant,
    role,
    permissions,
    expired,
    localMode,
    authMode,
    authError,
    authenticated,
    can,
    login,
    sendSignInLink,
    loadMe,
    loadConfig,
    selectTenant,
    logout,
  }
})
