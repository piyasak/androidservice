<script setup lang="ts">
import { reactive, ref } from 'vue'
import { api } from '@/api/client'
import type { App, HardwarePreset, Image, Integration, Profile, SecretRef, Worker } from '@/api/types'
import { useSession } from '@/stores/session'
import { useAction, useResource } from '@/composables/useResource'
import { toast } from '@/composables/toast'
import { bytes, relTime } from '@/lib/format'
import PageHeader from '@/components/ui/PageHeader.vue'
import Button from '@/components/ui/Button.vue'
import Badge from '@/components/ui/Badge.vue'
import Card from '@/components/ui/Card.vue'
import Tabs from '@/components/ui/Tabs.vue'
import Modal from '@/components/ui/Modal.vue'
import StateView from '@/components/ui/StateView.vue'
import ErrorText from '@/components/ui/ErrorText.vue'

interface Snapshot {
  id: string
  name: string
  status: string
  engine: string
  device_name: string | null
  created_at: string
}

const s = useSession()
const tab = ref('profiles')
const tabs = [
  { id: 'profiles', label: 'Device profiles' },
  { id: 'images', label: 'Android images' },
  { id: 'apps', label: 'Apps' },
  { id: 'snapshots', label: 'Snapshots' },
  { id: 'secrets', label: 'Secrets' },
  { id: 'integrations', label: 'HTTP integrations' },
]

const profiles = useResource(() => api.get<{ items: Profile[] }>('/profiles'))
const presets = useResource(() => api.get<{ items: HardwarePreset[] }>('/hardware-presets'))
const images = useResource(() => api.get<{ items: Image[] }>('/images'))
const apps = useResource(() => api.get<{ items: App[] }>('/apps'))
const secrets = useResource(() => api.get<{ items: SecretRef[] }>('/secrets'))
const integrations = useResource(() => api.get<{ items: Integration[] }>('/integrations'))
const snapshots = useResource(() => api.get<{ items: Snapshot[] }>('/snapshots'), { pollMs: 5000 })

// Profiles
const showProfile = ref(false)
const pf = reactive({ preset: '', name: '', cpu_cores: 2, ram_mb: 2048, disk_gb: 8, width: 1080, height: 2340, dpi: 420, abi: 'x86_64' })
const presetName = (id?: string) => presets.data.value?.items.find((p) => p.id === id)?.name
const selectedPreset = () => presets.data.value?.items.find((p) => p.id === pf.preset)
// Choosing a class fills in its hardware (and its id as the name, unless one was typed).
function applyPreset() {
  const p = selectedPreset()
  if (!p) return
  if (!pf.name || presets.data.value?.items.some((x) => x.id === pf.name)) pf.name = p.id
  Object.assign(pf, { cpu_cores: p.cpu_cores, ram_mb: p.ram_mb, disk_gb: p.disk_gb, width: p.width, height: p.height, dpi: p.dpi })
}
async function openProfile() {
  showProfile.value = true
  // New profiles default to the ABI the workers run natively (in the desktop app, this computer's CPU).
  const w = await api.get<{ items: Worker[] }>('/workers').catch(() => null)
  const arch = w?.items.find((x) => x.status === 'online')?.arch
  if (arch === 'arm64') pf.abi = 'arm64-v8a'
  else if (arch === 'amd64') pf.abi = 'x86_64'
}
const createProfile = useAction(async () => {
  await api.post('/profiles', { ...pf })
  showProfile.value = false
  toast('Profile created')
  await profiles.reload(true)
})
const delProfile = useAction(async (p: Profile) => {
  await api.del(`/profiles/${p.id}`)
  await profiles.reload(true)
})

// Images
const showImage = ref(false)
const im = reactive({ name: '', engine: 'redroid', abi: 'x86_64', android_version: '14', source_ref: '', license_note: '' })
const createImage = useAction(async () => {
  await api.post('/images', { ...im })
  showImage.value = false
  toast('Image registered (not yet approved)')
  await images.reload(true)
})
const approveTarget = ref<Image | null>(null)
const licenseReviewed = ref(false)
const approveImage = useAction(async () => {
  if (!approveTarget.value) return
  await api.post(`/images/${approveTarget.value.id}/approve`, { license_reviewed: licenseReviewed.value })
  approveTarget.value = null
  toast('Image approved')
  await images.reload(true)
})

// Apps
const showUpload = ref(false)
const up = reactive({ package_name: '', version_name: '' })
const file = ref<File | null>(null)
const upload = useAction(async () => {
  if (!file.value) throw new Error('choose an APK file')
  const fd = new FormData()
  fd.append('package_name', up.package_name)
  fd.append('version_name', up.version_name)
  fd.append('apk', file.value)
  await api.post('/apps', fd)
  showUpload.value = false
  toast('APK uploaded. Approve it to allow installs.')
  await apps.reload(true)
})
const approveApp = ref<App | null>(null)
const restatedSha = ref('')
const doApproveApp = useAction(async () => {
  if (!approveApp.value) return
  await api.post(`/apps/${approveApp.value.id}/approve`, { sha256: restatedSha.value.trim().toLowerCase() })
  approveApp.value = null
  toast('App approved')
  await apps.reload(true)
})

// Secrets
const showSecret = ref(false)
const sec = reactive({ name: '', value: '' })
const putSecret = useAction(async () => {
  await api.post('/secrets', { ...sec })
  sec.value = ''
  showSecret.value = false
  toast('Secret stored (write-only)')
  await secrets.reload(true)
})
const delSecret = useAction(async (x: SecretRef) => {
  await api.del(`/secrets/${x.id}`)
  await secrets.reload(true)
})

// Integrations
const showInt = ref(false)
const it = reactive({ name: '', base_url: 'https://', allow_private: false })
const createInt = useAction(async () => {
  await api.post('/integrations', { ...it })
  showInt.value = false
  await integrations.reload(true)
})
const delInt = useAction(async (x: Integration) => {
  await api.del(`/integrations/${x.id}`)
  await integrations.reload(true)
})

// Clone from snapshot
const cloneFrom = ref<Snapshot | null>(null)
const cloneName = ref('')
const cloneFresh = ref(false)
const clone = useAction(async () => {
  if (!cloneFrom.value) return
  await api.post('/devices/clone', { snapshot_id: cloneFrom.value.id, name: cloneName.value, fresh_start: cloneFresh.value })
  cloneFrom.value = null
  toast('Clone requested')
})
</script>

<template>
  <PageHeader title="Catalog" description="Approved building blocks for devices and workflows." />
  <Tabs v-model="tab" :tabs="tabs" />

  <Card v-if="tab === 'profiles'" title="Device profiles" subtitle="Hardware a device gets: screen, memory, CPUs and storage. The Android version comes from the image.">
    <template #actions><Button v-if="s.can('catalog.manage')" size="sm" variant="primary" @click="openProfile()">New profile</Button></template>
    <StateView :loading="profiles.loading.value" :error="profiles.error.value" :empty="!profiles.data.value?.items.length" @retry="profiles.reload()">
      <table>
        <thead><tr><th>Name</th><th>Class</th><th>CPU</th><th>RAM</th><th>Disk</th><th>Screen</th><th>ABI</th><th></th></tr></thead>
        <tbody>
          <tr v-for="p in profiles.data.value?.items" :key="p.id">
            <td class="font-medium">{{ p.name }}</td><td class="text-muted">{{ presetName(p.preset) ?? 'Custom' }}</td><td>{{ p.cpu_cores }}</td><td>{{ p.ram_mb }} MB</td><td>{{ p.disk_gb }} GB</td>
            <td>{{ p.width }}×{{ p.height }} @{{ p.dpi }}</td><td>{{ p.abi }}</td>
            <td class="text-right"><Button v-if="s.can('catalog.manage')" size="sm" variant="ghost" @click="delProfile.run(p)">Delete</Button></td>
          </tr>
        </tbody>
      </table>
      <ErrorText :error="delProfile.error.value" />
    </StateView>
  </Card>

  <Card v-else-if="tab === 'images'" title="Android images" subtitle="Images must be license-reviewed and approved before devices can use them.">
    <template #actions><Button v-if="s.can('catalog.manage')" size="sm" variant="primary" @click="showImage = true">Register image</Button></template>
    <StateView :loading="images.loading.value" :error="images.error.value" :empty="!images.data.value?.items.length" @retry="images.reload()">
      <table>
        <thead><tr><th>Name</th><th>Engine</th><th>ABI</th><th>Android</th><th>Source</th><th>Status</th><th></th></tr></thead>
        <tbody>
          <tr v-for="i in images.data.value?.items" :key="i.id">
            <td class="font-medium">{{ i.name }}</td><td>{{ i.engine }}</td><td>{{ i.abi }}</td><td>{{ i.android_version }}</td>
            <td class="max-w-64 truncate font-mono text-xs" :title="i.source_ref">{{ i.source_ref }}</td>
            <td><Badge :tone="i.approved ? 'ok' : 'warn'">{{ i.approved ? 'approved' : 'pending review' }}</Badge></td>
            <td class="text-right">
              <Button v-if="s.can('catalog.manage') && !i.approved" size="sm" @click="(approveTarget = i), (licenseReviewed = false)">Approve…</Button>
            </td>
          </tr>
        </tbody>
      </table>
    </StateView>
  </Card>

  <Card v-else-if="tab === 'apps'" title="Apps" subtitle="Only approved APKs can be installed. The worker verifies SHA-256 before installing.">
    <template #actions><Button v-if="s.can('catalog.manage')" size="sm" variant="primary" @click="showUpload = true">Upload APK</Button></template>
    <StateView :loading="apps.loading.value" :error="apps.error.value" :empty="!apps.data.value?.items.length" @retry="apps.reload()">
      <table>
        <thead><tr><th>Package</th><th>Version</th><th>Size</th><th>SHA-256</th><th>Status</th><th></th></tr></thead>
        <tbody>
          <tr v-for="a in apps.data.value?.items" :key="a.id">
            <td class="font-mono text-xs">{{ a.package_name }} <Badge v-if="a.builtin" tone="info" class="ml-1">built-in synthetic</Badge></td>
            <td>{{ a.version_name }}</td><td>{{ bytes(a.size_bytes) }}</td>
            <td class="font-mono text-xs text-muted">{{ a.sha256.slice(0, 16) }}…</td>
            <td><Badge :tone="a.approved ? 'ok' : 'warn'">{{ a.approved ? 'approved' : 'pending' }}</Badge></td>
            <td class="text-right"><Button v-if="s.can('catalog.manage') && !a.approved" size="sm" @click="(approveApp = a), (restatedSha = '')">Approve…</Button></td>
          </tr>
        </tbody>
      </table>
    </StateView>
  </Card>

  <Card v-else-if="tab === 'snapshots'" title="Snapshots" subtitle="Clean device templates. Clone to create new devices from a known state.">
    <StateView :loading="snapshots.loading.value" :error="snapshots.error.value" :empty="!snapshots.data.value?.items.length" empty-text="No snapshots" empty-hint="Take one from a stopped device's Snapshots tab." @retry="snapshots.reload()">
      <table>
        <thead><tr><th>Name</th><th>Source device</th><th>Engine</th><th>Status</th><th>Created</th><th></th></tr></thead>
        <tbody>
          <tr v-for="x in snapshots.data.value?.items" :key="x.id">
            <td class="font-medium">{{ x.name }}</td><td>{{ x.device_name ?? '—' }}</td><td>{{ x.engine }}</td><td><Badge :state="x.status" /></td>
            <td class="text-xs text-muted">{{ relTime(x.created_at) }}</td>
            <td class="text-right"><Button v-if="s.can('device.manage') && x.status === 'ready'" size="sm" @click="(cloneFrom = x), (cloneName = ''), (cloneFresh = false)">Clone…</Button></td>
          </tr>
        </tbody>
      </table>
    </StateView>
  </Card>

  <Card v-else-if="tab === 'secrets'" title="Secrets" subtitle="Encrypted at rest (AES-256-GCM). Values are write-only and resolved by the worker only for steps that reference them.">
    <template #actions><Button v-if="s.can('secret.manage')" size="sm" variant="primary" @click="showSecret = true">Add / rotate secret</Button></template>
    <StateView :loading="secrets.loading.value" :error="secrets.error.value" :empty="!secrets.data.value?.items.length" @retry="secrets.reload()">
      <table>
        <thead><tr><th>Name</th><th>Created</th><th>Rotated</th><th></th></tr></thead>
        <tbody>
          <tr v-for="x in secrets.data.value?.items" :key="x.id">
            <td class="font-mono text-xs">{{ x.name }}</td><td class="text-xs text-muted">{{ relTime(x.created_at) }}</td><td class="text-xs text-muted">{{ relTime(x.rotated_at) }}</td>
            <td class="text-right"><Button v-if="s.can('secret.manage')" size="sm" variant="ghost" @click="delSecret.run(x)">Delete</Button></td>
          </tr>
        </tbody>
      </table>
      <ErrorText :error="delSecret.error.value" />
    </StateView>
  </Card>

  <Card v-else-if="tab === 'integrations'" title="HTTP integrations" subtitle="The only hosts workflows may call. Requests go through the control plane with SSRF protection.">
    <template #actions><Button v-if="s.can('catalog.manage')" size="sm" variant="primary" @click="showInt = true">Add integration</Button></template>
    <StateView :loading="integrations.loading.value" :error="integrations.error.value" :empty="!integrations.data.value?.items.length" empty-text="No integrations" @retry="integrations.reload()">
      <table>
        <thead><tr><th>Name</th><th>Base URL</th><th>Private networks</th><th></th></tr></thead>
        <tbody>
          <tr v-for="x in integrations.data.value?.items" :key="x.id">
            <td class="font-mono text-xs">{{ x.name }}</td><td class="font-mono text-xs">{{ x.base_url }}</td><td>{{ x.allow_private ? 'allowed' : 'blocked' }}</td>
            <td class="text-right"><Button v-if="s.can('catalog.manage')" size="sm" variant="ghost" @click="delInt.run(x)">Delete</Button></td>
          </tr>
        </tbody>
      </table>
    </StateView>
  </Card>

  <!-- Dialogs -->
  <Modal :open="showProfile" title="New device profile" @close="showProfile = false">
    <form id="pf" class="grid grid-cols-2 gap-3" @submit.prevent="createProfile.run()">
      <div class="col-span-2 space-y-1">
        <label for="pf-preset">Start from</label>
        <select id="pf-preset" v-model="pf.preset" class="w-full" @change="applyPreset()">
          <option value="">Custom</option>
          <option v-for="p in presets.data.value?.items" :key="p.id" :value="p.id">{{ p.name }}</option>
        </select>
        <p class="text-xs text-muted">{{ selectedPreset()?.description ?? 'Set every value yourself.' }} Classes describe hardware only, never a real make or model.</p>
      </div>
      <div class="col-span-2 space-y-1"><label for="pf-name">Name</label><input id="pf-name" v-model="pf.name" required class="w-full" /></div>
      <div class="space-y-1"><label for="pf-cpu">vCPU</label><input id="pf-cpu" v-model.number="pf.cpu_cores" type="number" min="1" max="16" class="w-full" /></div>
      <div class="space-y-1"><label for="pf-ram">RAM (MB)</label><input id="pf-ram" v-model.number="pf.ram_mb" type="number" min="512" max="16384" class="w-full" /></div>
      <div class="space-y-1"><label for="pf-disk">Disk (GB)</label><input id="pf-disk" v-model.number="pf.disk_gb" type="number" min="2" max="128" class="w-full" /></div>
      <div class="space-y-1"><label for="pf-dpi">DPI</label><input id="pf-dpi" v-model.number="pf.dpi" type="number" min="120" max="640" class="w-full" /></div>
      <div class="space-y-1"><label for="pf-w">Width</label><input id="pf-w" v-model.number="pf.width" type="number" class="w-full" /></div>
      <div class="space-y-1"><label for="pf-h">Height</label><input id="pf-h" v-model.number="pf.height" type="number" class="w-full" /></div>
      <div class="space-y-1"><label for="pf-abi">ABI</label><select id="pf-abi" v-model="pf.abi" class="w-full"><option>x86_64</option><option>arm64-v8a</option></select></div>
      <ErrorText :error="createProfile.error.value" class="col-span-2" />
    </form>
    <template #footer><Button @click="showProfile = false">Cancel</Button><Button type="submit" form="pf" variant="primary" :loading="createProfile.busy.value">Create</Button></template>
  </Modal>

  <Modal :open="showImage" title="Register Android image" @close="showImage = false">
    <form id="im" class="space-y-3" @submit.prevent="createImage.run()">
      <div class="space-y-1"><label for="im-name">Name</label><input id="im-name" v-model="im.name" required class="w-full" /></div>
      <div class="grid grid-cols-3 gap-2">
        <div class="space-y-1"><label for="im-eng">Engine</label><select id="im-eng" v-model="im.engine" class="w-full"><option v-for="e in ['redroid', 'cuttlefish', 'avd', 'adb', 'mock']" :key="e">{{ e }}</option></select></div>
        <div class="space-y-1"><label for="im-abi">ABI</label><select id="im-abi" v-model="im.abi" class="w-full"><option>x86_64</option><option>arm64-v8a</option></select></div>
        <div class="space-y-1"><label for="im-av">Android</label><input id="im-av" v-model="im.android_version" class="w-full" /></div>
      </div>
      <div class="space-y-1"><label for="im-src">Source reference</label><input id="im-src" v-model="im.source_ref" required placeholder="redroid/redroid:14.0.0_64only-latest" class="w-full font-mono text-xs" /></div>
      <div class="space-y-1"><label for="im-lic">License note</label><textarea id="im-lic" v-model="im.license_note" rows="2" class="w-full" placeholder="Where the image comes from and under which license it may be used." /></div>
      <ErrorText :error="createImage.error.value" />
    </form>
    <template #footer><Button @click="showImage = false">Cancel</Button><Button type="submit" form="im" variant="primary" :loading="createImage.busy.value">Register</Button></template>
  </Modal>

  <Modal :open="!!approveTarget" title="Approve image" @close="approveTarget = null">
    <p class="text-sm">Approving <b>{{ approveTarget?.name }}</b> lets anyone with device.manage create devices from it.</p>
    <p class="rounded bg-surface p-2 text-xs">{{ approveTarget?.license_note || 'No license note recorded.' }}</p>
    <label class="flex items-center gap-2 font-normal"><input v-model="licenseReviewed" type="checkbox" /> I reviewed the image source and license and our use is permitted.</label>
    <ErrorText :error="approveImage.error.value" />
    <template #footer><Button @click="approveTarget = null">Cancel</Button><Button variant="primary" :disabled="!licenseReviewed" :loading="approveImage.busy.value" @click="approveImage.run()">Approve</Button></template>
  </Modal>

  <Modal :open="showUpload" title="Upload APK" @close="showUpload = false">
    <form id="up" class="space-y-3" @submit.prevent="upload.run()">
      <div class="space-y-1"><label for="up-pkg">Package name</label><input id="up-pkg" v-model="up.package_name" required placeholder="com.example.app" class="w-full font-mono text-xs" /></div>
      <div class="space-y-1"><label for="up-ver">Version</label><input id="up-ver" v-model="up.version_name" required class="w-full" /></div>
      <div class="space-y-1"><label for="up-file">APK file</label><input id="up-file" type="file" accept=".apk" required class="w-full" @change="file = ($event.target as HTMLInputElement).files?.[0] ?? null" /></div>
      <p class="text-xs text-muted">Upload only apps you are authorised to test.</p>
      <ErrorText :error="upload.error.value" />
    </form>
    <template #footer><Button @click="showUpload = false">Cancel</Button><Button type="submit" form="up" variant="primary" :loading="upload.busy.value">Upload</Button></template>
  </Modal>

  <Modal :open="!!approveApp" title="Approve app" @close="approveApp = null">
    <p class="text-sm">Confirm the SHA-256 of <span class="font-mono">{{ approveApp?.package_name }}</span> from a trusted source (e.g. your build pipeline).</p>
    <div class="space-y-1"><label for="sha">SHA-256</label><input id="sha" v-model="restatedSha" class="w-full font-mono text-xs" placeholder="64 hex characters" /></div>
    <ErrorText :error="doApproveApp.error.value" />
    <template #footer><Button @click="approveApp = null">Cancel</Button><Button variant="primary" :loading="doApproveApp.busy.value" @click="doApproveApp.run()">Approve</Button></template>
  </Modal>

  <Modal :open="showSecret" title="Add or rotate a secret" @close="showSecret = false">
    <form id="sec" class="space-y-3" autocomplete="off" @submit.prevent="putSecret.run()">
      <div class="space-y-1"><label for="sec-name">Name</label><input id="sec-name" v-model="sec.name" required class="w-full font-mono text-xs" /></div>
      <div class="space-y-1"><label for="sec-val">Value</label><input id="sec-val" v-model="sec.value" type="password" required autocomplete="new-password" class="w-full" /></div>
      <p class="text-xs text-muted">Saving an existing name rotates it. The value cannot be read back.</p>
      <ErrorText :error="putSecret.error.value" />
    </form>
    <template #footer><Button @click="showSecret = false">Cancel</Button><Button type="submit" form="sec" variant="primary" :loading="putSecret.busy.value">Save</Button></template>
  </Modal>

  <Modal :open="showInt" title="Add HTTP integration" @close="showInt = false">
    <form id="int" class="space-y-3" @submit.prevent="createInt.run()">
      <div class="space-y-1"><label for="int-name">Name</label><input id="int-name" v-model="it.name" required class="w-full font-mono text-xs" /></div>
      <div class="space-y-1"><label for="int-url">Base URL</label><input id="int-url" v-model="it.base_url" required type="url" class="w-full font-mono text-xs" /></div>
      <label class="flex items-center gap-2 font-normal"><input v-model="it.allow_private" type="checkbox" /> Allow private network addresses (also requires server opt-in)</label>
      <ErrorText :error="createInt.error.value" />
    </form>
    <template #footer><Button @click="showInt = false">Cancel</Button><Button type="submit" form="int" variant="primary" :loading="createInt.busy.value">Add</Button></template>
  </Modal>

  <Modal :open="!!cloneFrom" title="Clone device from snapshot" @close="cloneFrom = null">
    <form id="clone" class="space-y-3" @submit.prevent="clone.run()">
      <div class="space-y-1"><label for="clone-name">New device name</label><input id="clone-name" v-model="cloneName" required class="w-full" /></div>
      <label class="flex items-start gap-2 font-normal">
        <input id="clone-fresh" v-model="cloneFresh" type="checkbox" class="mt-1" />
        <span>
          Fresh on every start
          <span class="block text-sm text-muted">
            The device starts from the snapshot every time. Anything done on it (apps' data, sign-ins, files, settings) is gone at the next
            start, and the device never saves its memory again, which saves disk space and makes stopping it faster. Applies to real Android (avd) devices; mock devices only record the choice.
          </span>
        </span>
      </label>
      <ErrorText :error="clone.error.value" />
    </form>
    <template #footer><Button @click="cloneFrom = null">Cancel</Button><Button type="submit" form="clone" variant="primary" :loading="clone.busy.value">Clone</Button></template>
  </Modal>
</template>
