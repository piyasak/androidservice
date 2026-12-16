<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { api, wsURL } from '@/api/client'
import type { Device } from '@/api/types'
import { useSession } from '@/stores/session'
import { parseFrame, toDeviceCoords, type FrameHeader } from '@/lib/frame'
import { appendStep, describeStep, type RecordedStep } from '@/lib/recorder'
import { toast } from '@/composables/toast'
import Button from '@/components/ui/Button.vue'
import ErrorText from '@/components/ui/ErrorText.vue'
import MockBadge from '@/components/ui/MockBadge.vue'

const props = defineProps<{ device: Device }>()
const s = useSession()
const router = useRouter()

const mode = ref<'view' | 'control'>('view')
const status = ref<'idle' | 'connecting' | 'live' | 'error' | 'closed'>('idle')
const error = ref<unknown>(null)
const src = ref<string | null>(null)
const header = ref<FrameHeader | null>(null)
const fps = ref(0)
const latency = ref<number | null>(null)
const text = ref('')
const recording = ref(false)
const steps = ref<RecordedStep[]>([])
const inputError = ref('')
const pkg = ref('com.droidfleet.synthetic')
const img = ref<HTMLImageElement | null>(null)
let ws: WebSocket | null = null
let frames = 0
let fpsTimer: ReturnType<typeof setInterval> | null = null
let dragStart: { x: number; y: number; t: number } | null = null

const canControl = computed(() => s.can('device.control'))
const running = computed(() => props.device.state === 'running' && props.device.worker_status === 'online')

async function connect(m: 'view' | 'control') {
  disconnect()
  mode.value = m
  status.value = 'connecting'
  error.value = null
  try {
    const sess = await api.post<{ ws_path: string }>(`/devices/${props.device.id}/sessions`, { mode: m })
    ws = new WebSocket(wsURL(sess.ws_path))
    ws.binaryType = 'arraybuffer'
    ws.onmessage = (ev) => {
      if (typeof ev.data === 'string') return onText(ev.data)
      const f = parseFrame(ev.data as ArrayBuffer)
      if (!f) return
      status.value = 'live'
      header.value = f.header
      latency.value = Math.max(0, Date.now() - f.header.t)
      frames++
      const url = URL.createObjectURL(new Blob([f.image as BlobPart], { type: 'image/jpeg' }))
      if (src.value) URL.revokeObjectURL(src.value)
      src.value = url
    }
    ws.onclose = () => {
      if (status.value !== 'error') status.value = 'closed'
    }
    fpsTimer = setInterval(() => {
      fps.value = frames
      frames = 0
    }, 1000)
  } catch (e) {
    status.value = 'error'
    error.value = e
  }
}

function onText(data: string) {
  let m: { type?: string; error?: string; recorded?: RecordedStep }
  try {
    m = JSON.parse(data)
  } catch {
    return
  }
  if (m.type === 'stream.error') {
    status.value = 'error'
    error.value = m.error
  } else if (m.type === 'input.error' || (m.type === 'input.ack' && m.error)) {
    inputError.value = m.error ?? 'input rejected'
    setTimeout(() => (inputError.value = ''), 4000)
  } else if (m.type === 'input.ack' && m.recorded && recording.value) {
    steps.value = appendStep(steps.value, m.recorded)
  }
}

function send(event: Record<string, unknown>) {
  if (!ws || ws.readyState !== WebSocket.OPEN || mode.value !== 'control') return
  ws.send(JSON.stringify({ type: 'input', event, record: recording.value }))
}

function point(e: MouseEvent) {
  const el = img.value
  if (!el || !header.value) return null
  const r = el.getBoundingClientRect()
  return toDeviceCoords(e.clientX - r.left, e.clientY - r.top, { width: r.width, height: r.height }, header.value)
}
function down(e: MouseEvent) {
  const p = point(e)
  if (p) dragStart = { ...p, t: Date.now() }
}
function up(e: MouseEvent) {
  const p = point(e)
  if (!p || !dragStart) return
  const dist = Math.hypot(p.x - dragStart.x, p.y - dragStart.y)
  if (dist < 12) send({ type: 'tap', x: p.x, y: p.y })
  else send({ type: 'swipe', x: dragStart.x, y: dragStart.y, x2: p.x, y2: p.y, duration_ms: Math.min(2000, Date.now() - dragStart.t) })
  dragStart = null
}
function sendText() {
  if (!text.value) return
  send({ type: 'text', text: text.value })
  text.value = ''
}

async function saveRecording() {
  const name = prompt('Workflow name', `recorded-${props.device.name}`)
  if (!name) return
  try {
    const out = await api.post<{ id: string }>('/workflows/from-recording', { name, package: pkg.value, steps: steps.value })
    toast('Recording saved as a draft workflow')
    steps.value = []
    recording.value = false
    void router.push(`/workflows/${out.id}`)
  } catch (e) {
    toast((e as Error).message, 'error')
  }
}

function disconnect() {
  ws?.close()
  ws = null
  if (fpsTimer) clearInterval(fpsTimer)
  fpsTimer = null
  status.value = 'idle'
}

// Watching starts by itself while the device runs; Take control stays an explicit step.
watch(
  running,
  (r) => {
    if (!r) disconnect()
    else if (status.value === 'idle') void connect('view')
  },
  { immediate: true },
)
onBeforeUnmount(() => {
  disconnect()
  if (src.value) URL.revokeObjectURL(src.value)
})
</script>

<template>
  <div class="grid gap-4 lg:grid-cols-[minmax(0,360px)_1fr]">
    <div>
      <div
        class="relative flex aspect-[9/19] w-full max-w-[360px] items-center justify-center overflow-hidden rounded-[1.6rem] border-8 border-neutral-800 bg-neutral-900 text-sm text-neutral-400"
      >
        <img
          v-if="src"
          ref="img"
          :src="src"
          alt="Live device screen"
          draggable="false"
          class="h-full w-full select-none object-contain"
          :class="mode === 'control' ? 'cursor-crosshair' : ''"
          @mousedown.prevent="down"
          @mouseup.prevent="up"
        />
        <span v-else-if="status === 'connecting'">Connecting…</span>
        <span v-else-if="!running" class="px-6 text-center">Start the device to open a live session.</span>
        <span v-else class="px-6 text-center">No live session.</span>
        <MockBadge v-if="device.is_mock && src" class="absolute left-2 top-2" />
      </div>
      <div class="mt-2 flex flex-wrap items-center gap-2 text-xs text-muted">
        <span v-if="status === 'live'" class="inline-flex items-center gap-1"><span class="size-2 rounded-full bg-ok" />live · {{ mode }}</span>
        <span v-else>{{ status }}</span>
        <span v-if="status === 'live'">{{ fps }} fps</span>
        <span v-if="latency !== null && status === 'live'" title="capture → render, includes clock skew">~{{ latency }} ms</span>
        <span v-if="header">{{ header.w }}×{{ header.h }}</span>
      </div>
    </div>
    <div class="space-y-3">
      <div class="flex flex-wrap gap-2">
        <Button :disabled="!running" :loading="status === 'connecting' && mode === 'view'" @click="connect('view')">View</Button>
        <Button
          v-if="canControl"
          variant="primary"
          :disabled="!running"
          :loading="status === 'connecting' && mode === 'control'"
          @click="connect('control')"
        >
          Take control
        </Button>
        <Button v-if="status !== 'idle'" variant="ghost" @click="disconnect">Disconnect</Button>
      </div>
      <p v-if="!canControl" class="text-xs text-muted">Your role can watch but not control devices.</p>
      <ErrorText :error="error" />
      <p class="text-xs text-muted">
        <span v-if="canControl">Take control to tap, swipe and type on the device. </span>
        <span class="underline decoration-dotted" title="JPEG frames over WebSocket, up to 8 per second. Sessions are short-lived and recorded in the audit log.">About live view</span>
      </p>

      <div v-if="mode === 'control' && status === 'live'" class="space-y-3 rounded-lg border border-line p-3">
        <div class="text-sm font-medium">Remote control</div>
        <p class="text-xs text-muted">Click to tap, drag to swipe. Typed text goes to the focused field.</p>
        <form class="flex gap-2" @submit.prevent="sendText">
          <label for="live-text" class="sr-only">Text to type</label>
          <input id="live-text" v-model="text" maxlength="256" placeholder="Type text…" class="flex-1" autocomplete="off" />
          <Button type="submit" size="sm">Send</Button>
        </form>
        <div class="flex flex-wrap gap-1">
          <Button v-for="k in ['back', 'home', 'recent', 'enter', 'del']" :key="k" size="sm" @click="send({ type: 'key', key: k })">{{ k }}</Button>
        </div>
        <p v-if="inputError" class="text-xs text-danger" role="alert">{{ inputError }}</p>

        <div class="border-t border-line pt-3">
          <div class="flex items-center justify-between">
            <span class="text-sm font-medium">Recorder</span>
            <Button size="sm" :variant="recording ? 'danger' : 'secondary'" @click="recording = !recording">{{ recording ? 'Stop recording' : 'Record' }}</Button>
          </div>
          <p class="mt-1 text-xs text-muted">
            Steps prefer accessibility selectors (id/text/desc) over coordinates. Text typed into password fields is never recorded; it becomes a
            <span class="font-mono">type_secret</span> step.
          </p>
          <ol class="mt-2 max-h-48 list-decimal space-y-0.5 overflow-auto pl-5 text-xs">
            <li v-for="(st, i) in steps" :key="i">{{ describeStep(st) }}</li>
          </ol>
          <div v-if="steps.length" class="mt-2 space-y-1">
            <label for="rec-pkg" class="text-xs">App package the workflow opens first</label>
            <input id="rec-pkg" v-model="pkg" class="w-full text-xs" />
          </div>
          <div v-if="steps.length" class="mt-2 flex gap-2">
            <Button size="sm" variant="primary" :disabled="!s.can('workflow.edit')" @click="saveRecording">Save as workflow</Button>
            <Button size="sm" variant="ghost" @click="steps = []">Clear</Button>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>
