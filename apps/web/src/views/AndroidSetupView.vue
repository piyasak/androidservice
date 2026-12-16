<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import { androidSetup, readyToInstall, setupPercent, shortPath, skipSetup, type AndroidSetup } from '@/api/desktop'
import { bytes } from '@/lib/format'
import PageHeader from '@/components/ui/PageHeader.vue'
import Card from '@/components/ui/Card.vue'
import Button from '@/components/ui/Button.vue'
import ErrorText from '@/components/ui/ErrorText.vue'

const router = useRouter()
const st = ref<AndroidSetup | null>(null)
const loadErr = ref<unknown>(null)
const actionErr = ref<unknown>(null)
const busy = ref(false)
const ticked = reactive<Record<string, boolean>>({})
// A licence can be accepted once it has been opened.
const opened = reactive<Record<string, boolean>>({})
let timer: ReturnType<typeof setTimeout> | undefined

async function load() {
  clearTimeout(timer)
  try {
    st.value = await androidSetup.status()
    loadErr.value = null
  } catch (e) {
    loadErr.value = e
  }
  if (st.value?.state === 'installing') timer = setTimeout(load, 1000)
}

const toAccept = computed(() => (st.value?.licenses ?? []).filter((l) => !l.accepted))
const canInstall = computed(() => !!st.value && readyToInstall(st.value.licenses, ticked))
const pct = computed(() => setupPercent(st.value?.progress))
const current = computed(() => {
  const p = st.value?.progress
  if (!p) return ''
  if (p.phase === 'done') return 'Finishing'
  const name = st.value?.packages.find((k) => k.path === p.package)?.display ?? p.package
  return `${p.phase === 'extract' ? 'Unpacking' : 'Downloading'} ${name}`
})

async function install() {
  if (!st.value) return
  busy.value = true
  actionErr.value = null
  try {
    st.value = await androidSetup.install(st.value.licenses.map((l) => ({ id: l.id, sha256: l.sha256 })))
    skipSetup(false)
    await load()
  } catch (e) {
    actionErr.value = e
  } finally {
    busy.value = false
  }
}

async function cancel() {
  try {
    await androidSetup.cancel()
  } catch (e) {
    actionErr.value = e
  }
  await load()
}

function skip() {
  skipSetup(true)
  router.push('/')
}

onMounted(load)
onBeforeUnmount(() => clearTimeout(timer))
</script>

<template>
  <div class="mx-auto max-w-3xl">
    <PageHeader title="Set up real Android" description="Run real Android 15 phones (Google Play image) on this computer." />

    <p v-if="!st && !loadErr" class="text-sm text-muted">Checking this computer…</p>
    <ErrorText v-if="loadErr" :error="loadErr" />

    <Card v-if="st?.state === 'installed' && st.accel && !st.accel.ok" title="Installed, but this computer cannot run it yet" data-testid="setup-no-accel">
      <p class="text-sm">Android needs hardware virtualization, and the emulator reports: <span class="font-medium">{{ st.accel.message || 'not available' }}</span></p>
      <p v-if="st.accel.help" class="mt-2 text-sm">{{ st.accel.help }}.</p>
      <p class="mt-2 text-xs text-muted">These are administrator settings: DroidFleet never changes them for you. Simulated devices keep working meanwhile.</p>
      <div class="mt-4 flex gap-2"><Button variant="primary" @click="load">Check again</Button><Button @click="router.push('/')">Overview</Button></div>
    </Card>

    <Card v-else-if="st?.state === 'installed'" data-testid="setup-installed">
      <p class="text-sm"><span class="font-medium text-ok">Real Android is ready.</span> New devices can use the Android 15 image.</p>
      <p v-if="st.accel" class="mt-1 text-xs text-muted">Acceleration: {{ st.accel.message }}</p>
      <p class="mt-1 text-xs text-muted">Android SDK: <code :title="st.sdk_root">{{ shortPath(st.sdk_root) }}</code></p>
      <div class="mt-4 flex gap-2">
        <Button variant="primary" @click="router.push('/devices')">Create a device</Button>
        <Button @click="router.push('/')">Overview</Button>
      </div>
    </Card>

    <Card v-else-if="st?.state === 'installing'" title="Installing" data-testid="setup-installing">
      <div class="mb-1 flex justify-between text-sm">
        <span>{{ current }}</span><span class="tabular-nums">{{ pct }}%</span>
      </div>
      <div class="h-2 overflow-hidden rounded bg-surface" role="progressbar" :aria-valuenow="pct" aria-valuemin="0" aria-valuemax="100">
        <div class="h-full bg-brand transition-all" :style="{ width: pct + '%' }" />
      </div>
      <p class="mt-2 text-xs text-muted tabular-nums">{{ bytes(st.progress?.done ?? 0) }} of {{ bytes(st.progress?.total ?? 0) }} · you can keep using the app</p>
      <div class="mt-4"><Button @click="cancel">Cancel</Button></div>
    </Card>

    <Card v-else-if="st?.state === 'unsupported'" title="Not available on this computer">
      <p class="text-sm">{{ st.error }}</p>
      <div class="mt-4"><Button @click="skip">Use simulated devices</Button></div>
    </Card>

    <Card v-else-if="st?.state === 'unavailable'" title="Cannot reach the download server">
      <p class="text-sm">{{ st.error }}</p>
      <p class="mt-1 text-xs text-muted">Check the internet connection, then try again.</p>
      <div class="mt-4 flex gap-2"><Button variant="primary" @click="load">Try again</Button><Button @click="skip">Skip for now</Button></div>
    </Card>

    <template v-else-if="st?.state === 'needs_setup'">
      <div v-if="st.error" class="mb-4 rounded-md border border-danger/40 bg-danger/5 p-3 text-sm" role="alert" data-testid="setup-last-error">
        The last attempt did not finish: {{ st.error }}
      </div>
      <Card title="What will be downloaded" :subtitle="`${bytes(st.bytes)} download from Google (dl.google.com). Keep about ${bytes(st.bytes * 2)} free while it installs.`">
        <ul class="divide-y divide-line text-sm">
          <li v-for="p in st.packages" :key="p.path" class="flex justify-between py-1.5">
            <span>{{ p.display }} <span class="text-muted">{{ p.revision }}</span></span>
            <span class="tabular-nums text-muted">{{ bytes(p.size) }}</span>
          </li>
        </ul>
        <p class="mt-2 text-xs text-muted">Installed into <code :title="st.sdk_root">{{ shortPath(st.sdk_root) }}</code>. Nothing else on this computer is changed.</p>
      </Card>

      <Card class="mt-4" title="Google's licences" :subtitle="`Open and read each one, then accept it (${toAccept.length} to accept).`">
        <div v-for="l in toAccept" :key="l.id" class="border-t border-line py-2 first:border-t-0 first:pt-0">
          <details @toggle="opened[l.id] = opened[l.id] || ($event.target as HTMLDetailsElement).open">
            <summary class="cursor-pointer text-sm font-medium">{{ l.id }}</summary>
            <pre class="mt-2 max-h-64 overflow-auto whitespace-pre-wrap rounded border border-line bg-surface p-3 text-xs leading-relaxed" tabindex="0" :data-testid="`licence-${l.id}`">{{ l.text }}</pre>
          </details>
          <label class="mt-2 flex items-center gap-2 text-sm" :class="opened[l.id] ? '' : 'text-muted'">
            <input v-model="ticked[l.id]" type="checkbox" :disabled="!opened[l.id]" :data-testid="`accept-${l.id}`" />
            I have read and accept this licence<span v-if="!opened[l.id]" class="text-xs"> (open it first)</span>
          </label>
        </div>
      </Card>

      <ErrorText v-if="actionErr" class="mt-4" :error="actionErr" />
      <div class="mt-4 flex flex-wrap items-center gap-2">
        <Button variant="primary" :disabled="!canInstall" :loading="busy" data-testid="setup-install" @click="install">
          {{ toAccept.length ? 'Accept and download' : 'Download' }} ({{ bytes(st.bytes) }})
        </Button>
        <Button variant="ghost" data-testid="setup-skip" @click="skip">Skip for now (simulated devices only)</Button>
      </div>
    </template>
  </div>
</template>
