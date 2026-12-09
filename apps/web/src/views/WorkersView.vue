<script setup lang="ts">
import { ref } from 'vue'
import { api } from '@/api/client'
import type { Worker } from '@/api/types'
import { useSession } from '@/stores/session'
import { useAction, useResource } from '@/composables/useResource'
import { toast } from '@/composables/toast'
import { mb, relTime } from '@/lib/format'
import PageHeader from '@/components/ui/PageHeader.vue'
import Button from '@/components/ui/Button.vue'
import Badge from '@/components/ui/Badge.vue'
import Modal from '@/components/ui/Modal.vue'
import StateView from '@/components/ui/StateView.vue'
import ErrorText from '@/components/ui/ErrorText.vue'
import ConfirmDialog from '@/components/ui/ConfirmDialog.vue'

const s = useSession()
const list = useResource(() => api.get<{ items: Worker[] }>('/workers'), { pollMs: 5000 })

const showToken = ref(false)
const tokenName = ref('')
const ttl = ref(60)
const issued = ref<{ token: string; expires_at: string } | null>(null)
const mint = useAction(async () => {
  issued.value = await api.post('/workers/enrollment-tokens', { name: tokenName.value, ttl_minutes: ttl.value })
})
function openToken() {
  issued.value = null
  tokenName.value = ''
  showToken.value = true
}
async function copy(t: string) {
  await navigator.clipboard?.writeText(t)
  toast('Copied')
}

const drain = useAction(async (w: Worker) => {
  await api.post(`/workers/${w.id}/drain`, { draining: !w.draining })
  toast(w.draining ? `${w.name} accepts new devices again` : `${w.name} is draining: no new placements`)
  await list.reload(true)
})
const revokeTarget = ref<Worker | null>(null)
const revoke = useAction(async () => {
  if (!revokeTarget.value) return
  await api.post(`/workers/${revokeTarget.value.id}/revoke`)
  toast(`${revokeTarget.value.name} revoked`)
  revokeTarget.value = null
  await list.reload(true)
})
</script>

<template>
  <PageHeader title="Workers" description="Hosts that run Android devices. Workers connect outbound; capabilities are probed, never assumed.">
    <Button v-if="s.can('worker.manage')" variant="primary" @click="openToken">Enroll a worker</Button>
  </PageHeader>
  <StateView
    :loading="list.loading.value"
    :error="list.error.value"
    :empty="!list.data.value?.items.length"
    empty-text="No workers enrolled"
    empty-hint="Create an enrollment token and start the worker binary on a Linux host (see docs/runbooks/worker-host-setup.md)."
    @retry="list.reload()"
  >
    <div class="grid gap-4 lg:grid-cols-2">
      <div v-for="w in list.data.value?.items" :key="w.id" class="rounded-lg border border-line bg-panel p-4">
        <div class="flex flex-wrap items-start justify-between gap-2">
          <div>
            <div class="font-medium">{{ w.name }} <Badge :state="w.status" class="ml-1" /> <Badge v-if="w.draining" tone="warn" class="ml-1">draining</Badge></div>
            <div class="text-xs text-muted">{{ w.hostname || '—' }} · {{ w.os }}/{{ w.arch }} · v{{ w.version }} · heartbeat {{ relTime(w.last_heartbeat_at) }}</div>
          </div>
          <div v-if="s.can('worker.manage') && w.status !== 'revoked'" class="flex gap-1">
            <Button size="sm" :loading="drain.busy.value" @click="drain.run(w)">{{ w.draining ? 'Undrain' : 'Drain' }}</Button>
            <Button size="sm" variant="danger" @click="revokeTarget = w">Revoke</Button>
          </div>
        </div>
        <dl v-if="w.resources" class="mt-3 grid grid-cols-3 gap-2 text-xs">
          <div><dt class="text-muted">CPU</dt><dd>{{ w.resources.cpu_count ?? '—' }} cores · load {{ w.resources.load1?.toFixed(2) ?? '—' }}</dd></div>
          <div><dt class="text-muted">Memory avail / total</dt><dd>{{ mb(w.resources.mem_available_mb) }} / {{ mb(w.resources.mem_total_mb) }}</dd></div>
          <div><dt class="text-muted">Disk free</dt><dd>{{ mb(w.resources.disk_free_mb) }}</dd></div>
          <div class="col-span-3">
            <dt class="text-muted">Schedulable memory (allocated / capacity)</dt>
            <dd>
              {{ mb(w.allocated_ram_mb) }} / {{ mb(w.resources.schedulable_mem_mb) }}
              <Badge v-if="w.resources.simulated" tone="warn" class="ml-1">simulated capacity (mock only)</Badge>
            </dd>
          </div>
        </dl>
        <div class="mt-3">
          <div class="text-xs font-medium">Engines</div>
          <ul class="mt-1 space-y-1">
            <li v-for="c in w.capabilities" :key="c.engine" class="text-xs">
              <Badge :tone="c.supported ? 'ok' : 'muted'">{{ c.engine }}</Badge>
              <span class="ml-1 text-muted">{{ c.supported ? (c.abis ?? []).join(', ') : 'unavailable' }}</span>
              <span v-if="c.reasons?.length" class="ml-1 text-muted">— {{ c.reasons.join('; ') }}</span>
            </li>
            <li v-if="!w.capabilities?.length" class="text-xs text-muted">No capability report yet.</li>
          </ul>
        </div>
      </div>
    </div>
  </StateView>

  <Modal :open="showToken" title="Enroll a worker" @close="showToken = false">
    <template v-if="!issued">
      <form id="mint" class="space-y-3" @submit.prevent="mint.run()">
        <div class="space-y-1">
          <label for="tok-name">Token name</label>
          <input id="tok-name" v-model="tokenName" required maxlength="63" class="w-full" placeholder="lab-host-1" />
        </div>
        <div class="space-y-1">
          <label for="tok-ttl">Valid for (minutes)</label>
          <input id="tok-ttl" v-model.number="ttl" type="number" min="5" max="1440" class="w-32" />
        </div>
        <ErrorText :error="mint.error.value" />
      </form>
    </template>
    <template v-else>
      <p class="text-sm">Single-use token. It is shown <b>once</b> and expires {{ relTime(issued.expires_at) }}.</p>
      <div class="flex gap-2">
        <code class="flex-1 overflow-x-auto rounded bg-surface px-2 py-1.5 text-xs">{{ issued.token }}</code>
        <Button size="sm" @click="copy(issued.token)">Copy</Button>
      </div>
      <p class="text-xs text-muted">On the worker host:</p>
      <pre class="overflow-x-auto rounded bg-surface p-2 text-xs">CONTROL_PLANE_URL=https://your-control-plane \
ENROLL_TOKEN=&lt;token&gt; ENGINES=redroid,mock \
./droidfleet-worker</pre>
    </template>
    <template #footer>
      <Button @click="showToken = false">{{ issued ? 'Done' : 'Cancel' }}</Button>
      <Button v-if="!issued" type="submit" form="mint" variant="primary" :loading="mint.busy.value">Create token</Button>
    </template>
  </Modal>
  <ConfirmDialog
    :open="!!revokeTarget"
    title="Revoke worker"
    :message="`Revoking ${revokeTarget?.name} invalidates its credential immediately. Its devices become unknown until re-enrolled.`"
    :type-to-confirm="revokeTarget?.name"
    confirm-label="Revoke"
    :busy="revoke.busy.value"
    :error="revoke.error.value"
    @close="revokeTarget = null"
    @confirm="revoke.run()"
  />
</template>
