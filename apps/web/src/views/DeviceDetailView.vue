<script setup lang="ts">
import { computed, ref } from 'vue'
import { useRouter } from 'vue-router'
import { api } from '@/api/client'
import type { AIProposalSet, AIAction, App, Device, DeviceApp } from '@/api/types'
import { useSession } from '@/stores/session'
import { useAction, useResource } from '@/composables/useResource'
import { onTenantEvent } from '@/composables/events'
import { toast } from '@/composables/toast'
import { dateTime, labelsToText, mb, parseLabels, relTime } from '@/lib/format'
import { canStart, canStop } from '@/lib/state'
import PageHeader from '@/components/ui/PageHeader.vue'
import Button from '@/components/ui/Button.vue'
import Badge from '@/components/ui/Badge.vue'
import MockBadge from '@/components/ui/MockBadge.vue'
import Card from '@/components/ui/Card.vue'
import Tabs from '@/components/ui/Tabs.vue'
import StateView from '@/components/ui/StateView.vue'
import ErrorText from '@/components/ui/ErrorText.vue'
import ConfirmDialog from '@/components/ui/ConfirmDialog.vue'
import LiveScreen from '@/components/devices/LiveScreen.vue'
import ConditionsCard from '@/components/devices/ConditionsCard.vue'

const props = defineProps<{ id: string }>()
const s = useSession()
const router = useRouter()
const tab = ref('overview')
const tabs = [
  { id: 'overview', label: 'Overview' },
  { id: 'live', label: 'Live' },
  { id: 'apps', label: 'Apps' },
  { id: 'snapshots', label: 'Snapshots' },
  { id: 'ai', label: 'AI assist' },
]

const dev = useResource(() => api.get<Device>(`/devices/${props.id}`), { pollMs: 3000 })
const apps = useResource(() => api.get<{ items: DeviceApp[] }>(`/devices/${props.id}/apps`), { pollMs: 5000 })
const catalog = useResource(() => api.get<{ items: App[] }>('/apps'))
onTenantEvent((e) => {
  if (e.id === props.id) void dev.reload(true)
})

const action = useAction(async (a: string) => {
  await api.post(`/devices/${props.id}/actions`, { action: a })
  toast(`${a.replace('_', ' ')} requested`)
  await dev.reload(true)
})

// Reset to the template this device was cloned from
const showReset = ref(false)
const reset = useAction(async () => {
  await api.post(`/devices/${props.id}/actions`, { action: 'reset' })
  showReset.value = false
  toast('Resetting to template')
  await dev.reload(true)
})

// Delete
const showDelete = ref(false)
const del = useAction(async () => {
  const d = dev.data.value
  if (!d) return
  await api.del(`/devices/${props.id}?confirm=${encodeURIComponent(d.name)}`)
  toast(`Deleting ${d.name}`)
  await router.push('/devices')
})

// Labels
const editingLabels = ref(false)
const labelText = ref('')
const labelErr = ref<unknown>(null)
async function saveLabels() {
  const parsed = parseLabels(labelText.value)
  if (typeof parsed === 'string') {
    labelErr.value = parsed
    return
  }
  try {
    await api.patch(`/devices/${props.id}`, { labels: parsed })
    editingLabels.value = false
    await dev.reload(true)
  } catch (e) {
    labelErr.value = e
  }
}

// Apps
const installId = ref('')
const install = useAction(async () => {
  await api.post(`/devices/${props.id}/apps`, { app_id: installId.value })
  toast('Install requested')
  await apps.reload(true)
})
const appAction = useAction(async (appId: string, act: 'launch' | 'stop') => {
  await api.post(`/devices/${props.id}/apps/${appId}/${act}`)
  toast(`${act} requested`)
})
const installable = computed(() => (catalog.data.value?.items ?? []).filter((a) => a.approved))

// Snapshots
const snapName = ref('')
// Why this device cannot be snapshotted right now ('' when it can).
const snapshotBlocked = computed(() => {
  const d = dev.data.value
  if (!d) return ''
  if (d.engine === 'redroid') return 'Redroid cannot take snapshots yet.'
  if (d.secrets_used)
    return 'This device has typed a workflow secret, so it cannot become a template: every clone would get a copy. Create a new device for templates and keep secrets off it.'
  if (d.state !== 'stopped') return 'Stop the device first: a snapshot is taken from a stopped device.'
  return ''
})
const snapshot = useAction(async () => {
  await api.post(`/devices/${props.id}/snapshots`, { name: snapName.value })
  toast('Snapshot requested')
  snapName.value = ''
})

// AI assist
const goal = ref('')
const proposal = ref<(AIProposalSet & { note?: string; rejected?: AIAction[] }) | null>(null)
const propose = useAction(async () => {
  const out = await api.post<AIProposalSet & { note?: string; rejected?: AIAction[] }>(`/devices/${props.id}/ai/propose`, { goal: goal.value })
  proposal.value = { ...out, status: 'proposed' }
})
const decide = useAction(async (index: number, decision: 'approve' | 'reject') => {
  if (!proposal.value) return
  await api.post(`/ai/proposals/${proposal.value.id}/${decision}`, { index })
  toast(decision === 'approve' ? 'Approved action sent to the device' : 'Proposal rejected')
  proposal.value = { ...proposal.value, status: decision === 'approve' ? 'approved' : 'rejected' }
})

const spec = computed(() => dev.data.value?.observed_spec ?? dev.data.value?.requested_spec ?? null)
// Peripherals come from the template (the request); engines do not report them back.
const peripherals = computed(() => dev.data.value?.requested_spec?.hardware ?? null)
const onOff = (v: boolean) => (v ? 'yes' : 'no')
const cameraText = (p: { camera_back: string; camera_front: string }) =>
  [p.camera_back !== 'none' && 'back', p.camera_front !== 'none' && 'front'].filter(Boolean).join(' + ') || 'none'
</script>

<template>
  <StateView :loading="dev.loading.value" :error="dev.error.value" @retry="dev.reload()">
    <template v-if="dev.data.value">
      <PageHeader :title="dev.data.value.name">
        <template v-if="s.can('device.operate')">
          <Button :disabled="!canStart(dev.data.value)" :loading="action.busy.value" @click="action.run('start')">Start</Button>
          <Button :disabled="!canStop(dev.data.value)" :loading="action.busy.value" @click="action.run('stop')">Stop</Button>
          <Button :disabled="dev.data.value.state !== 'running'" :loading="action.busy.value" @click="action.run('restart')">Restart</Button>
          <Button v-if="dev.data.value.quarantined" variant="primary" @click="action.run('clear_quarantine')">Clear quarantine</Button>
        </template>
        <Button
          v-if="s.can('device.manage') && dev.data.value.from_snapshot_id"
          :disabled="dev.data.value.state === 'provisioning' || dev.data.value.state === 'deleting'"
          title="Discard everything since this device was created from its template"
          @click="showReset = true"
        >
          Reset to template
        </Button>
        <Button v-if="s.can('device.manage')" variant="danger" @click="showDelete = true">Delete</Button>
      </PageHeader>
      <div class="-mt-3 mb-4 flex flex-wrap items-center gap-2 text-sm">
        <Badge :state="dev.data.value.state" />
        <MockBadge v-if="dev.data.value.is_mock" />
        <Badge v-if="dev.data.value.quarantined" tone="danger">quarantined</Badge>
        <Badge
          v-if="dev.data.value.requested_spec?.fresh_start"
          tone="info"
          title="Starts from its snapshot every time: anything done on it is gone at the next start"
          data-testid="fresh-start"
        >
          fresh on every start
        </Badge>
        <span class="text-muted">engine {{ dev.data.value.engine }} · desired {{ dev.data.value.desired_state }} · on {{ dev.data.value.worker_name ?? '—' }}</span>
        <Badge v-if="dev.data.value.worker_status && dev.data.value.worker_status !== 'online'" :state="dev.data.value.worker_status">worker {{ dev.data.value.worker_status }}</Badge>
        <Badge v-if="dev.data.value.lease" tone="info">leased by {{ dev.data.value.lease.holder_kind }}</Badge>
      </div>
      <ErrorText :error="action.error.value" />
      <p v-if="dev.data.value.state === 'unknown'" class="mb-3 rounded-md bg-warn/10 px-3 py-2 text-sm text-warn">
        The worker stopped reporting. The device's real state is unknown until the worker reconnects and reconciles its inventory.
      </p>
      <p v-if="dev.data.value.last_error" class="mb-3 rounded-md bg-danger/10 px-3 py-2 text-sm text-danger">{{ dev.data.value.last_error }}</p>

      <Tabs v-model="tab" :tabs="tabs" />

      <div v-if="tab === 'overview'" class="grid grid-cols-1 gap-4 lg:grid-cols-2">
        <Card title="Specification" :subtitle="dev.data.value.observed_spec ? 'Observed on the worker' : 'Requested (not yet observed)'">
          <dl v-if="spec" class="grid grid-cols-2 gap-x-2 gap-y-1.5 text-sm [&_dd]:min-w-0 [&_dd]:break-words">
            <dt class="text-muted">Profile</dt><dd>{{ dev.data.value.profile_name }}</dd>
            <dt class="text-muted">Image</dt><dd>{{ dev.data.value.image_name }}</dd>
            <dt class="text-muted">CPU</dt><dd>{{ spec.cpu_cores }} vCPU</dd>
            <dt class="text-muted">Memory</dt><dd>{{ mb(spec.ram_mb) }}</dd>
            <dt class="text-muted">Disk</dt><dd>{{ spec.disk_gb }} GB</dd>
            <dt class="text-muted">Screen</dt><dd>{{ spec.width }}×{{ spec.height }} @ {{ spec.dpi }} dpi</dd>
            <dt class="text-muted">ABI</dt><dd>{{ spec.abi }}</dd>
            <dt class="text-muted">Android</dt><dd>{{ spec.android_version }}</dd>
            <template v-if="peripherals">
              <dt class="text-muted">Cameras</dt><dd>{{ cameraText(peripherals) }}</dd>
              <dt class="text-muted">Sensors</dt><dd>{{ peripherals.sensors.length ? peripherals.sensors.join(', ') : 'none' }}</dd>
              <dt class="text-muted">GPS · battery · audio</dt><dd>{{ onOff(peripherals.gps) }} · {{ onOff(peripherals.battery) }} · {{ onOff(peripherals.audio) }}</dd>
              <dt class="text-muted">Screen behaviour</dt><dd>{{ peripherals.orientation }}, {{ peripherals.navigation === 'buttons' ? '3-button' : 'gesture' }} nav, {{ peripherals.cutout.replace('_', ' ') }} cutout, {{ peripherals.refresh_hz }} Hz</dd>
            </template>
            <dt class="text-muted">Restarts (window)</dt><dd>{{ dev.data.value.restart_count }}</dd>
            <dt class="text-muted">Used secrets</dt><dd>{{ dev.data.value.secrets_used ? 'yes (cannot be a snapshot template)' : 'no' }}</dd>
            <dt class="text-muted">Created</dt><dd>{{ dateTime(dev.data.value.created_at) }}</dd>
          </dl>
        </Card>
        <Card title="Labels">
          <template #actions>
            <Button v-if="s.can('device.manage') && !editingLabels" size="sm" @click="(labelText = labelsToText(dev.data.value.labels)), (editingLabels = true)">Edit</Button>
          </template>
          <form v-if="editingLabels" class="space-y-2" @submit.prevent="saveLabels">
            <label for="labels" class="sr-only">Labels</label>
            <input id="labels" v-model="labelText" class="w-full" placeholder="pool=qa, team=mobile" />
            <ErrorText :error="labelErr" />
            <div class="flex gap-2"><Button type="submit" size="sm" variant="primary">Save</Button><Button size="sm" @click="editingLabels = false">Cancel</Button></div>
          </form>
          <div v-else class="flex flex-wrap gap-1">
            <span v-for="(v, k) in dev.data.value.labels" :key="k" class="rounded bg-surface px-2 py-0.5 font-mono text-xs">{{ k }}={{ v }}</span>
            <span v-if="!Object.keys(dev.data.value.labels ?? {}).length" class="text-sm text-muted">No labels</span>
          </div>
        </Card>
        <ConditionsCard :device="dev.data.value" :can-operate="s.can('device.operate')" class="lg:col-span-2" @changed="dev.reload(true)" />
        <Card title="Recent operations" class="lg:col-span-2">
          <StateView :empty="!dev.data.value.recent_operations?.length" empty-text="No operations yet">
            <div class="overflow-x-auto">
              <table>
                <thead><tr><th>Kind</th><th>Status</th><th>Error</th><th>Created</th><th>Finished</th></tr></thead>
                <tbody>
                  <tr v-for="o in dev.data.value.recent_operations" :key="o.id">
                    <td class="font-mono text-xs">{{ o.kind }}</td>
                    <td><Badge :state="o.status" /></td>
                    <td class="max-w-80 text-xs text-danger">{{ o.error_code ? `${o.error_code}: ${o.error_message}` : '' }}</td>
                    <td class="text-xs text-muted">{{ relTime(o.created_at) }}</td>
                    <td class="text-xs text-muted">{{ relTime(o.finished_at) }}</td>
                  </tr>
                </tbody>
              </table>
            </div>
          </StateView>
        </Card>
      </div>

      <LiveScreen v-else-if="tab === 'live'" :device="dev.data.value" />

      <div v-else-if="tab === 'apps'" class="space-y-4">
        <Card v-if="s.can('device.operate')" title="Install an approved app" subtitle="Apps approved in the catalog. The device gets exactly the file that was approved.">
          <form class="flex flex-wrap gap-2" @submit.prevent="install.run()">
            <label for="install-app" class="sr-only">App</label>
            <select id="install-app" v-model="installId" required class="min-w-64">
              <option value="" disabled>Choose an app…</option>
              <option v-for="a in installable" :key="a.id" :value="a.id">{{ a.package_name }} {{ a.version_name }}{{ a.builtin ? ' (built-in, mock only)' : '' }}</option>
            </select>
            <Button type="submit" variant="primary" :loading="install.busy.value" :disabled="dev.data.value.state !== 'running'">Install</Button>
          </form>
          <p v-if="dev.data.value.state !== 'running'" class="mt-2 text-xs text-muted">Start the device to install apps.</p>
          <ErrorText :error="install.error.value" class="mt-2" />
        </Card>
        <Card title="Installed apps">
          <StateView :loading="apps.loading.value" :error="apps.error.value" :empty="!apps.data.value?.items.length" empty-text="No apps installed through DroidFleet" @retry="apps.reload()">
            <div class="overflow-x-auto">
              <table>
                <thead><tr><th>Package</th><th>Version</th><th>Status</th><th>SHA-256</th><th></th></tr></thead>
                <tbody>
                  <tr v-for="a in apps.data.value?.items" :key="a.app_id">
                    <td class="font-mono text-xs">{{ a.package_name }}</td>
                    <td>{{ a.version_name }}</td>
                    <td><Badge :state="a.status" /><div v-if="a.error" class="text-xs text-danger">{{ a.error }}</div></td>
                    <td class="font-mono text-xs text-muted">{{ a.sha256.slice(0, 12) }}…</td>
                    <td class="whitespace-nowrap text-right">
                      <template v-if="s.can('device.operate') && a.status === 'installed'">
                        <Button size="sm" :disabled="dev.data.value.state !== 'running'" @click="appAction.run(a.app_id, 'launch')">Launch</Button>
                        <Button size="sm" variant="ghost" :disabled="dev.data.value.state !== 'running'" @click="appAction.run(a.app_id, 'stop')">Stop</Button>
                      </template>
                    </td>
                  </tr>
                </tbody>
              </table>
            </div>
          </StateView>
          <ErrorText :error="appAction.error.value" class="mt-2" />
        </Card>
      </div>

      <Card v-else-if="tab === 'snapshots'" title="Snapshot this device" subtitle="Clean templates only: the device must be stopped and must never have used workflow secrets.">
        <form v-if="s.can('device.manage')" class="flex flex-wrap gap-2" @submit.prevent="snapshot.run()">
          <label for="snap-name" class="sr-only">Snapshot name</label>
          <input id="snap-name" v-model="snapName" required placeholder="baseline-2026-12" class="min-w-64" />
          <Button type="submit" variant="primary" :loading="snapshot.busy.value" :disabled="!!snapshotBlocked">Take snapshot</Button>
        </form>
        <p v-if="snapshotBlocked" class="mt-2 rounded-md bg-surface px-3 py-2 text-sm" data-testid="snapshot-blocked">{{ snapshotBlocked }}</p>
        <p class="mt-2 text-xs text-muted">
          Snapshots work on real Android (emulator) and the simulated engine, not yet on Redroid. Make clones from a snapshot on the Catalog page.
        </p>
        <ErrorText :error="snapshot.error.value" class="mt-2" />
      </Card>

      <div v-else-if="tab === 'ai'" class="space-y-4">
        <Card title="AI assist (optional)" subtitle="Proposes UI actions from the current screen. Nothing runs until you approve a specific action.">
          <form class="flex flex-wrap gap-2" @submit.prevent="propose.run()">
            <label for="goal" class="sr-only">Goal</label>
            <input id="goal" v-model="goal" required maxlength="300" placeholder="e.g. add one item to the list" class="min-w-80 flex-1" />
            <Button type="submit" variant="primary" :loading="propose.busy.value" :disabled="!s.can('ai.propose') || dev.data.value.state !== 'running'">Propose</Button>
          </form>
          <p class="mt-2 text-xs text-muted">
            Screen text is treated as untrusted data. Proposals are schema-validated, checked against the visible screen and policy; sensitive actions (passwords,
            payments, account changes) always need approval.
          </p>
          <ErrorText :error="propose.error.value" class="mt-2" />
        </Card>
        <Card v-if="proposal" :title="`Proposals for “${goal}”`" :subtitle="proposal.note">
          <ul class="divide-y divide-line">
            <li v-for="(p, i) in proposal.proposals" :key="i" class="flex flex-wrap items-start justify-between gap-2 py-2 text-sm">
              <div>
                <span class="font-mono">{{ p.action }}</span>
                <span v-if="p.selector" class="ml-1 font-mono text-xs text-muted">{{ JSON.stringify(p.selector) }}</span>
                <span v-if="p.key" class="ml-1 font-mono text-xs">{{ p.key }}</span>
                <span v-if="p.text" class="ml-1 font-mono text-xs">"{{ p.text }}"</span>
                <div class="text-xs text-muted">{{ p.rationale }} · confidence {{ Math.round(p.confidence * 100) }}%</div>
                <Badge :tone="p.policy === 'blocked' ? 'danger' : p.policy === 'requires_approval' ? 'warn' : 'ok'" class="mt-1">{{ p.policy.replace('_', ' ') }}</Badge>
                <Badge v-if="p.sensitive" tone="danger" class="ml-1 mt-1">sensitive</Badge>
              </div>
              <div v-if="proposal.status === 'proposed' && p.policy !== 'blocked'" class="flex gap-1">
                <Button size="sm" variant="primary" :loading="decide.busy.value" @click="decide.run(i, 'approve')">Approve & run</Button>
                <Button size="sm" @click="decide.run(i, 'reject')">Reject</Button>
              </div>
            </li>
          </ul>
          <p v-if="proposal.rejected?.length" class="mt-2 text-xs text-muted">{{ proposal.rejected.length }} proposal(s) were discarded by validation.</p>
          <ErrorText :error="decide.error.value" class="mt-2" />
        </Card>
      </div>

      <ConfirmDialog
        :open="showReset"
        title="Reset to template"
        :message="`${dev.data.value.name} goes back to its template: apps and changes made since are discarded, and app data is cleared. It ends stopped.`"
        confirm-label="Reset device"
        :busy="reset.busy.value"
        :error="reset.error.value"
        @close="showReset = false"
        @confirm="reset.run()"
      />
      <ConfirmDialog
        :open="showDelete"
        title="Delete device"
        :message="`This permanently deletes ${dev.data.value.name} and its data on the worker.`"
        :type-to-confirm="dev.data.value.name"
        confirm-label="Delete device"
        :busy="del.busy.value"
        :error="del.error.value"
        @close="showDelete = false"
        @confirm="del.run()"
      />
    </template>
  </StateView>
</template>
