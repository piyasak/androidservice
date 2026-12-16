import { createRouter, createWebHistory, type RouteRecordRaw } from 'vue-router'
import { useSession } from '@/stores/session'
import { androidSetup, markSetupPrompted, setupPrompted, setupSkipped } from '@/api/desktop'
import { clearOnNavigate } from '@/composables/toast'

const routes: RouteRecordRaw[] = [
  { path: '/login', name: 'login', component: () => import('@/views/LoginView.vue'), meta: { public: true } },
  { path: '/', name: 'dashboard', component: () => import('@/views/DashboardView.vue') },
  { path: '/devices', name: 'devices', component: () => import('@/views/DevicesView.vue') },
  { path: '/devices/:id', name: 'device', component: () => import('@/views/DeviceDetailView.vue'), props: true },
  { path: '/workers', name: 'workers', component: () => import('@/views/WorkersView.vue'), meta: { server: true } },
  { path: '/catalog', name: 'catalog', component: () => import('@/views/CatalogView.vue') },
  { path: '/workflows', name: 'workflows', component: () => import('@/views/WorkflowsView.vue') },
  { path: '/workflows/:id', name: 'workflow', component: () => import('@/views/WorkflowStudioView.vue'), props: true },
  { path: '/runs', name: 'runs', component: () => import('@/views/RunsView.vue') },
  { path: '/runs/:id', name: 'run', component: () => import('@/views/RunDetailView.vue'), props: true },
  { path: '/schedules', name: 'schedules', component: () => import('@/views/SchedulesView.vue') },
  { path: '/alerts', name: 'alerts', component: () => import('@/views/AlertsView.vue') },
  { path: '/audit', name: 'audit', component: () => import('@/views/AuditView.vue'), meta: { perm: 'audit.read' } },
  { path: '/usage', name: 'usage', component: () => import('@/views/UsageView.vue'), meta: { server: true } },
  { path: '/setup/android', name: 'android-setup', component: () => import('@/views/AndroidSetupView.vue'), meta: { desktop: true } },
  { path: '/settings', name: 'settings', component: () => import('@/views/SettingsView.vue') },
  { path: '/:pathMatch(.*)*', name: 'notfound', component: () => import('@/views/NotFoundView.vue') },
]

export const router = createRouter({ history: createWebHistory(), routes })

// Desktop first launch: open Android setup by itself once, if real Android is not installed yet and the owner
// has not chosen "Skip for now". Later launches show a banner on Devices instead. A failed check never blocks.
let setupChecked = false
async function needsAndroidSetup(): Promise<boolean> {
  if (setupChecked || setupSkipped() || setupPrompted()) return false
  setupChecked = true
  try {
    const st = await androidSetup.status()
    const needed = st.state === 'needs_setup' || st.state === 'unavailable' || st.state === 'installing'
    if (needed) markSetupPrompted()
    return needed
  } catch {
    return false
  }
}

router.afterEach((to, from) => {
  if (to.path !== from.path) clearOnNavigate()
})

router.beforeEach(async (to) => {
  const s = useSession()
  await s.loadConfig()
  if (s.localMode) {
    // Desktop: no login screen; server-only screens (worker enrollment, billing) are not part of the app.
    if (to.meta.public || to.meta.server) return { name: 'dashboard' }
    if (!s.me) await s.loadMe()
    if (to.name !== 'android-setup' && (await needsAndroidSetup())) return { name: 'android-setup' }
    return true
  }
  if (to.meta.desktop) return { name: 'dashboard' }
  if (to.meta.public) return true
  if (!s.token) return { name: 'login', query: { next: to.fullPath } }
  if (!s.me) {
    try {
      await s.loadMe()
    } catch (e) {
      // Keep the reason (for example "not invited") for the login page.
      s.authError = e
      s.logout()
      return { name: 'login', query: { next: to.fullPath } }
    }
  }
  return true
})
