<script setup lang="ts">
import { computed, reactive, ref } from 'vue'
import { api } from '@/api/client'
import type { App, HardwarePreset, Image, Integration, Profile, SecretRef, Worker } from '@/api/types'
import { availability, canRun, samePeripherals } from '@/lib/availability'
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
import TemplateDialog from '@/components/catalog/TemplateDialog.vue'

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
  { id: 'profiles', label: 'Hardware templates' },
  { id: 'images', label: 'Android images' },
  { id: 'apps', label: 'Apps' },
  { id: 'snapshots', label: 'Snapshots' },
  { id: 'secrets', label: 'Secrets' },
  { id: 'integrations', label: 'HTTP integrations' },
]

const profiles = useResource(() => api.get<{ items: Profile[] }>('/profiles'))
const presets = useResource(() => api.get<{ items: HardwarePreset[] }>('/hardware-presets'))
const images = useResource(() => api.get<{ items: Image[] }>('/images'))
// Whether each image can run on this computer (or the online workers) right now; null while unknown.
const workersList = useResource(() => api.get<{ items: Worker[] }>('/workers'))
const avail = computed(() => (workersList.data.value ? availability(workersList.data.value.items) : null))
const apps = useResource(() => api.get<{ items: App[] }>('/apps'))
const secrets = useResource(() => api.get<{ items: SecretRef[] }>('/secrets'))
const integrations = useResource(() => api.get<{ items: Integration[] }>('/integrations'))
const snapshots = useResource(() => api.get<{ items: Snapshot[] }>('/snapshots'), { pollMs: 5000 })

// Hardware templates
const tpl = reactive<{ open: boolean; mode: 'new' | 'edit' | 'duplicate'; source: Profile | null }>({ open: false, mode: 'new', source: null })
const openTemplate = (mode: 'new' | 'edit' | 'duplicate', source: Profile | null = null) => Object.assign(tpl, { open: true, mode, source })
const presetName = (id?: string) => presets.data.value?.items.find((p) => p.id === id)?.name
async function templateSaved(p: Profile) {
  tpl.open = false
  toast(tpl.mode === 'edit' ? `Template ${p.name} saved` : `Template ${p.name} created`)
  await profiles.reload(true)
}
const setDefault = useAction(async (p: Profile) => {
  await api.post(`/profiles/${p.id}/default`, {})
  toast(`New devices now start from ${p.name}`)
  await profiles.reload(true)
})
const resetTemplate = useAction(async (p: Profile) => {
  await api.post(`/profiles/${p.id}/reset`, {})
  toast(`${p.name} is back to ${presetName(p.preset) ?? 'its preset'}`)
  await profiles.reload(true)
})
const delProfile = useAction(async (p: Profile) => {
  await api.del(`/profiles/${p.id}`)
  await profiles.reload(true)
})
// Reset is offered only when a preset-made template no longer matches its preset.
function differsFromPreset(p: Profile): boolean {
  const pre = presets.data.value?.items.find((x) => x.id === p.preset)
  if (!pre) return false
  return (['cpu_cores', 'ram_mb', 'disk_gb', 'width', 'height', 'dpi'] as const).some((k) => p[k] !== pre[k]) || !samePeripherals(p.hardware, pre.peripherals)
}
const ramText = (mb: number) => (mb % 1024 === 0 ? `${mb / 1024} GB` : `${mb} MB`)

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

  <Card
    v-if="tab === 'profiles'"
    title="Hardware templates"
    subtitle="The hardware a new device gets: screen, memory, CPUs and storage. The Android version comes from the image."
  >
    <template #actions><Button v-if="s.can('catalog.manage')" size="sm" variant="primary" @click="openTemplate('new')">New template</Button></template>
    <StateView :loading="profiles.loading.value" :error="profiles.error.value" :empty="!profiles.data.value?.items.length" @retry="profiles.reload()">
      <div class="overflow-x-auto">
        <table data-testid="templates">
          <thead><tr><th>Name</th><th>Class</th><th>CPU</th><th>RAM</th><th>Storage</th><th>Screen</th><th>ABI</th><th>Devices</th><th></th></tr></thead>
          <tbody>
            <tr v-for="p in profiles.data.value?.items" :key="p.id">
              <td class="whitespace-nowrap font-medium">
                {{ p.name }} <Badge v-if="p.is_default" tone="info" data-testid="default-template">default</Badge>
              </td>
              <td class="text-muted">{{ presetName(p.preset) ?? 'Custom' }}</td>
              <td class="whitespace-nowrap">{{ p.cpu_cores }}</td><td class="whitespace-nowrap">{{ ramText(p.ram_mb) }}</td><td class="whitespace-nowrap">{{ p.disk_gb }} GB</td>
              <td class="whitespace-nowrap">{{ p.width }}×{{ p.height }} @{{ p.dpi }}</td><td class="whitespace-nowrap">{{ p.abi }}</td><td>{{ p.device_count ?? 0 }}</td>
              <td class="whitespace-nowrap text-right">
                <template v-if="s.can('catalog.manage')">
                  <Button size="sm" variant="ghost" @click="openTemplate('edit', p)">Edit</Button>
                  <Button size="sm" variant="ghost" @click="openTemplate('duplicate', p)">Duplicate</Button>
                  <Button v-if="!p.is_default" size="sm" variant="ghost" @click="setDefault.run(p)">Set default</Button>
                  <Button v-if="differsFromPreset(p)" size="sm" variant="ghost" :title="`Back to ${presetName(p.preset)}`" @click="resetTemplate.run(p)">Reset</Button>
                  <Button size="sm" variant="ghost" :disabled="!!p.device_count" :title="p.device_count ? 'Used by devices' : ''" @click="delProfile.run(p)">Delete</Button>
                </template>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
      <ErrorText :error="delProfile.error.value ?? setDefault.error.value ?? resetTemplate.error.value" />
    </StateView>
  </Card>

  <Card v-else-if="tab === 'images'" title="Android images" subtitle="Images must be license-reviewed and approved before devices can use them.">
    <template #actions><Button v-if="s.can('catalog.manage')" size="sm" variant="primary" @click="showImage = true">Register image</Button></template>
    <StateView :loading="images.loading.value" :error="images.error.value" :empty="!images.data.value?.items.length" @retry="images.reload()">
      <div class="overflow-x-auto">
        <table>
          <thead><tr><th>Name</th><th>Engine</th><th>ABI</th><th>Android</th><th>Source</th><th>Licence review</th><th>{{ s.localMode ? 'On this computer' : 'On workers' }}</th><th></th></tr></thead>
          <tbody>
            <tr v-for="i in images.data.value?.items" :key="i.id">
              <td class="font-medium">{{ i.name }}</td><td>{{ i.engine }}</td><td>{{ i.abi }}</td><td>{{ i.android_version }}</td>
              <td class="max-w-64 truncate font-mono text-xs" :title="i.source_ref">{{ i.source_ref }}</td>
              <td><Badge :tone="i.approved ? 'ok' : 'warn'">{{ i.approved ? 'approved' : 'pending review' }}</Badge></td>
              <td data-testid="image-runs-here">
                <Badge v-if="!avail" tone="info">checking…</Badge>
                <Badge v-else-if="canRun(i, avail)" tone="ok">ready</Badge>
                <span v-else class="text-xs text-muted">
                  {{ i.engine === 'avd' ? 'not installed' : 'not available' }}
                  <RouterLink v-if="i.engine === 'avd' && s.localMode" to="/setup/android" class="ml-1 text-brand hover:underline">Set up</RouterLink>
                </span>
              </td>
              <td class="text-right">
                <Button v-if="s.can('catalog.manage') && !i.approved" size="sm" @click="(approveTarget = i), (licenseReviewed = false)">Approve…</Button>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </StateView>
  </Card>

  <Card v-else-if="tab === 'apps'" title="Apps" subtitle="Only approved apps can be installed. Each install is checked against the exact file that was approved.">
    <template #actions><Button v-if="s.can('catalog.manage')" size="sm" variant="primary" @click="showUpload = true">Upload APK</Button></template>
    <StateView :loading="apps.loading.value" :error="apps.error.value" :empty="!apps.data.value?.items.length" @retry="apps.reload()">
      <div class="overflow-x-auto">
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
      </div>
    </StateView>
  </Card>

  <Card v-else-if="tab === 'snapshots'" title="Snapshots" subtitle="Clean device templates. Clone to create new devices from a known state.">
    <StateView :loading="snapshots.loading.value" :error="snapshots.error.value" :empty="!snapshots.data.value?.items.length" empty-text="No snapshots" empty-hint="Take one from a stopped device's Snapshots tab." @retry="snapshots.reload()">
      <div class="overflow-x-auto">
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
      </div>
    </StateView>
  </Card>

  <Card v-else-if="tab === 'secrets'" title="Secrets" subtitle="Encrypted at rest (AES-256-GCM). Values are write-only and resolved by the worker only for steps that reference them.">
    <template #actions><Button v-if="s.can('secret.manage')" size="sm" variant="primary" @click="showSecret = true">Add / rotate secret</Button></template>
    <StateView :loading="secrets.loading.value" :error="secrets.error.value" :empty="!secrets.data.value?.items.length" @retry="secrets.reload()">
      <div class="overflow-x-auto">
        <table>
          <thead><tr><th>Name</th><th>Created</th><th>Rotated</th><th></th></tr></thead>
          <tbody>
            <tr v-for="x in secrets.data.value?.items" :key="x.id">
              <td class="font-mono text-xs">{{ x.name }}</td><td class="text-xs text-muted">{{ relTime(x.created_at) }}</td><td class="text-xs text-muted">{{ relTime(x.rotated_at) }}</td>
              <td class="text-right"><Button v-if="s.can('secret.manage')" size="sm" variant="ghost" @click="delSecret.run(x)">Delete</Button></td>
            </tr>
          </tbody>
        </table>
      </div>
      <ErrorText :error="delSecret.error.value" />
    </StateView>
  </Card>

  <Card v-else-if="tab === 'integrations'" title="HTTP integrations" subtitle="The only hosts workflows may call. Requests go through the control plane with SSRF protection.">
    <template #actions><Button v-if="s.can('catalog.manage')" size="sm" variant="primary" @click="showInt = true">Add integration</Button></template>
    <StateView :loading="integrations.loading.value" :error="integrations.error.value" :empty="!integrations.data.value?.items.length" empty-text="No integrations" @retry="integrations.reload()">
      <div class="overflow-x-auto">
        <table>
          <thead><tr><th>Name</th><th>Base URL</th><th>Private networks</th><th></th></tr></thead>
          <tbody>
            <tr v-for="x in integrations.data.value?.items" :key="x.id">
              <td class="font-mono text-xs">{{ x.name }}</td><td class="font-mono text-xs">{{ x.base_url }}</td><td>{{ x.allow_private ? 'allowed' : 'blocked' }}</td>
              <td class="text-right"><Button v-if="s.can('catalog.manage')" size="sm" variant="ghost" @click="delInt.run(x)">Delete</Button></td>
            </tr>
          </tbody>
        </table>
      </div>
    </StateView>
  </Card>

  <!-- Dialogs -->
  <TemplateDialog
    :open="tpl.open"
    :mode="tpl.mode"
    :source="tpl.source"
    :presets="presets.data.value?.items ?? []"
    @close="tpl.open = false"
    @saved="templateSaved"
  />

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
