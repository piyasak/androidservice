<script setup lang="ts">
import { computed, ref } from 'vue'
import { api } from '@/api/client'
import type { Limits, Usage } from '@/api/types'
import { useSession } from '@/stores/session'
import { useAction, useResource } from '@/composables/useResource'
import { toast } from '@/composables/toast'
import { dateTime } from '@/lib/format'
import PageHeader from '@/components/ui/PageHeader.vue'
import Card from '@/components/ui/Card.vue'
import Button from '@/components/ui/Button.vue'
import Badge from '@/components/ui/Badge.vue'
import StateView from '@/components/ui/StateView.vue'
import ErrorText from '@/components/ui/ErrorText.vue'

interface EntItem {
  id: string
  plan: string
  key_id: string
  valid_from: string
  valid_until: string
  revoked_at: string | null
  created_at: string
}

const s = useSession()
const usage = useResource(() => api.get<Usage>('/usage'), { pollMs: 30000 })
const ents = useResource(() => api.get<{ effective: Limits; items: EntItem[]; trusted_key_ids: string[] }>('/entitlements'))

// Daily device-minutes for the last 30 days as a small bar series.
const series = computed(() => {
  const recs = (usage.data.value?.records ?? []).filter((r) => r.metric === 'device_minutes')
  const max = Math.max(1, ...recs.map((r) => r.quantity))
  return recs.map((r) => ({ day: r.period_start.slice(0, 10), v: r.quantity, pct: (r.quantity / max) * 100 }))
})
const peak = computed(() => Math.max(0, ...(usage.data.value?.records ?? []).filter((r) => r.metric === 'peak_devices').map((r) => r.quantity)))

const licenseText = ref('')
const upload = useAction(async () => {
  let body: unknown
  try {
    body = JSON.parse(licenseText.value)
  } catch {
    throw new Error('paste the signed entitlement JSON ({"key_id","payload","signature"})')
  }
  await api.post('/entitlements', body)
  licenseText.value = ''
  toast('Entitlement installed')
  await Promise.all([ents.reload(true), usage.reload(true)])
})
const now = Date.now()
</script>

<template>
  <PageHeader title="Usage & plan" description="Metered usage and the signed entitlement that sets your limits." />
  <div class="grid gap-4 lg:grid-cols-2">
    <Card title="Current usage">
      <StateView :loading="usage.loading.value" :error="usage.error.value" @retry="usage.reload()">
        <div v-if="usage.data.value" class="space-y-3 text-sm">
          <div
            v-for="row in [
              { k: 'Devices', cur: usage.data.value.current.devices, max: usage.data.value.limits.max_devices },
              { k: 'Workers', cur: usage.data.value.current.workers, max: usage.data.value.limits.max_workers },
              { k: 'Concurrent run devices', cur: usage.data.value.current.concurrent_runs, max: usage.data.value.limits.max_concurrent_runs },
            ]" :key="row.k"
          >
            <div class="flex justify-between"><span>{{ row.k }}</span><span>{{ row.cur }} / {{ row.max }}</span></div>
            <div class="mt-1 h-1.5 rounded bg-surface"><div class="h-1.5 rounded" :class="row.cur >= row.max ? 'bg-danger' : 'bg-brand'" :style="{ width: Math.min(100, (row.cur / Math.max(1, row.max)) * 100) + '%' }" /></div>
          </div>
          <p class="text-xs text-muted">{{ usage.data.value.billing }}</p>
        </div>
      </StateView>
    </Card>
    <Card title="Device minutes (30 days)" :subtitle="`Peak concurrent devices: ${peak}`">
      <StateView :empty="!series.length" empty-text="No usage recorded yet" empty-hint="Usage is aggregated every minute while devices run.">
        <div class="flex h-32 items-end gap-0.5" role="img" :aria-label="`Device minutes per day, ${series.length} days`">
          <div v-for="b in series" :key="b.day" class="flex-1 rounded-t bg-brand/70" :style="{ height: Math.max(2, b.pct) + '%' }" :title="`${b.day}: ${b.v} device-minutes`" />
        </div>
        <div class="mt-1 flex justify-between text-[10px] text-muted"><span>{{ series[0]?.day }}</span><span>{{ series[series.length - 1]?.day }}</span></div>
      </StateView>
    </Card>
    <Card title="Entitlements" subtitle="Ed25519-signed licence files bound to this tenant. Without one, Community limits apply." class="lg:col-span-2">
      <StateView :loading="ents.loading.value" :error="ents.error.value" @retry="ents.reload()">
        <template v-if="ents.data.value">
          <p class="mb-3 text-sm">
            Effective plan <b>{{ ents.data.value.effective.plan }}</b>: {{ ents.data.value.effective.max_devices }} devices, {{ ents.data.value.effective.max_concurrent_runs }} concurrent run devices,
            {{ ents.data.value.effective.max_workers }} workers.
          </p>
          <table v-if="ents.data.value.items.length">
            <thead><tr><th>Plan</th><th>Key</th><th>Valid</th><th>Status</th></tr></thead>
            <tbody>
              <tr v-for="e in ents.data.value.items" :key="e.id">
                <td>{{ e.plan }}</td><td class="font-mono text-xs">{{ e.key_id }}</td>
                <td class="text-xs">{{ dateTime(e.valid_from) }} → {{ dateTime(e.valid_until) }}</td>
                <td>
                  <Badge v-if="e.revoked_at" tone="danger">revoked</Badge>
                  <Badge v-else-if="new Date(e.valid_until).getTime() < now" tone="muted">expired</Badge>
                  <Badge v-else tone="ok">active</Badge>
                </td>
              </tr>
            </tbody>
          </table>
          <p v-if="!ents.data.value.trusted_key_ids.length" class="mt-2 text-xs text-warn">No entitlement public keys are configured on this server (ENTITLEMENT_PUBLIC_KEYS).</p>
          <form v-if="s.can('billing.manage')" class="mt-4 space-y-2" @submit.prevent="upload.run()">
            <label for="lic">Install a signed entitlement</label>
            <textarea id="lic" v-model="licenseText" rows="4" class="w-full font-mono text-xs" placeholder="{&quot;key_id&quot;:&quot;…&quot;,&quot;payload&quot;:&quot;…&quot;,&quot;signature&quot;:&quot;…&quot;}" />
            <ErrorText :error="upload.error.value" />
            <Button type="submit" variant="primary" :loading="upload.busy.value" :disabled="!licenseText">Install</Button>
          </form>
        </template>
      </StateView>
    </Card>
  </div>
</template>
