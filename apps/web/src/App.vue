<script setup lang="ts">
import { computed, watch } from 'vue'
import { RouterLink, RouterView, useRoute, useRouter } from 'vue-router'
import { useSession } from '@/stores/session'
import { startEvents, stopEvents } from '@/composables/events'
import Toasts from '@/components/ui/Toasts.vue'

const s = useSession()
const route = useRoute()
const router = useRouter()

const nav = [
  { to: '/', label: 'Overview', icon: '◎' },
  { to: '/devices', label: 'Devices', icon: '▯' },
  { to: '/workers', label: 'Workers', icon: '⚙', server: true },
  { to: '/workflows', label: 'Workflows', icon: '⇄' },
  { to: '/runs', label: 'Runs', icon: '▶' },
  // The entries above are the day-one path; the ones from here on (shown under "More") come later.
  { to: '/schedules', label: 'Schedules', icon: '⏱', advanced: true },
  { to: '/catalog', label: 'Catalog', icon: '☰', advanced: true },
  { to: '/alerts', label: 'Alerts', icon: '!', advanced: true },
  { to: '/audit', label: 'Audit log', icon: '✎', perm: 'audit.read', advanced: true },
  { to: '/usage', label: 'Usage & plan', icon: '%', server: true, advanced: true },
  { to: '/settings', label: 'Settings', icon: '⚑' },
]
const visibleNav = computed(() => nav.filter((n) => (!n.perm || s.can(n.perm)) && !(s.localMode && n.server)))
const firstAdvanced = computed(() => visibleNav.value.find((n) => 'advanced' in n && n.advanced)?.to)
const shell = computed(() => !route.meta.public)

watch(
  () => [s.authenticated, s.tenantId, s.me] as const,
  ([authenticated, , me]) => {
    stopEvents()
    if (authenticated && me) startEvents()
  },
  { immediate: true },
)

function switchTenant(e: Event) {
  s.selectTenant((e.target as HTMLSelectElement).value)
  router.push('/').then(() => location.reload())
}

function logout() {
  s.logout()
  router.push('/login')
}

function isActive(to: string): boolean {
  return to === '/' ? route.path === '/' : route.path.startsWith(to)
}
</script>

<template>
  <div v-if="shell && s.me" class="flex min-h-screen">
    <aside class="sticky top-0 hidden h-screen w-56 shrink-0 flex-col border-r border-line bg-panel md:flex">
      <div class="flex items-center gap-2 px-4 py-4">
        <img src="/favicon.svg" alt="" class="size-7" />
        <div>
          <div class="text-sm font-semibold leading-tight">DroidFleet AI</div>
          <div class="text-[11px] text-muted">Android device fleet</div>
        </div>
      </div>
      <nav class="flex-1 space-y-0.5 px-2" aria-label="Main">
        <template v-for="n in visibleNav" :key="n.to">
          <div v-if="n.to === firstAdvanced" class="px-2.5 pb-1 pt-4 text-[11px] font-medium uppercase tracking-wide text-muted" data-testid="nav-advanced">More</div>
          <RouterLink
            :to="n.to"
            class="flex items-center gap-2 rounded-md px-2.5 py-1.5 text-sm"
            :class="isActive(n.to) ? 'bg-brand/10 font-medium text-brand' : 'text-fg hover:bg-surface'"
          >
            <span class="w-4 text-center text-muted" aria-hidden="true">{{ n.icon }}</span>{{ n.label }}
          </RouterLink>
        </template>
      </nav>
      <div v-if="s.localMode" class="border-t border-line p-3 text-xs text-muted" data-testid="desktop-footer">
        <div class="font-medium text-fg">This computer</div>
        <div>Desktop app · local data only</div>
      </div>
      <div v-else class="space-y-2 border-t border-line p-3 text-xs">
        <label for="tenant" class="sr-only">Tenant</label>
        <select id="tenant" class="w-full" :value="s.tenantId ?? ''" @change="switchTenant">
          <option v-for="m in s.me.memberships" :key="m.id" :value="m.id">{{ m.name }}</option>
        </select>
        <div class="flex items-center justify-between text-muted">
          <span class="truncate" :title="s.me.user.email">{{ s.me.user.email }}</span>
          <span class="rounded bg-surface px-1.5 py-0.5 font-medium">{{ s.role }}</span>
        </div>
        <button class="w-full rounded-md border border-line px-2 py-1 hover:bg-surface" @click="logout">Sign out</button>
      </div>
    </aside>
    <div class="min-w-0 flex-1">
      <div v-if="s.tenant?.is_demo" class="border-b border-fuchsia-500/30 bg-fuchsia-500/10 px-4 py-1.5 text-xs text-fuchsia-700 dark:text-fuchsia-300">
        Demo tenant with synthetic data. Mock devices are simulated and are marked <b>MOCK</b> everywhere.
      </div>
      <nav class="flex gap-1 overflow-x-auto border-b border-line bg-panel px-2 py-2 md:hidden" aria-label="Main (mobile)">
        <RouterLink v-for="n in visibleNav" :key="n.to" :to="n.to" class="whitespace-nowrap rounded px-2 py-1 text-xs" :class="isActive(n.to) ? 'bg-brand/10 text-brand' : ''">{{
          n.label
        }}</RouterLink>
      </nav>
      <main class="mx-auto max-w-7xl p-4 md:p-6"><RouterView /></main>
    </div>
  </div>
  <RouterView v-else-if="!shell" />
  <Toasts />
</template>
