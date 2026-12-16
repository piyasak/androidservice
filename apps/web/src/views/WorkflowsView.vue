<script setup lang="ts">
import { ref } from 'vue'
import { useRouter } from 'vue-router'
import { api } from '@/api/client'
import type { WorkflowSummary } from '@/api/types'
import { useSession } from '@/stores/session'
import { useAction, useResource } from '@/composables/useResource'
import { relTime } from '@/lib/format'
import PageHeader from '@/components/ui/PageHeader.vue'
import Button from '@/components/ui/Button.vue'
import Badge from '@/components/ui/Badge.vue'
import Modal from '@/components/ui/Modal.vue'
import StateView from '@/components/ui/StateView.vue'
import ErrorText from '@/components/ui/ErrorText.vue'

const s = useSession()
const router = useRouter()
const list = useResource(() => api.get<{ items: WorkflowSummary[] }>('/workflows'))
const show = ref(false)
const name = ref('')
const description = ref('')
const create = useAction(async () => {
  const out = await api.post<{ id: string }>('/workflows', { name: name.value, description: description.value })
  await router.push(`/workflows/${out.id}`)
})
</script>

<template>
  <PageHeader title="Workflows" description="Versioned automation graphs. Publish to run; published versions are immutable.">
    <Button v-if="s.can('workflow.edit')" variant="primary" @click="show = true">New workflow</Button>
  </PageHeader>
  <div class="overflow-x-auto rounded-lg border border-line bg-panel">
    <StateView :loading="list.loading.value" :error="list.error.value" :empty="!list.data.value?.items.length" empty-text="No workflows" empty-hint="Create one, or record one from a device's Live tab." @retry="list.reload()">
      <table>
        <thead><tr><th>Name</th><th>Latest</th><th>Published</th><th>Updated</th></tr></thead>
        <tbody>
          <tr v-for="w in list.data.value?.items" :key="w.id" class="hover:bg-surface">
            <td>
              <RouterLink :to="`/workflows/${w.id}`" class="font-medium text-brand hover:underline">{{ w.name }}</RouterLink>
              <div class="max-w-xl truncate text-xs text-muted">{{ w.description }}</div>
            </td>
            <td>v{{ w.latest_version }}</td>
            <td><Badge v-if="w.published_version" tone="ok">v{{ w.published_version }}</Badge><Badge v-else tone="muted">draft only</Badge></td>
            <td class="text-xs text-muted">{{ relTime(w.updated_at) }}</td>
          </tr>
        </tbody>
      </table>
    </StateView>
  </div>
  <Modal :open="show" title="New workflow" @close="show = false">
    <form id="nwf" class="space-y-3" @submit.prevent="create.run()">
      <div class="space-y-1"><label for="wf-name">Name</label><input id="wf-name" v-model="name" required maxlength="63" class="w-full" /></div>
      <div class="space-y-1"><label for="wf-desc">Description</label><textarea id="wf-desc" v-model="description" rows="2" class="w-full" /></div>
      <ErrorText :error="create.error.value" />
    </form>
    <template #footer><Button @click="show = false">Cancel</Button><Button type="submit" form="nwf" variant="primary" :loading="create.busy.value">Create</Button></template>
  </Modal>
</template>
