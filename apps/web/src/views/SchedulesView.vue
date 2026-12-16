<script setup lang="ts">
import { ref, watch } from 'vue'
import { api } from '@/api/client'
import type { Schedule, WorkflowSummary } from '@/api/types'
import { useSession } from '@/stores/session'
import { useAction, useResource } from '@/composables/useResource'
import { toast } from '@/composables/toast'
import { dateTime, labelsToText, parseLabels, relTime } from '@/lib/format'
import { cronFor, describeCron, type Repeat } from '@/lib/schedule'
import PageHeader from '@/components/ui/PageHeader.vue'
import Button from '@/components/ui/Button.vue'
import Badge from '@/components/ui/Badge.vue'
import Modal from '@/components/ui/Modal.vue'
import StateView from '@/components/ui/StateView.vue'
import ErrorText from '@/components/ui/ErrorText.vue'

const s = useSession()
const list = useResource(() => api.get<{ items: (Schedule & { workflow_name: string })[] }>('/schedules'), { pollMs: 15000 })
const workflows = useResource(() => api.get<{ items: WorkflowSummary[] }>('/workflows'))
const show = ref(false)
const form = ref({ name: '', workflow_id: '', cron: '0 9 * * 1-5', timezone: Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC', labels: '', concurrency: 1 })
// "When" in plain terms; "custom" lets an expert type cron.
const when = ref<{ repeat: Repeat; time: string; weekday: number }>({ repeat: 'weekdays', time: '09:00', weekday: 1 })
watch(
  when,
  (w) => {
    if (w.repeat !== 'custom') form.value.cron = cronFor(w.repeat, w.time, w.weekday)
  },
  { deep: true },
)
const create = useAction(async () => {
  const l = parseLabels(form.value.labels)
  if (typeof l === 'string') throw new Error(l)
  await api.post('/schedules', { name: form.value.name, workflow_id: form.value.workflow_id, cron: form.value.cron, timezone: form.value.timezone, concurrency: form.value.concurrency, target: { labels: l }, enabled: true })
  show.value = false
  toast('Schedule created')
  await list.reload(true)
})
const toggle = useAction(async (sc: Schedule) => {
  await api.patch(`/schedules/${sc.id}`, { enabled: !sc.enabled })
  await list.reload(true)
})
const remove = useAction(async (sc: Schedule) => {
  if (!confirm(`Delete schedule ${sc.name}?`)) return
  await api.del(`/schedules/${sc.id}`)
  await list.reload(true)
})
</script>

<template>
  <PageHeader title="Schedules" description="Cron-triggered runs of published workflows. Missed fires are not backfilled; each fire time runs at most once.">
    <Button v-if="s.can('workflow.edit')" variant="primary" @click="show = true">New schedule</Button>
  </PageHeader>
  <ErrorText :error="toggle.error.value ?? remove.error.value" class="mb-2" />
  <div class="overflow-x-auto rounded-lg border border-line bg-panel">
    <StateView :loading="list.loading.value" :error="list.error.value" :empty="!list.data.value?.items.length" empty-text="No schedules" @retry="list.reload()">
      <table>
        <thead><tr><th>Name</th><th>Workflow</th><th>Cron</th><th>Target</th><th>Next</th><th>Last</th><th>Status</th><th></th></tr></thead>
        <tbody>
          <tr v-for="sc in list.data.value?.items" :key="sc.id">
            <td class="font-medium">{{ sc.name }}</td>
            <td>{{ sc.workflow_name }}</td>
            <td class="text-xs" :title="sc.cron">{{ describeCron(sc.cron) }} <span class="text-muted">{{ sc.timezone }}</span></td>
            <td class="text-xs text-muted">{{ sc.target.labels ? labelsToText(sc.target.labels) : `${sc.target.device_ids?.length ?? 0} device(s)` }}</td>
            <td class="text-xs" :title="dateTime(sc.next_run_at)">{{ sc.enabled ? relTime(sc.next_run_at) : '—' }}</td>
            <td class="text-xs text-muted">{{ relTime(sc.last_run_at) }}</td>
            <td><Badge :tone="sc.enabled ? 'ok' : 'muted'">{{ sc.enabled ? 'enabled' : 'paused' }}</Badge></td>
            <td class="whitespace-nowrap text-right">
              <template v-if="s.can('workflow.edit')">
                <Button size="sm" @click="toggle.run(sc)">{{ sc.enabled ? 'Pause' : 'Resume' }}</Button>
                <Button size="sm" variant="ghost" @click="remove.run(sc)">Delete</Button>
              </template>
            </td>
          </tr>
        </tbody>
      </table>
    </StateView>
  </div>
  <Modal :open="show" title="New schedule" @close="show = false">
    <form id="sch" class="space-y-3" @submit.prevent="create.run()">
      <div class="space-y-1"><label for="sc-name">Name</label><input id="sc-name" v-model="form.name" required class="w-full" /></div>
      <div class="space-y-1">
        <label for="sc-wf">Workflow (published)</label>
        <select id="sc-wf" v-model="form.workflow_id" required class="w-full">
          <option v-for="w in (workflows.data.value?.items ?? []).filter((x) => x.published_version)" :key="w.id" :value="w.id">{{ w.name }} (v{{ w.published_version }})</option>
        </select>
      </div>
      <div class="grid grid-cols-2 gap-2">
        <div class="space-y-1">
          <label for="sc-repeat">Repeat</label>
          <select id="sc-repeat" v-model="when.repeat" class="w-full">
            <option value="hourly">Every hour</option>
            <option value="daily">Every day</option>
            <option value="weekdays">Weekdays (Mon–Fri)</option>
            <option value="weekly">Once a week</option>
            <option value="custom">Custom (cron)</option>
          </select>
        </div>
        <div v-if="when.repeat === 'custom'" class="space-y-1"><label for="sc-cron">Cron (5 fields)</label><input id="sc-cron" v-model="form.cron" required class="w-full font-mono text-xs" /></div>
        <div v-else class="flex gap-2">
          <div v-if="when.repeat === 'weekly'" class="space-y-1">
            <label for="sc-day">Day</label>
            <select id="sc-day" v-model.number="when.weekday" class="w-full">
              <option v-for="(d, i) in ['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat']" :key="d" :value="i">{{ d }}</option>
            </select>
          </div>
          <div class="flex-1 space-y-1"><label for="sc-time">{{ when.repeat === 'hourly' ? 'Minute past' : 'Time' }}</label><input id="sc-time" v-model="when.time" type="time" required class="w-full" /></div>
        </div>
      </div>
      <div class="space-y-1"><label for="sc-tz">Time zone</label><input id="sc-tz" v-model="form.timezone" required class="w-full" /></div>
      <div class="space-y-1"><label for="sc-labels">Target labels</label><input id="sc-labels" v-model="form.labels" required placeholder="pool=nightly" class="w-full" /></div>
      <div class="space-y-1"><label for="sc-conc">Concurrency</label><input id="sc-conc" v-model.number="form.concurrency" type="number" min="1" max="100" class="w-24" /></div>
      <ErrorText :error="create.error.value" />
    </form>
    <template #footer><Button @click="show = false">Cancel</Button><Button type="submit" form="sch" variant="primary" :loading="create.busy.value">Create</Button></template>
  </Modal>
</template>
