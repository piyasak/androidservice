<script setup lang="ts">
import { ref } from 'vue'
import { api, qs } from '@/api/client'
import type { Alert } from '@/api/types'
import { useSession } from '@/stores/session'
import { useAction, useResource } from '@/composables/useResource'
import { dateTime, relTime } from '@/lib/format'
import PageHeader from '@/components/ui/PageHeader.vue'
import Button from '@/components/ui/Button.vue'
import Badge from '@/components/ui/Badge.vue'
import StateView from '@/components/ui/StateView.vue'
import ErrorText from '@/components/ui/ErrorText.vue'

const s = useSession()
const status = ref('open')
const list = useResource(() => api.get<{ items: Alert[] }>('/alerts' + qs({ status: status.value })), { pollMs: 10000 })
const act = useAction(async (a: Alert, action: 'ack' | 'resolve') => {
  await api.post(`/alerts/${a.id}/${action}`)
  await list.reload(true)
})
function link(a: Alert): string | null {
  if (a.subject_type === 'device') return `/devices/${a.subject_id}`
  if (a.subject_type === 'run') return `/runs/${a.subject_id}`
  if (a.subject_type === 'worker') return '/workers'
  return null
}
</script>

<template>
  <PageHeader title="Alerts" description="Worker loss, quarantines, failed runs, pending approvals and schedule errors.">
    <label for="al-status" class="sr-only">Status</label>
    <select id="al-status" v-model="status" @change="list.reload()">
      <option value="open">Open</option>
      <option value="acknowledged">Acknowledged</option>
      <option value="resolved">Resolved</option>
      <option value="">All</option>
    </select>
  </PageHeader>
  <ErrorText :error="act.error.value" class="mb-2" />
  <div class="overflow-x-auto rounded-lg border border-line bg-panel">
    <StateView :loading="list.loading.value" :error="list.error.value" :empty="!list.data.value?.items.length" empty-text="No alerts" @retry="list.reload()">
      <table>
        <thead><tr><th>Severity</th><th>Alert</th><th>Status</th><th>Raised</th><th></th></tr></thead>
        <tbody>
          <tr v-for="a in list.data.value?.items" :key="a.id">
            <td><Badge :state="a.severity" /></td>
            <td>
              <RouterLink v-if="link(a)" :to="link(a)!" class="hover:underline">{{ a.message }}</RouterLink>
              <span v-else>{{ a.message }}</span>
              <div class="font-mono text-xs text-muted">{{ a.kind }}</div>
            </td>
            <td><Badge :state="a.status" /></td>
            <td class="text-xs text-muted" :title="dateTime(a.created_at)">{{ relTime(a.created_at) }}</td>
            <td class="whitespace-nowrap text-right">
              <template v-if="s.can('alert.manage')">
                <Button v-if="a.status === 'open'" size="sm" @click="act.run(a, 'ack')">Acknowledge</Button>
                <Button v-if="a.status !== 'resolved'" size="sm" variant="ghost" @click="act.run(a, 'resolve')">Resolve</Button>
              </template>
            </td>
          </tr>
        </tbody>
      </table>
    </StateView>
  </div>
</template>
