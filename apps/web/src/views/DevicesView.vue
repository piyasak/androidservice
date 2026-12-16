<script setup lang="ts">
import { computed, ref } from 'vue'
import { useRouter } from 'vue-router'
import { api, qs } from '@/api/client'
import type { Device, Page } from '@/api/types'
import { useSession } from '@/stores/session'
import { androidSetup, setupSkipped, skipSetup } from '@/api/desktop'
import { useResource } from '@/composables/useResource'
import { onTenantEvent } from '@/composables/events'
import { toast } from '@/composables/toast'
import { labelsToText, relTime } from '@/lib/format'
import { canStart, canStop } from '@/lib/state'
import PageHeader from '@/components/ui/PageHeader.vue'
import Button from '@/components/ui/Button.vue'
import Badge from '@/components/ui/Badge.vue'
import MockBadge from '@/components/ui/MockBadge.vue'
import StateView from '@/components/ui/StateView.vue'
import CreateDeviceDialog from '@/components/devices/CreateDeviceDialog.vue'

const s = useSession()
const router = useRouter()
const state = ref('')
const label = ref('')
const search = ref('')
const cursor = ref<string | null>(null)
const cursors = ref<string[]>([])
const showCreate = ref(false)
// Desktop: after the first launch, a missing Android SDK is a banner here rather than a full-page prompt.
const showSetupBanner = ref(false)
if (s.localMode && !setupSkipped()) {
  androidSetup
    .status()
    .then((st) => (showSetupBanner.value = st.state === 'needs_setup' || st.state === 'unavailable'))
    .catch(() => {}) // no banner when the check fails: it is only a reminder
}
function hideSetupBanner() {
  skipSetup()
  showSetupBanner.value = false
}
// An empty list means "nothing yet" unless a filter is narrowing it.
const filtered = computed(() => !!(state.value || label.value || search.value))
function clearFilters() {
  state.value = ''
  label.value = ''
  search.value = ''
  void list.reload()
}
const emptyHint = computed(() => {
  if (filtered.value) return 'Try other filters, or clear them to see every device.'
  if (!s.can('device.manage')) return 'Ask an admin to create devices.'
  return s.localMode ? 'A device is a virtual Android phone or tablet on this computer.' : 'Create a device. It is placed on an online worker.'
})
const selected = ref<Set<string>>(new Set())
const busy = ref(false)

const list = useResource(
  () => api.get<Page<Device>>('/devices' + qs({ state: state.value, label: label.value.includes('=') ? label.value : '', q: search.value, cursor: cursor.value, limit: 50 })),
  { pollMs: 5000 },
)
onTenantEvent((e) => {
  if (e.type.startsWith('device.')) void list.reload(true)
})

function applyFilters() {
  cursor.value = null
  cursors.value = []
  void list.reload()
}
function nextPage() {
  if (!list.data.value?.next_cursor) return
  cursors.value.push(cursor.value ?? '')
  cursor.value = list.data.value.next_cursor
  void list.reload()
}
function prevPage() {
  cursor.value = cursors.value.pop() || null
  void list.reload()
}

const devices = computed(() => list.data.value?.items ?? [])
const allSelected = computed(() => devices.value.length > 0 && devices.value.every((d) => selected.value.has(d.id)))
function toggleAll() {
  selected.value = allSelected.value ? new Set() : new Set(devices.value.map((d) => d.id))
}
function toggle(id: string) {
  const next = new Set(selected.value)
  if (next.has(id)) next.delete(id)
  else next.add(id)
  selected.value = next
}

async function bulk(action: 'start' | 'stop' | 'restart') {
  busy.value = true
  const ids = [...selected.value]
  const results = await Promise.allSettled(ids.map((id) => api.post(`/devices/${id}/actions`, { action })))
  const failed = results.filter((r) => r.status === 'rejected').length
  toast(failed ? `${action}: ${ids.length - failed} accepted, ${failed} refused` : `${action} requested for ${ids.length} device(s)`, failed ? 'error' : 'info')
  busy.value = false
  selected.value = new Set()
  void list.reload(true)
}

function created(d: Device) {
  showCreate.value = false
  toast(`Device ${d.name} is being created`)
  void router.push(`/devices/${d.id}`)
}
</script>

<template>
  <PageHeader title="Devices" description="Android devices across your workers. Mock devices are simulated.">
    <Button v-if="s.can('device.manage')" variant="primary" @click="showCreate = true">Create device</Button>
  </PageHeader>

  <div v-if="showSetupBanner" class="mb-3 flex flex-wrap items-center gap-3 rounded-md border border-line bg-surface px-3 py-2 text-sm" data-testid="setup-banner">
    <span class="flex-1">Real Android is not set up on this computer yet, so new devices are simulated.</span>
    <RouterLink to="/setup/android" class="font-medium text-brand hover:underline">Set up real Android</RouterLink>
    <button class="text-muted hover:text-fg" @click="hideSetupBanner">Not now</button>
  </div>

  <form class="mb-3 flex flex-wrap items-end gap-2" @submit.prevent="applyFilters">
    <div class="space-y-1">
      <label for="f-q" class="text-xs">Search</label>
      <input id="f-q" v-model="search" placeholder="name" class="w-40" />
    </div>
    <div class="space-y-1">
      <label for="f-state" class="text-xs">State</label>
      <select id="f-state" v-model="state" class="w-36" @change="applyFilters">
        <option value="">Any</option>
        <option v-for="st in ['running', 'stopped', 'starting', 'stopping', 'error', 'unknown', 'pending', 'provisioning']" :key="st" :value="st">{{ st }}</option>
      </select>
    </div>
    <div class="space-y-1">
      <label for="f-label" class="text-xs">Label</label>
      <input id="f-label" v-model="label" placeholder="pool=qa" class="w-36" />
    </div>
    <Button type="submit" size="sm">Apply</Button>
    <div v-if="selected.size && s.can('device.operate')" class="ml-auto flex items-center gap-2 text-sm">
      <span class="text-muted">{{ selected.size }} selected</span>
      <Button size="sm" :loading="busy" @click="bulk('start')">Start</Button>
      <Button size="sm" :loading="busy" @click="bulk('stop')">Stop</Button>
      <Button size="sm" :loading="busy" @click="bulk('restart')">Restart</Button>
    </div>
  </form>

  <div class="overflow-x-auto rounded-lg border border-line bg-panel">
    <StateView
      :loading="list.loading.value"
      :error="list.error.value"
      :empty="!devices.length"
      :empty-text="filtered ? 'No devices match these filters' : 'No devices yet'"
      :empty-hint="emptyHint"
      @retry="list.reload()"
    >
      <template #empty-action>
        <Button v-if="filtered" size="sm" @click="clearFilters">Clear filters</Button>
        <Button v-else-if="s.can('device.manage')" variant="primary" @click="showCreate = true">Create your first device</Button>
      </template>
      <table>
        <thead>
          <tr>
            <th class="w-8"><input type="checkbox" :checked="allSelected" aria-label="Select all" @change="toggleAll" /></th>
            <th>Name</th>
            <th>State</th>
            <th>Worker</th>
            <th>Profile / image</th>
            <th>Labels</th>
            <th>Changed</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="d in devices" :key="d.id" class="hover:bg-surface">
            <td><input type="checkbox" :checked="selected.has(d.id)" :aria-label="`Select ${d.name}`" @change="toggle(d.id)" /></td>
            <td>
              <RouterLink :to="`/devices/${d.id}`" class="font-medium text-brand hover:underline">{{ d.name }}</RouterLink>
              <MockBadge v-if="d.is_mock" class="ml-1.5" />
              <div class="text-xs text-muted">{{ d.engine }}</div>
            </td>
            <td>
              <Badge :state="d.state" />
              <Badge v-if="d.quarantined" tone="danger" class="ml-1">quarantined</Badge>
              <span v-if="d.desired_state !== d.state && !['deleted'].includes(d.desired_state)" class="ml-1 text-xs text-muted">→ {{ d.desired_state }}</span>
              <div v-if="d.last_error" class="mt-0.5 max-w-56 truncate text-xs text-danger" :title="d.last_error">{{ d.last_error }}</div>
            </td>
            <td>
              <span>{{ d.worker_name ?? '—' }}</span>
              <Badge v-if="d.worker_status && d.worker_status !== 'online'" :state="d.worker_status" class="ml-1" />
            </td>
            <td class="text-xs">{{ d.profile_name }}<br /><span class="text-muted">{{ d.image_name }}</span></td>
            <td class="max-w-48 text-xs text-muted">{{ labelsToText(d.labels) || '—' }}</td>
            <td class="whitespace-nowrap text-xs text-muted">{{ relTime(d.state_changed_at) }}</td>
          </tr>
        </tbody>
      </table>
      <div class="flex items-center justify-between border-t border-line px-3 py-2 text-xs text-muted">
        <span>{{ devices.length }} shown · {{ devices.filter((d) => canStart(d)).length }} startable · {{ devices.filter((d) => canStop(d)).length }} stoppable</span>
        <div class="flex gap-2">
          <Button size="sm" :disabled="!cursors.length" @click="prevPage">Previous</Button>
          <Button size="sm" :disabled="!list.data.value?.next_cursor" @click="nextPage">Next</Button>
        </div>
      </div>
    </StateView>
  </div>
  <CreateDeviceDialog :open="showCreate" @close="showCreate = false" @created="created" />
</template>
