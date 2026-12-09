<script setup lang="ts">
import { ref } from 'vue'
import { api, qs } from '@/api/client'
import type { AuditEvent, Page } from '@/api/types'
import { useResource } from '@/composables/useResource'
import { dateTime } from '@/lib/format'
import PageHeader from '@/components/ui/PageHeader.vue'
import Button from '@/components/ui/Button.vue'
import Badge from '@/components/ui/Badge.vue'
import StateView from '@/components/ui/StateView.vue'

const action = ref('')
const outcome = ref('')
const cursor = ref<string | null>(null)
const stack = ref<string[]>([])
const list = useResource(() => api.get<Page<AuditEvent>>('/audit' + qs({ action: action.value, outcome: outcome.value, cursor: cursor.value, limit: 50 })))
function apply() {
  cursor.value = null
  stack.value = []
  void list.reload()
}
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
  <PageHeader title="Audit log" description="Append-only record of security-relevant actions, including denials. Secret values are never logged." />
  <form class="mb-3 flex flex-wrap items-end gap-2" @submit.prevent="apply">
    <div class="space-y-1"><label for="au-action" class="text-xs">Action prefix</label><input id="au-action" v-model="action" placeholder="device." class="w-44" /></div>
    <div class="space-y-1">
      <label for="au-outcome" class="text-xs">Outcome</label>
      <select id="au-outcome" v-model="outcome" class="w-32"><option value="">Any</option><option>success</option><option>denied</option><option>failure</option></select>
    </div>
    <Button type="submit" size="sm">Apply</Button>
  </form>
  <div class="overflow-x-auto rounded-lg border border-line bg-panel">
    <StateView :loading="list.loading.value" :error="list.error.value" :empty="!list.data.value?.items.length" empty-text="No matching events" @retry="list.reload()">
      <table>
        <thead><tr><th>Time</th><th>Actor</th><th>Action</th><th>Target</th><th>Outcome</th><th>Details</th></tr></thead>
        <tbody>
          <tr v-for="e in list.data.value?.items" :key="e.id">
            <td class="whitespace-nowrap text-xs">{{ dateTime(e.created_at) }}</td>
            <td class="text-xs">{{ e.actor_label }} <span class="text-muted">({{ e.actor_type }})</span></td>
            <td class="font-mono text-xs">{{ e.action }}</td>
            <td class="font-mono text-xs text-muted">{{ e.target_type }} {{ e.target_id.slice(0, 8) }}</td>
            <td><Badge :tone="e.outcome === 'success' ? 'ok' : e.outcome === 'denied' ? 'warn' : 'danger'">{{ e.outcome }}</Badge></td>
            <td class="max-w-md break-all font-mono text-[11px] text-muted">{{ e.metadata && Object.keys(e.metadata).length ? JSON.stringify(e.metadata) : '' }} <span v-if="e.request_id">req {{ e.request_id.slice(0, 8) }}</span></td>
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
