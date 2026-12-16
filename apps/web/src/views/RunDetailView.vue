<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { api } from '@/api/client'
import type { RunDetail } from '@/api/types'
import { useSession } from '@/stores/session'
import { useAction, useResource } from '@/composables/useResource'
import { onTenantEvent } from '@/composables/events'
import { toast } from '@/composables/toast'
import { dateTime, duration } from '@/lib/format'
import { terminalRunStates } from '@/lib/state'
import { nodeTitle } from '@/lib/nodeMeta'
import PageHeader from '@/components/ui/PageHeader.vue'
import Button from '@/components/ui/Button.vue'
import Badge from '@/components/ui/Badge.vue'
import MockBadge from '@/components/ui/MockBadge.vue'
import Card from '@/components/ui/Card.vue'
import StateView from '@/components/ui/StateView.vue'
import ErrorText from '@/components/ui/ErrorText.vue'
import ArtifactImage from '@/components/workflow/ArtifactImage.vue'
import { stepText } from '@/lib/stepText'

const props = defineProps<{ id: string }>()
const s = useSession()
const router = useRouter()
const run = useResource(() => api.get<RunDetail>(`/runs/${props.id}`), { pollMs: 2000 })
onTenantEvent((e) => {
  if (e.id === props.id) void run.reload(true)
})
const active = ref<string | null>(null)
watch(
  () => run.data.value?.devices,
  (d) => {
    if (d?.length && !d.some((x) => x.id === active.value)) active.value = d[0].id
  },
)
const device = computed(() => run.data.value?.devices.find((d) => d.id === active.value) ?? null)
const terminal = computed(() => terminalRunStates.has(run.data.value?.status ?? '') || run.data.value?.status === 'partial')

const cancel = useAction(async () => {
  await api.post(`/runs/${props.id}/cancel`)
  toast('Cancelling run')
  await run.reload(true)
})
const retry = useAction(async () => {
  const out = await api.post<{ run_id: string }>(`/runs/${props.id}/retry`)
  await router.push(`/runs/${out.run_id}`)
})
const decide = useAction(async (stepId: string, d: 'approve' | 'reject') => {
  await api.post(`/runs/${props.id}/steps/${stepId}/${d}`)
  toast(d === 'approve' ? 'Approved' : 'Rejected')
  await run.reload(true)
})

const hasOutput = (o: Record<string, unknown> | null) => !!o && Object.keys(o).length > 0
</script>

<template>
  <StateView :loading="run.loading.value" :error="run.error.value" @retry="run.reload()">
    <template v-if="run.data.value">
      <PageHeader :title="`${run.data.value.workflow_name} · v${run.data.value.version}`" :description="`Run ${run.data.value.correlation_id} · ${run.data.value.trigger}`">
        <Button v-if="s.can('run.execute') && !terminal" variant="danger" :loading="cancel.busy.value" :disabled="run.data.value.status === 'cancelling'" @click="cancel.run()">Cancel run</Button>
        <Button v-if="s.can('run.execute') && terminal" :loading="retry.busy.value" @click="retry.run()">Retry (same version)</Button>
        <RouterLink :to="`/workflows/${run.data.value.workflow_id}`" class="text-sm text-brand underline">Open workflow</RouterLink>
      </PageHeader>
      <ErrorText :error="cancel.error.value ?? retry.error.value ?? decide.error.value" class="mb-3" />
      <div class="mb-4 flex flex-wrap items-center gap-3 text-sm">
        <Badge :state="run.data.value.status" />
        <span class="text-muted">created {{ dateTime(run.data.value.created_at) }}</span>
        <span class="text-muted">duration {{ duration(run.data.value.started_at, run.data.value.finished_at) }}</span>
        <span class="text-muted">concurrency {{ run.data.value.concurrency }}</span>
        <span v-if="run.data.value.retry_of" class="text-muted">retry of <RouterLink :to="`/runs/${run.data.value.retry_of}`" class="underline">previous run</RouterLink></span>
      </div>
      <p v-if="run.data.value.status === 'needs_reconciliation' || run.data.value.devices.some((d) => d.status === 'needs_reconciliation')" class="mb-3 rounded-md bg-danger/10 px-3 py-2 text-sm text-danger">
        A worker stopped responding mid-run. Non-idempotent steps are not replayed automatically: check the device, then retry the run if appropriate.
      </p>

      <div class="grid gap-4 lg:grid-cols-[260px_1fr]">
        <Card title="Devices">
          <ul class="space-y-1">
            <li v-for="d in run.data.value.devices" :key="d.id">
              <button class="flex w-full items-center justify-between rounded px-2 py-1.5 text-left text-sm" :class="d.id === active ? 'bg-brand/10' : 'hover:bg-surface'" @click="active = d.id">
                <span>{{ d.device_name }} <MockBadge v-if="d.is_mock" class="ml-1" /></span>
                <Badge :state="d.status" />
              </button>
            </li>
          </ul>
        </Card>
        <Card v-if="device" :title="`Steps on ${device.device_name}`" :subtitle="device.error ?? undefined">
          <StateView :empty="!device.steps.length" empty-text="No steps yet" empty-hint="The device is queued until a lease and a concurrency slot are free.">
            <ol class="space-y-2">
              <li v-for="st in device.steps" :key="st.id" class="rounded border border-line p-2">
                <div class="flex flex-wrap items-center justify-between gap-2 text-sm">
                  <div>
                    <span class="font-mono text-xs text-muted">#{{ st.seq }}</span>
                    <span class="ml-2 font-medium">{{ nodeTitle(st.node_type) }}</span>
                    <span class="ml-1 font-mono text-xs text-muted">{{ st.node_id }}</span>
                    <span v-if="st.attempt > 1" class="ml-1 text-xs text-warn">attempt {{ st.attempt }}</span>
                  </div>
                  <div class="flex items-center gap-2">
                    <span class="text-xs text-muted">{{ duration(st.started_at, st.finished_at) }}</span>
                    <Badge :state="st.status" />
                  </div>
                </div>
                <p v-if="st.error" class="mt-1 text-xs text-danger">{{ st.error }}</p>
                <details v-if="hasOutput(st.output)" class="mt-1 text-xs text-muted">
                  <summary class="cursor-pointer">{{ stepText(st.node_type, st.output) || 'Output' }}</summary>
                  <pre class="mt-1 overflow-x-auto font-mono text-[11px]">{{ JSON.stringify(st.output, null, 2) }}</pre>
                </details>
                <div v-if="st.status === 'waiting_approval' && s.can('run.execute')" class="mt-2 flex gap-2">
                  <Button size="sm" variant="primary" :loading="decide.busy.value" @click="decide.run(st.id, 'approve')">Approve</Button>
                  <Button size="sm" :loading="decide.busy.value" @click="decide.run(st.id, 'reject')">Reject</Button>
                </div>
                <ArtifactImage v-if="st.artifact_id" :id="st.artifact_id" :alt="`Screenshot at step ${st.node_id}`" class="mt-2" />
              </li>
            </ol>
          </StateView>
        </Card>
      </div>
      <Card v-if="Object.keys(run.data.value.inputs ?? {}).length" title="Inputs" class="mt-4">
        <pre class="overflow-x-auto text-xs">{{ JSON.stringify(run.data.value.inputs, null, 2) }}</pre>
      </Card>
    </template>
  </StateView>
</template>
