<script setup lang="ts">
import { ref } from 'vue'
import { api, qs } from '@/api/client'
import type { Page, RunSummary } from '@/api/types'
import { useResource } from '@/composables/useResource'
import { onTenantEvent } from '@/composables/events'
import { duration, relTime } from '@/lib/format'
import PageHeader from '@/components/ui/PageHeader.vue'
import Badge from '@/components/ui/Badge.vue'
import Button from '@/components/ui/Button.vue'
import StateView from '@/components/ui/StateView.vue'

const cursor = ref<string | null>(null)
const stack = ref<string[]>([])
const list = useResource(() => api.get<Page<RunSummary>>('/runs' + qs({ cursor: cursor.value, limit: 50 })), { pollMs: 4000 })
onTenantEvent((e) => {
  if (e.type.startsWith('run.')) void list.reload(true)
})
function next() {
  if (!list.data.value?.next_cursor) return
  stack.value.push(cursor.value ?? '')
  cursor.value = list.data.value.next_cursor
  void list.reload()
}
function prev() {
  cursor.value = stack.value.pop() || null
  void list.reload()
}
</script>

<template>
  <PageHeader title="Runs" description="Workflow executions. Each run pins an immutable workflow version." />
  <div class="overflow-x-auto rounded-lg border border-line bg-panel">
    <StateView :loading="list.loading.value" :error="list.error.value" :empty="!list.data.value?.items.length" empty-text="No runs yet" empty-hint="Publish a workflow and start a run." @retry="list.reload()">
      <table>
        <thead><tr><th>Run</th><th>Workflow</th><th>Status</th><th>Devices</th><th>Trigger</th><th>Started</th><th>Duration</th></tr></thead>
        <tbody>
          <tr v-for="r in list.data.value?.items" :key="r.id" class="hover:bg-surface">
            <td><RouterLink :to="`/runs/${r.id}`" class="font-mono text-xs text-brand hover:underline">{{ r.correlation_id }}</RouterLink></td>
            <td>{{ r.workflow_name }} <span class="text-xs text-muted">v{{ r.version }}</span></td>
            <td><Badge :state="r.status" /></td>
            <td class="text-xs">
              <span v-for="(n, st) in r.device_status ?? {}" :key="st" class="mr-2"><Badge :state="String(st)">{{ n }} {{ String(st).replace('_', ' ') }}</Badge></span>
            </td>
            <td class="text-xs text-muted">{{ r.trigger }}</td>
            <td class="text-xs text-muted">{{ relTime(r.started_at ?? r.created_at) }}</td>
            <td class="text-xs text-muted">{{ duration(r.started_at, r.finished_at) }}</td>
          </tr>
        </tbody>
      </table>
      <div class="flex justify-end gap-2 border-t border-line px-3 py-2">
        <Button size="sm" :disabled="!stack.length" @click="prev">Previous</Button>
        <Button size="sm" :disabled="!list.data.value?.next_cursor" @click="next">Next</Button>
      </div>
    </StateView>
  </div>
</template>
