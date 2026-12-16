<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { api } from '@/api/client'
import type { Device, DeviceConditions, Worker } from '@/api/types'
import { useAction } from '@/composables/useResource'
import { toast } from '@/composables/toast'
import Card from '@/components/ui/Card.vue'
import Button from '@/components/ui/Button.vue'
import ErrorText from '@/components/ui/ErrorText.vue'

/**
 * Puts a running device in test conditions: slow or no network, low battery, a GPS position, a rotated
 * screen. Only the conditions the device's engine can set are offered; all of them end when it stops.
 */
const props = defineProps<{ device: Device; canOperate: boolean }>()
const emit = defineEmits<{ changed: [] }>()

const supported = ref<string[] | null>(null)
async function loadSupport() {
  const w = await api.get<{ items: Worker[] }>('/workers').catch(() => null)
  const cap = w?.items.find((x) => x.id === props.device.worker_id)?.capabilities?.find((c) => c.engine === props.device.engine)
  supported.value = cap?.details?.conditions ?? []
}
watch(() => [props.device.worker_id, props.device.engine], loadSupport, { immediate: true })
const can = (c: string) => !!supported.value?.includes(c)

const cur = computed<DeviceConditions>(() => props.device.conditions ?? {})
const running = computed(() => props.device.state === 'running')
const f = reactive({ network: 'full', level: 15, charging: false, lat: 13.7563, lon: 100.5018 })

const NETWORKS: Record<string, string> = { full: 'Normal', lte: '4G (LTE)', '3g': '3G', edge: '2G (EDGE)', offline: 'Offline' }
const engineName = computed(() => ({ avd: 'Real Android (emulator)', redroid: 'Redroid', mock: 'the simulated engine', adb: 'a physical device' })[props.device.engine] ?? props.device.engine)

const apply = useAction(async (change: DeviceConditions, what: string) => {
  await api.post(`/devices/${props.device.id}/conditions`, change)
  toast(`${what} requested`)
  emit('changed')
})

const summary = computed(() => {
  const c = cur.value
  const out: string[] = []
  if (c.network && c.network !== 'full') out.push(NETWORKS[c.network])
  if (c.battery) out.push(`battery ${c.battery.level}%${c.battery.charging ? ' charging' : ''}`)
  if (c.location) out.push(`at ${c.location.lat.toFixed(4)}, ${c.location.lon.toFixed(4)}`)
  if (c.orientation) out.push(c.orientation)
  return out.join(' · ')
})
</script>

<template>
  <Card title="Conditions" subtitle="Test how apps behave on a slow network, low battery, another location or sideways" data-testid="conditions-card">
    <p v-if="!running" class="text-sm text-muted">Start the device to change its conditions. They end when it stops.</p>
    <p v-else-if="supported && !supported.length" class="text-sm text-muted">{{ engineName }} cannot change conditions.</p>
    <div v-else-if="supported" class="space-y-4 text-sm">
      <p class="text-xs" data-testid="conditions-now">Now: {{ summary || 'normal' }}</p>
      <fieldset :disabled="!props.canOperate || apply.busy.value" class="space-y-4">
        <div v-if="can('network')" class="flex flex-wrap items-end gap-2">
          <div class="space-y-1">
            <label for="c-net">Network</label>
            <select id="c-net" v-model="f.network" class="w-40"><option v-for="(t, k) in NETWORKS" :key="k" :value="k">{{ t }}</option></select>
          </div>
          <Button size="sm" @click="apply.run({ network: f.network as DeviceConditions['network'] }, 'Network change')">Apply</Button>
        </div>
        <div v-if="can('battery')" class="flex flex-wrap items-end gap-2">
          <div class="space-y-1">
            <label for="c-bat">Battery (%)</label>
            <input id="c-bat" v-model.number="f.level" type="number" min="0" max="100" class="w-24" />
          </div>
          <label class="flex items-center gap-1.5 pb-1.5"><input v-model="f.charging" type="checkbox" /> Charging</label>
          <Button size="sm" @click="apply.run({ battery: { level: f.level, charging: f.charging } }, 'Battery change')">Apply</Button>
          <Button v-if="cur.battery" size="sm" variant="ghost" @click="apply.run({ battery: { level: 0, charging: false, reset: true } }, 'Battery reset')">Real battery</Button>
        </div>
        <div v-if="can('location')" class="flex flex-wrap items-end gap-2">
          <div class="space-y-1"><label for="c-lat">Latitude</label><input id="c-lat" v-model.number="f.lat" type="number" step="any" min="-90" max="90" class="w-28" /></div>
          <div class="space-y-1"><label for="c-lon">Longitude</label><input id="c-lon" v-model.number="f.lon" type="number" step="any" min="-180" max="180" class="w-28" /></div>
          <Button size="sm" @click="apply.run({ location: { lat: f.lat, lon: f.lon } }, 'Location change')">Apply</Button>
        </div>
        <div v-if="can('orientation')" class="flex flex-wrap items-center gap-2">
          <span>Screen</span>
          <Button size="sm" :variant="cur.orientation === 'portrait' ? 'primary' : undefined" @click="apply.run({ orientation: 'portrait' }, 'Rotation')">Portrait</Button>
          <Button size="sm" :variant="cur.orientation === 'landscape' ? 'primary' : undefined" @click="apply.run({ orientation: 'landscape' }, 'Rotation')">Landscape</Button>
        </div>
        <p v-if="supported.length < 4" class="text-xs text-muted">
          {{ engineName }} cannot set: {{ ['network', 'battery', 'location', 'orientation'].filter((c) => !can(c)).join(', ') }}.
        </p>
      </fieldset>
      <ErrorText :error="apply.error.value" />
    </div>
  </Card>
</template>
