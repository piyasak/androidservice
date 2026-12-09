<script setup lang="ts">
import { computed } from 'vue'
import { api } from '@/api/client'
import type { Alert, MetricsSummary, Usage, Worker } from '@/api/types'
import { useResource } from '@/composables/useResource'
import { onTenantEvent } from '@/composables/events'
import { relTime } from '@/lib/format'
import PageHeader from '@/components/ui/PageHeader.vue'
import Card from '@/components/ui/Card.vue'
import Badge from '@/components/ui/Badge.vue'
import StateView from '@/components/ui/StateView.vue'

const summary = useResource(() => api.get<MetricsSummary>('/metrics/summary'), { pollMs: 10000 })
const usage = useResource(() => api.get<Usage>('/usage'), { pollMs: 30000 })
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
</script>

<template>
  <PageHeader title="Overview" description="Fleet health, capacity and recent automation activity." />
  <StateView :loading="summary.loading.value" :error="summary.error.value" @retry="summary.reload()">
    <div v-if="summary.data.value" class="grid grid-cols-2 gap-3 lg:grid-cols-4">
      <div class="rounded-lg border border-line bg-panel p-4">
        <div class="text-xs text-muted">Devices</div>
        <div class="mt-1 text-2xl font-semibold">{{ total(summary.data.value.devices_by_state) }}</div>
        <div class="mt-1 text-xs text-muted">{{ summary.data.value.devices_by_state.running ?? 0 }} running · {{ summary.data.value.mock_devices }} mock · {{ summary.data.value.real_devices }} real</div>
      </div>
      <div class="rounded-lg border border-line bg-panel p-4">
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
        <div class="text-xs text-muted">Device start latency (7d)</div>
        <div class="mt-1 text-2xl font-semibold">{{ sec(summary.data.value.start_latency.p50_s) }}</div>
        <div class="mt-1 text-xs text-muted">
          p95 {{ sec(summary.data.value.start_latency.p95_s) }} · p99 {{ sec(summary.data.value.start_latency.p99_s) }} · n={{ summary.data.value.start_latency.samples }}
        </div>
      </div>
    </div>
  </StateView>
  <p v-if="anySimulated" class="mt-3 rounded-md border border-fuchsia-500/30 bg-fuchsia-500/5 px-3 py-2 text-xs text-fuchsia-700 dark:text-fuchsia-300">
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
    <Card title="Plan usage">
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
