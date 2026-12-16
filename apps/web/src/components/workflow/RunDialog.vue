<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { api } from '@/api/client'
import type { Device, GraphInput, Page } from '@/api/types'
import { parseLabels } from '@/lib/format'
import Modal from '@/components/ui/Modal.vue'
import Button from '@/components/ui/Button.vue'
import ErrorText from '@/components/ui/ErrorText.vue'
import MockBadge from '@/components/ui/MockBadge.vue'
import Badge from '@/components/ui/Badge.vue'

const props = defineProps<{ open: boolean; workflowId: string; version: number | null; inputs: GraphInput[] }>()
const emit = defineEmits<{ close: [] }>()
const router = useRouter()
const devices = ref<Device[]>([])
const targetMode = ref<'devices' | 'labels'>('devices')
const picked = ref<Set<string>>(new Set())
const labels = ref('')
const concurrency = ref(1)
const values = reactive<Record<string, string>>({})
const busy = ref(false)
const error = ref<unknown>(null)
let key = ''

watch(
  () => props.open,
  async (open) => {
    if (!open) return
    key = crypto.randomUUID?.() ?? String(Date.now())
    error.value = null
    for (const i of props.inputs) values[i.name] = i.default === undefined || i.default === null ? '' : String(i.default)
    try {
      devices.value = (await api.get<Page<Device>>('/devices?limit=200')).items
      // With one device, or one running device, it is the obvious target: pick it.
      const running = usable.value.filter((d) => d.state === 'running')
      const only = usable.value.length === 1 ? usable.value : running.length === 1 ? running : []
      picked.value = new Set(only.map((d) => d.id))
    } catch (e) {
      error.value = e
    }
  },
)

const usable = computed(() => devices.value.filter((d) => !d.quarantined))
// Why Start run is not possible yet ('' when it is).
const notReady = computed(() => {
  if (targetMode.value === 'devices') return picked.value.size ? '' : usable.value.length ? 'Pick at least one device.' : 'Create a device first.'
  return labels.value.trim() ? '' : 'Enter at least one label.'
})
function toggle(id: string) {
  const n = new Set(picked.value)
  if (n.has(id)) n.delete(id)
  else n.add(id)
  picked.value = n
}

function coerce(i: GraphInput, v: string): unknown {
  if (v === '') return undefined
  if (i.type === 'number') return Number(v)
  if (i.type === 'bool') return v === 'true'
  return v
}

async function submit() {
  const target: Record<string, unknown> = {}
  if (targetMode.value === 'devices') {
    if (!picked.value.size) return (error.value = 'pick at least one device')
    target.device_ids = [...picked.value]
  } else {
    const l = parseLabels(labels.value)
    if (typeof l === 'string') return (error.value = l)
    if (!Object.keys(l).length) return (error.value = 'enter at least one label')
    target.labels = l
  }
  const inputs: Record<string, unknown> = {}
  for (const i of props.inputs) {
    const v = coerce(i, values[i.name] ?? '')
    if (v !== undefined) inputs[i.name] = v
  }
  busy.value = true
  error.value = null
  try {
    const out = await api.post<{ run_id: string }>('/runs', { workflow_id: props.workflowId, version: props.version ?? undefined, target, concurrency: concurrency.value, inputs }, { idempotencyKey: key })
    emit('close')
    await router.push(`/runs/${out.run_id}`)
  } catch (e) {
    error.value = e
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <Modal :open="props.open" :title="`Run workflow${props.version ? ' v' + props.version : ''}`" wide @close="emit('close')">
    <div class="flex gap-4 text-sm">
      <label class="flex items-center gap-1 font-normal"><input v-model="targetMode" type="radio" value="devices" /> Pick devices</label>
      <label class="flex items-center gap-1 font-normal"><input v-model="targetMode" type="radio" value="labels" /> Match labels</label>
    </div>
    <div v-if="targetMode === 'devices'" class="max-h-60 overflow-auto rounded border border-line">
      <table>
        <tbody>
          <tr v-for="d in usable" :key="d.id" class="cursor-pointer hover:bg-surface" @click="toggle(d.id)">
            <td class="w-8"><input type="checkbox" :checked="picked.has(d.id)" :aria-label="`Select ${d.name}`" @click.stop="toggle(d.id)" /></td>
            <td>{{ d.name }} <MockBadge v-if="d.is_mock" class="ml-1" /></td>
            <td><Badge :state="d.state" /></td>
            <td class="text-xs text-muted">{{ Object.entries(d.labels ?? {}).map(([k, v]) => `${k}=${v}`).join(', ') }}</td>
          </tr>
          <tr v-if="!usable.length"><td class="text-muted">No devices available.</td></tr>
        </tbody>
      </table>
    </div>
    <div v-else class="space-y-1">
      <label for="run-labels">Labels (all must match)</label>
      <input id="run-labels" v-model="labels" class="w-full" placeholder="pool=qa" />
    </div>
    <div class="flex items-center gap-2">
      <label for="run-conc">Concurrency</label>
      <input id="run-conc" v-model.number="concurrency" type="number" min="1" max="100" class="w-20" />
      <span class="text-xs text-muted">Devices run in parallel up to this number and your plan's limit. Each device is leased exclusively.</span>
    </div>
    <div v-if="props.inputs.length" class="space-y-2 border-t border-line pt-3">
      <div class="text-sm font-medium">Inputs</div>
      <div v-for="i in props.inputs" :key="i.name" class="flex items-center gap-2">
        <label :for="`in-${i.name}`" class="w-40 font-mono text-xs">{{ i.name }}<span v-if="i.required" class="text-danger">*</span></label>
        <input :id="`in-${i.name}`" v-model="values[i.name]" class="flex-1" :placeholder="i.type" />
      </div>
      <p class="text-xs text-muted">Never put passwords here; use a type_secret step with a stored secret.</p>
    </div>
    <ErrorText :error="error" />
    <template #footer>
      <span v-if="notReady" class="mr-auto text-xs text-muted" data-testid="run-not-ready">{{ notReady }}</span>
      <Button @click="emit('close')">Cancel</Button>
      <Button variant="primary" :loading="busy" :disabled="!!notReady" @click="submit">Start run</Button>
    </template>
  </Modal>
</template>
