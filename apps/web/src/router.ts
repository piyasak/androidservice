import { createRouter, createWebHistory, type RouteRecordRaw } from 'vue-router'
import { useSession } from '@/stores/session'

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
  { path: '/settings', name: 'settings', component: () => import('@/views/SettingsView.vue') },
  { path: '/:pathMatch(.*)*', name: 'notfound', component: () => import('@/views/NotFoundView.vue') },
]

export const router = createRouter({ history: createWebHistory(), routes })

router.beforeEach(async (to) => {
  const s = useSession()
  await s.loadConfig()
  if (s.localMode) {
    // Desktop: no login screen; server-only screens (worker enrollment, billing) are not part of the app.
    if (to.meta.public || to.meta.server) return { name: 'dashboard' }
    if (!s.me) await s.loadMe()
    return true
  }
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
