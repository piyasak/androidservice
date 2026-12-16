<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { api } from '@/api/client'
import type { HardwarePreset, Peripherals, Profile, Worker } from '@/api/types'
import { fitByEngine, peripheralsNotApplied, samePeripherals } from '@/lib/availability'
import { useSession } from '@/stores/session'
import Modal from '@/components/ui/Modal.vue'
import Button from '@/components/ui/Button.vue'
import ErrorText from '@/components/ui/ErrorText.vue'

/**
 * Create, edit or duplicate a hardware template. "new" may start from a built-in preset; "duplicate" copies
 * a template under a new name; "edit" changes one in place (devices already made from it keep their hardware).
 */
const props = defineProps<{ open: boolean; mode: 'new' | 'edit' | 'duplicate'; source?: Profile | null; presets: HardwarePreset[] }>()
const emit = defineEmits<{ close: []; saved: [Profile] }>()
const s = useSession()

const f = reactive({ preset: '', name: '', cpu_cores: 4, ram_mb: 4096, disk_gb: 16, width: 1080, height: 2400, dpi: 420, abi: 'x86_64' })
// Peripherals: what the device has and how its screen behaves. null keeps each engine's defaults.
const hwOn = ref(true)
const per = reactive<Peripherals>(defaultPeripherals())
function defaultPeripherals(): Peripherals {
  return { camera_back: 'emulated', camera_front: 'emulated', sensors: ['accelerometer', 'gyroscope', 'proximity', 'magnetometer', 'light'], gps: true, battery: true, audio: true, keyboard: false, orientation: 'portrait', navigation: 'gestures', cutout: 'punch_hole', refresh_hz: 90 }
}
function copyPeripherals(from: Peripherals | null | undefined) {
  hwOn.value = !!from
  Object.assign(per, from ? { ...from, sensors: [...(from.sensors ?? [])] } : defaultPeripherals())
}
const SENSORS = ['accelerometer', 'gyroscope', 'proximity', 'magnetometer', 'light', 'pressure', 'humidity', 'temperature']
const CUTOUTS: Record<Peripherals['cutout'], string> = { none: 'None', notch: 'Notch', punch_hole: 'Punch hole', tall: 'Tall notch' }
const workers = ref<Worker[] | null>(null)
const busy = ref(false)
const error = ref<unknown>(null)

const hw = ['cpu_cores', 'ram_mb', 'disk_gb', 'width', 'height', 'dpi'] as const
function copyHardware(from: Pick<Profile, (typeof hw)[number]>) {
  for (const k of hw) f[k] = from[k]
}

watch(
  () => props.open,
  async (open) => {
    if (!open) return
    error.value = null
    const src = props.source
    if (src && props.mode !== 'new') {
      copyHardware(src)
      copyPeripherals(src.hardware)
      f.abi = src.abi
      f.preset = src.preset ?? ''
      f.name = props.mode === 'edit' ? src.name : `${src.name}-copy`
    } else {
      Object.assign(f, { preset: '', name: '' })
      const mid = props.presets.find((p) => p.id === 'phone-mid')
      if (mid) copyHardware(mid)
      copyPeripherals(mid?.peripherals ?? null)
    }
    const w = await api.get<{ items: Worker[] }>('/workers').catch(() => null)
    workers.value = w?.items ?? null
    if (props.mode === 'new') {
      // New templates default to the ABI the workers run natively (in the desktop app, this computer's CPU).
      const arch = workers.value?.find((x) => x.status === 'online')?.arch
      if (arch === 'arm64') f.abi = 'arm64-v8a'
      else if (arch === 'amd64') f.abi = 'x86_64'
    }
  },
)

const selectedPreset = computed(() => props.presets.find((p) => p.id === f.preset))
// Choosing a class fills in its hardware (and its id as the name, unless one was typed).
function applyPreset() {
  const p = selectedPreset.value
  if (!p) return
  if (!f.name || props.presets.some((x) => x.id === f.name)) f.name = p.id
  copyHardware(p)
  copyPeripherals(p.peripherals)
}
const hardwareBody = computed<Peripherals | null>(() => (hwOn.value ? { ...per, sensors: SENSORS.filter((x) => per.sensors.includes(x)) } : null))
const changedFromPreset = computed(
  () => !!selectedPreset.value && (hw.some((k) => f[k] !== selectedPreset.value![k]) || !samePeripherals(hardwareBody.value, selectedPreset.value.peripherals)),
)
// Which engines here would leave some of the peripherals out (they still make the device).
const notApplied = computed(() => (hwOn.value ? peripheralsNotApplied(f.abi, workers.value).filter((x) => x.missing.length) : []))

// Live check of the values against what each engine here can give.
const fits = computed(() => fitByEngine(f, workers.value))
const engineName = (e: string) => ({ avd: 'Real Android (emulator)', redroid: 'Redroid', mock: 'Simulated (MOCK)', adb: 'Physical device' })[e] ?? e

const title = computed(() => ({ new: 'New hardware template', edit: `Edit ${props.source?.name ?? 'template'}`, duplicate: 'Duplicate template' })[props.mode])
const inUse = computed(() => (props.mode === 'edit' ? (props.source?.device_count ?? 0) : 0))

async function save() {
  busy.value = true
  error.value = null
  try {
    const body = { name: f.name.trim(), abi: f.abi, cpu_cores: f.cpu_cores, ram_mb: f.ram_mb, disk_gb: f.disk_gb, width: f.width, height: f.height, dpi: f.dpi }
    let out: Profile
    if (props.mode === 'edit') {
      // PATCH only replaces hardware when it is sent; send it whenever it differs from what is stored.
      const hwPart = hardwareBody.value ? { hardware: hardwareBody.value } : { engine_defaults: true }
      const patch = samePeripherals(hardwareBody.value, props.source!.hardware ?? null) ? body : { ...body, ...hwPart }
      out = await api.patch<Profile>(`/profiles/${props.source!.id}`, patch)
    } else {
      // Without peripherals a preset would fill them in, so a cleared section asks for the engines' defaults.
      const hwPart = hardwareBody.value ? { hardware: hardwareBody.value } : { engine_defaults: true }
      out = await api.post<Profile>('/profiles', { ...body, preset: f.preset, ...hwPart })
    }
    emit('saved', out)
  } catch (e) {
    error.value = e
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <Modal :open="props.open" :title="title" @close="emit('close')">
    <form id="tpl" class="grid grid-cols-2 gap-3" data-testid="template-form" @submit.prevent="save">
      <div v-if="props.mode === 'new'" class="col-span-2 space-y-1">
        <label for="pf-preset">Start from</label>
        <select id="pf-preset" v-model="f.preset" class="w-full" @change="applyPreset()">
          <option value="">Custom</option>
          <option v-for="p in props.presets" :key="p.id" :value="p.id">{{ p.name }}</option>
        </select>
        <p class="text-xs text-muted">{{ selectedPreset?.description ?? 'Set every value yourself.' }} Classes describe hardware only, never a real make or model.</p>
      </div>
      <p v-else-if="selectedPreset" class="col-span-2 text-xs text-muted">
        Based on <b>{{ selectedPreset.name }}</b><span v-if="changedFromPreset"> (changed)</span>. Classes describe hardware only, never a real make or model.
      </p>
      <p v-if="inUse" class="col-span-2 rounded-md bg-surface px-3 py-2 text-xs" data-testid="template-in-use">
        {{ inUse }} device{{ inUse === 1 ? '' : 's' }} made from this template keep{{ inUse === 1 ? 's' : '' }} its current hardware. Changes apply to new devices.
      </p>
      <div class="col-span-2 space-y-1"><label for="pf-name">Name</label><input id="pf-name" v-model="f.name" required maxlength="64" class="w-full" /></div>
      <div class="space-y-1"><label for="pf-cpu">vCPU</label><input id="pf-cpu" v-model.number="f.cpu_cores" type="number" min="1" max="64" required class="w-full" /></div>
      <div class="space-y-1"><label for="pf-ram">RAM (MB)</label><input id="pf-ram" v-model.number="f.ram_mb" type="number" min="512" max="262144" step="256" required class="w-full" /></div>
      <div class="space-y-1"><label for="pf-disk">Storage (GB)</label><input id="pf-disk" v-model.number="f.disk_gb" type="number" min="1" max="4096" required class="w-full" /></div>
      <div class="space-y-1"><label for="pf-dpi">Density (DPI)</label><input id="pf-dpi" v-model.number="f.dpi" type="number" min="72" max="800" required class="w-full" /></div>
      <div class="space-y-1"><label for="pf-w">Screen width (px)</label><input id="pf-w" v-model.number="f.width" type="number" min="240" max="7680" required class="w-full" /></div>
      <div class="space-y-1"><label for="pf-h">Screen height (px)</label><input id="pf-h" v-model.number="f.height" type="number" min="240" max="7680" required class="w-full" /></div>
      <div class="space-y-1"><label for="pf-abi">CPU type (ABI)</label><select id="pf-abi" v-model="f.abi" class="w-full"><option>x86_64</option><option>arm64-v8a</option></select></div>
      <fieldset class="col-span-2 space-y-3 rounded-md border border-border p-3" data-testid="template-peripherals">
        <legend class="px-1 text-sm font-medium">Peripherals</legend>
        <label class="flex items-center gap-2 text-sm"><input v-model="hwOn" type="checkbox" data-testid="pf-hw-on" /> Set cameras, sensors and screen behaviour</label>
        <p v-if="!hwOn" class="text-xs text-muted">Each engine's defaults are used.</p>
        <div v-else class="grid grid-cols-2 gap-3">
          <div class="space-y-1"><label for="pf-camb">Back camera</label><select id="pf-camb" v-model="per.camera_back" class="w-full"><option value="emulated">Emulated</option><option value="none">None</option></select></div>
          <div class="space-y-1"><label for="pf-camf">Front camera</label><select id="pf-camf" v-model="per.camera_front" class="w-full"><option value="emulated">Emulated</option><option value="none">None</option></select></div>
          <div class="col-span-2 space-y-1">
            <p class="text-sm">Sensors</p>
            <div class="flex flex-wrap gap-x-4 gap-y-1 text-sm">
              <label v-for="x in SENSORS" :key="x" class="flex items-center gap-1.5"><input v-model="per.sensors" type="checkbox" :value="x" /> {{ x }}</label>
            </div>
          </div>
          <div class="col-span-2 flex flex-wrap gap-x-4 gap-y-1 text-sm">
            <label class="flex items-center gap-1.5"><input v-model="per.gps" type="checkbox" /> GPS</label>
            <label class="flex items-center gap-1.5"><input v-model="per.battery" type="checkbox" /> Battery</label>
            <label class="flex items-center gap-1.5"><input v-model="per.audio" type="checkbox" /> Audio</label>
            <label class="flex items-center gap-1.5"><input v-model="per.keyboard" type="checkbox" /> Hardware keyboard</label>
          </div>
          <div class="space-y-1"><label for="pf-orient">Orientation</label><select id="pf-orient" v-model="per.orientation" class="w-full"><option value="portrait">Portrait</option><option value="landscape">Landscape</option></select></div>
          <div class="space-y-1"><label for="pf-nav">Navigation</label><select id="pf-nav" v-model="per.navigation" class="w-full"><option value="gestures">Gestures</option><option value="buttons">3 buttons</option></select></div>
          <div class="space-y-1"><label for="pf-cutout">Display cutout</label><select id="pf-cutout" v-model="per.cutout" class="w-full"><option v-for="(t, k) in CUTOUTS" :key="k" :value="k">{{ t }}</option></select></div>
          <div class="space-y-1"><label for="pf-hz">Refresh rate</label><select id="pf-hz" v-model.number="per.refresh_hz" class="w-full"><option :value="60">60 Hz</option><option :value="90">90 Hz</option><option :value="120">120 Hz</option></select></div>
          <ul v-if="notApplied.length" class="col-span-2 space-y-0.5 text-xs text-muted" data-testid="template-not-applied">
            <li v-for="x in notApplied" :key="x.engine">{{ engineName(x.engine) }} does not apply: {{ x.missing.join(', ') }}</li>
          </ul>
        </div>
      </fieldset>
      <div v-if="fits.length" class="col-span-2 space-y-1" data-testid="template-fit">
        <p class="text-xs font-medium">{{ s.localMode ? 'On this computer' : 'On the online workers' }}</p>
        <ul class="space-y-0.5 text-xs">
          <li v-for="x in fits" :key="x.engine" :class="x.problem ? 'text-warn' : 'text-ok'">
            {{ x.problem ? '✕' : '✓' }} {{ engineName(x.engine) }}<span v-if="x.problem">: {{ x.problem }}</span>
          </li>
        </ul>
      </div>
      <ErrorText :error="error" class="col-span-2" />
    </form>
    <template #footer>
      <Button @click="emit('close')">Cancel</Button>
      <Button type="submit" form="tpl" variant="primary" :loading="busy">{{ props.mode === 'edit' ? 'Save' : 'Create' }}</Button>
    </template>
  </Modal>
</template>
