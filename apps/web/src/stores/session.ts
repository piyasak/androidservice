import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { api, configureClient } from '@/api/client'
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

  return { token, tenantId, me, tenant, role, permissions, expired, can, login, loadMe, selectTenant, logout }
})
