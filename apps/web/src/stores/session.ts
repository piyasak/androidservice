import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { api, configureClient, setWsBase } from '@/api/client'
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
  let configLoaded: Promise<void> | null = null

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
      .get<{ mode: string; local_mode?: boolean; ws_base?: string }>('/auth/config')
      .then((c) => {
        localMode.value = c.local_mode === true
        setWsBase(localMode.value ? c.ws_base : null)
      })
      .catch(() => {
        configLoaded = null
      })
    return configLoaded ?? Promise.resolve()
  }

  function can(perm: string): boolean {
    return permissions.value.has(perm)
  }

  async function login(email: string, password: string): Promise<void> {
    const out = await api.post<{ access_token: string }>('/auth/login', { email, password })
    token.value = out.access_token
    sessionStorage.setItem(TOKEN_KEY, out.access_token)
    expired.value = false
    await loadMe()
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
    token.value = null
    me.value = null
    sessionStorage.removeItem(TOKEN_KEY)
  }

  const authenticated = computed(() => !!token.value || localMode.value)

  return { token, tenantId, me, tenant, role, permissions, expired, localMode, authenticated, can, login, loadMe, loadConfig, selectTenant, logout }
})
