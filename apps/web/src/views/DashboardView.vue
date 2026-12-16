<script setup lang="ts">
import { computed } from 'vue'
import { api } from '@/api/client'
import type { Alert, MetricsSummary, Page, RunSummary, Usage, Worker } from '@/api/types'
import { androidSetup } from '@/api/desktop'
import { useSession } from '@/stores/session'
import { useResource } from '@/composables/useResource'
import { onTenantEvent } from '@/composables/events'
import { relTime } from '@/lib/format'
import PageHeader from '@/components/ui/PageHeader.vue'
import Card from '@/components/ui/Card.vue'
import Badge from '@/components/ui/Badge.vue'
import StateView from '@/components/ui/StateView.vue'

const s = useSession()
const summary = useResource(() => api.get<MetricsSummary>('/metrics/summary'), { pollMs: 10000 })
// Plan usage and workers are server concepts; the desktop app shows a getting-started list instead.
const usage = useResource(() => (s.localMode ? Promise.resolve(null) : api.get<Usage>('/usage')), { pollMs: 30000 })
const alerts = useResource(() => api.get<{ items: Alert[] }>('/alerts?status=open'), { pollMs: 15000 })
const workers = useResource(() => api.get<{ items: Worker[] }>('/workers'), { pollMs: 15000 })
onTenantEvent(() => void summary.reload(true))

const total = (m: Record<string, number> | undefined) => Object.values(m ?? {}).reduce((a, b) => a + b, 0)
const sec = (v: number | null | undefined) => (v === null || v === undefined ? '—' : `${v.toFixed(2)}s`)
const successRate = computed(() => {
  const r = summary.data.value?.run_devices_24h ?? {}
  const done = (r.succeeded ?? 0) + (r.failed ?? 0)
  return done ? `${Math.round(((r.succeeded ?? 0) / done) * 100)}%` : '—'
})
const anySimulated = computed(() => (workers.data.value?.items ?? []).some((w) => w.resources?.simulated))

const runs = useResource(() => (s.localMode ? api.get<Page<RunSummary>>('/runs?limit=1') : Promise.resolve(null)), { pollMs: 15000 })
const snapshots = useResource(() => (s.localMode ? api.get<Page<{ id: string }>>('/snapshots?limit=1') : Promise.resolve(null)), { pollMs: 15000 })
const android = useResource(() => (s.localMode ? androidSetup.status() : Promise.resolve(null)))
const steps = computed(() => [
  {
    id: 'device',
    title: 'Create a device',
    text: 'A simulated (MOCK) phone works right away; real Android once it is set up.',
    to: '/devices',
    done: total(summary.data.value?.devices_by_state) > 0,
  },
  {
    id: 'run',
    title: 'Run the example workflow',
    text: 'Workflows → Synthetic login and add items → Run…, then pick your device.',
    to: '/workflows',
    done: (runs.data.value?.items.length ?? 0) > 0,
  },
  {
    id: 'android',
    title: 'Set up real Android',
    text: 'Downloads about 2.1 GB from Google after you accept its licences.',
    to: '/setup/android',
    done: android.data.value?.state === 'installed',
  },
  {
    id: 'snapshot',
    title: 'Save a clean device as a snapshot',
    text: 'Stop a device, then Snapshots → Take snapshot. Clone it for fresh copies.',
    to: '/devices',
    done: (snapshots.data.value?.items.length ?? 0) > 0,
  },
])
const stepsLeft = computed(() => steps.value.filter((x) => !x.done).length)
</script>

<template>
  <PageHeader title="Overview" :description="s.localMode ? 'Devices and automation on this computer.' : 'Fleet health, capacity and recent automation activity.'" />
  <StateView :loading="summary.loading.value" :error="summary.error.value" @retry="summary.reload()">
    <div v-if="summary.data.value" class="grid grid-cols-2 gap-3" :class="s.localMode ? 'lg:grid-cols-3' : 'lg:grid-cols-4'">
      <div class="rounded-lg border border-line bg-panel p-4">
        <div class="text-xs text-muted">Devices</div>
        <div class="mt-1 text-2xl font-semibold">{{ total(summary.data.value.devices_by_state) }}</div>
        <div class="mt-1 text-xs text-muted">{{ summary.data.value.devices_by_state.running ?? 0 }} running · {{ summary.data.value.mock_devices }} mock · {{ summary.data.value.real_devices }} real</div>
      </div>
      <div v-if="!s.localMode" class="rounded-lg border border-line bg-panel p-4">
        <div class="text-xs text-muted">Workers online</div>
        <div class="mt-1 text-2xl font-semibold">{{ summary.data.value.workers_by_status.online ?? 0 }} / {{ total(summary.data.value.workers_by_status) }}</div>
        <div class="mt-1 text-xs text-muted">{{ summary.data.value.workers_by_status.offline ?? 0 }} offline</div>
      </div>
      <div class="rounded-lg border border-line bg-panel p-4">
        <div class="text-xs text-muted">Run success (24h, per device)</div>
        <div class="mt-1 text-2xl font-semibold">{{ successRate }}</div>
        <div class="mt-1 text-xs text-muted">{{ total(summary.data.value.runs_24h) }} runs in 24h</div>
      </div>
      <div class="rounded-lg border border-line bg-panel p-4">
        <div class="text-xs text-muted">{{ s.localMode ? 'Typical device start (7d)' : 'Device start latency (7d)' }}</div>
        <div class="mt-1 text-2xl font-semibold">{{ sec(summary.data.value.start_latency.p50_s) }}</div>
        <div v-if="!summary.data.value.start_latency.samples" class="mt-1 text-xs text-muted" data-testid="no-starts">No device has started yet</div>
        <div v-else-if="s.localMode" class="mt-1 text-xs text-muted">
          slowest {{ sec(summary.data.value.start_latency.p95_s) }} · {{ summary.data.value.start_latency.samples }}
          {{ summary.data.value.start_latency.samples === 1 ? 'start' : 'starts' }}
        </div>
        <div v-else class="mt-1 text-xs text-muted">
          p95 {{ sec(summary.data.value.start_latency.p95_s) }} · p99 {{ sec(summary.data.value.start_latency.p99_s) }} · n={{ summary.data.value.start_latency.samples }}
        </div>
      </div>
    </div>
  </StateView>
  <p
    v-if="s.localMode ? (summary.data.value?.mock_devices ?? 0) > 0 : false"
    class="mt-3 rounded-md border border-fuchsia-500/30 bg-fuchsia-500/5 px-3 py-2 text-xs text-fuchsia-700 dark:text-fuchsia-300"
  >
    <b>MOCK</b> devices are simulated: no Android runs, and their start times are not Android boot times.
  </p>
  <p v-if="!s.localMode && anySimulated" class="mt-3 rounded-md border border-fuchsia-500/30 bg-fuchsia-500/5 px-3 py-2 text-xs text-fuchsia-700 dark:text-fuchsia-300">
    Some workers run only the mock engine and report <b>simulated</b> capacity. Latency numbers from mock devices measure the control plane, not Android boot time.
  </p>

  <div class="mt-5 grid gap-4 lg:grid-cols-2">
    <Card title="Open alerts">
      <template #actions><RouterLink to="/alerts" class="text-xs text-brand underline">All alerts</RouterLink></template>
      <StateView :loading="alerts.loading.value" :error="alerts.error.value" :empty="!alerts.data.value?.items.length" empty-text="No open alerts" @retry="alerts.reload()">
        <ul class="divide-y divide-line">
          <li v-for="a in alerts.data.value?.items.slice(0, 6)" :key="a.id" class="flex items-start justify-between gap-3 py-2 text-sm">
            <div>
              <Badge :state="a.severity" class="mr-2" />{{ a.message }}
              <div class="text-xs text-muted">{{ a.kind }} · {{ relTime(a.created_at) }}</div>
            </div>
          </li>
        </ul>
      </StateView>
    </Card>
    <Card v-if="s.localMode" title="Get started" data-testid="get-started">
      <template #actions><span class="text-xs text-muted">{{ stepsLeft ? `${stepsLeft} of ${steps.length} left` : 'All done' }}</span></template>
      <ol class="divide-y divide-line">
        <li v-for="(x, n) in steps" :key="x.id" class="flex items-start gap-3 py-2.5 text-sm" :data-done="x.done">
          <span
            class="mt-0.5 grid h-6 w-6 shrink-0 place-items-center rounded-full border text-xs font-semibold"
            :class="x.done ? 'border-transparent bg-brand text-brand-fg' : 'border-line text-muted'"
            :aria-label="x.done ? 'done' : `step ${n + 1}`"
          >{{ x.done ? '✓' : n + 1 }}</span>
          <div class="min-w-0 flex-1">
            <div :class="x.done ? 'text-muted line-through' : 'font-medium'">{{ x.title }}</div>
            <div v-if="!x.done" class="text-xs text-muted">{{ x.text }}</div>
          </div>
          <RouterLink v-if="!x.done" :to="x.to" class="shrink-0 text-xs font-medium text-brand underline">Open</RouterLink>
        </li>
      </ol>
    </Card>
    <Card v-else title="Plan usage">
      <template #actions><RouterLink to="/usage" class="text-xs text-brand underline">Details</RouterLink></template>
      <StateView :loading="usage.loading.value" :error="usage.error.value" @retry="usage.reload()">
        <div v-if="usage.data.value" class="space-y-3 text-sm">
          <div
            v-for="row in [
              { k: 'Devices', cur: usage.data.value.current.devices, max: usage.data.value.limits.max_devices },
              { k: 'Workers', cur: usage.data.value.current.workers, max: usage.data.value.limits.max_workers },
              { k: 'Concurrent run devices', cur: usage.data.value.current.concurrent_runs, max: usage.data.value.limits.max_concurrent_runs },
            ]" :key="row.k"
          >
            <div class="flex justify-between"><span>{{ row.k }}</span><span class="text-muted">{{ row.cur }} / {{ row.max }}</span></div>
            <div class="mt-1 h-1.5 rounded bg-surface">
              <div class="h-1.5 rounded" :class="row.cur >= row.max ? 'bg-danger' : 'bg-brand'" :style="{ width: Math.min(100, (row.cur / Math.max(1, row.max)) * 100) + '%' }" />
            </div>
          </div>
          <p class="text-xs text-muted">Plan: {{ usage.data.value.limits.plan }}</p>
        </div>
      </StateView>
    </Card>
  </div>
</template>
