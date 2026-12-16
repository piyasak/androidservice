<script setup lang="ts">
import { reactive, ref, watch } from 'vue'
import { RouterLink } from 'vue-router'
import { api } from '@/api/client'
import type { Role, TenantInfo } from '@/api/types'
import { useSession } from '@/stores/session'
import { useAction, useResource } from '@/composables/useResource'
import { toast } from '@/composables/toast'
import { relTime } from '@/lib/format'
import PageHeader from '@/components/ui/PageHeader.vue'
import Card from '@/components/ui/Card.vue'
import Button from '@/components/ui/Button.vue'
import Badge from '@/components/ui/Badge.vue'
import Modal from '@/components/ui/Modal.vue'
import StateView from '@/components/ui/StateView.vue'
import ErrorText from '@/components/ui/ErrorText.vue'
import { androidSetup, shortPath } from '@/api/desktop'

interface Member {
  id: string
  email: string
  display_name: string | null
  disabled: boolean
  role: Role
  created_at: string
}

const s = useSession()
const roles: Role[] = ['owner', 'admin', 'operator', 'viewer', 'auditor']
const android = useResource(() => (s.localMode ? androidSetup.status() : Promise.resolve(null)))
const androidLabel: Record<string, string> = {
  installed: 'Ready',
  needs_setup: 'Not set up',
  installing: 'Installing…',
  unavailable: 'Not set up (download server unreachable)',
  unsupported: 'Not available on this computer',
}
const tenant = useResource(() => api.get<TenantInfo>('/settings'))
const users = useResource(() => (s.localMode ? Promise.resolve({ items: [] as Member[] }) : api.get<{ items: Member[] }>('/users')))
const form = reactive({ artifact_retention_days: 14, ai_enabled: false, reserve_pct: 20 })
watch(
  () => tenant.data.value,
  (t) => {
    if (!t) return
    form.artifact_retention_days = t.settings.artifact_retention_days ?? 14
    form.ai_enabled = t.settings.ai_enabled ?? false
    form.reserve_pct = t.settings.reserve_pct ?? 20
  },
)
const save = useAction(async () => {
  await api.put('/settings', { ...form })
  toast('Settings saved')
  await tenant.reload(true)
})

const showAdd = ref(false)
const nu = reactive({ email: '', display_name: '', role: 'viewer' as Role, password: '' })
const add = useAction(async () => {
  await api.post('/users', { ...nu })
  showAdd.value = false
  nu.email = ''
  nu.password = ''
  toast('User added')
  await users.reload(true)
})
const setRole = useAction(async (u: Member, role: string) => {
  await api.patch(`/users/${u.id}`, { role })
  toast(`${u.email} is now ${role}`)
  await users.reload(true)
})
const remove = useAction(async (u: Member) => {
  if (!confirm(`Remove ${u.email} from this tenant?`)) return
  await api.del(`/users/${u.id}`)
  await users.reload(true)
})
</script>

<template>
  <PageHeader title="Settings" :description="tenant.data.value ? `${tenant.data.value.name} (${tenant.data.value.slug})` : ''" />
  <div class="grid gap-4 lg:grid-cols-2">
    <Card title="Tenant settings">
      <StateView :loading="tenant.loading.value" :error="tenant.error.value" @retry="tenant.reload()">
        <form class="space-y-3" @submit.prevent="save.run()">
          <fieldset :disabled="!s.can('billing.manage')" class="space-y-3">
            <div class="space-y-1">
              <label for="ret">Artifact retention (days)</label>
              <input id="ret" v-model.number="form.artifact_retention_days" type="number" min="1" max="365" class="w-28" />
              <p class="text-xs text-muted">Screenshots and logs are deleted after this many days.</p>
            </div>
            <div class="space-y-1">
              <label for="res">Host memory reserve (%)</label>
              <input id="res" v-model.number="form.reserve_pct" type="number" min="5" max="80" class="w-28" />
              <p class="text-xs text-muted">Kept free on real worker hosts when placing devices.</p>
            </div>
            <label class="flex items-center gap-2 font-normal"><input v-model="form.ai_enabled" type="checkbox" /> Enable optional AI assist (requires a configured vision service)</label>
          </fieldset>
          <ErrorText :error="save.error.value" />
          <Button v-if="s.can('billing.manage')" type="submit" variant="primary" :loading="save.busy.value">Save</Button>
          <p v-else class="text-xs text-muted">Only owners can change tenant settings.</p>
        </form>
      </StateView>
    </Card>
    <Card v-if="s.localMode" title="Real Android" data-testid="android-card">
      <template #actions><RouterLink to="/setup/android" class="text-sm text-brand hover:underline">Open Android setup</RouterLink></template>
      <p class="text-sm">
        Status:
        <span class="font-medium">{{
          android.data.value
            ? android.data.value.state === 'installed' && android.data.value.accel && !android.data.value.accel.ok
              ? 'Installed, but hardware virtualization is off'
              : androidLabel[android.data.value.state]
            : '…'
        }}</span>
      </p>
      <p v-if="android.data.value" class="mt-1 text-xs text-muted">Android SDK: <code :title="android.data.value.sdk_root">{{ shortPath(android.data.value.sdk_root) }}</code></p>
    </Card>
    <Card v-if="!s.localMode" title="Members">
      <template #actions><Button v-if="s.can('user.manage')" size="sm" variant="primary" @click="showAdd = true">Add member</Button></template>
      <ErrorText :error="setRole.error.value ?? remove.error.value" class="mb-2" />
      <StateView :loading="users.loading.value" :error="users.error.value" :empty="!users.data.value?.items.length" @retry="users.reload()">
        <table>
          <thead><tr><th>User</th><th>Role</th><th>Since</th><th></th></tr></thead>
          <tbody>
            <tr v-for="u in users.data.value?.items" :key="u.id">
              <td>{{ u.email }} <Badge v-if="u.disabled" tone="danger" class="ml-1">disabled</Badge><div v-if="u.display_name" class="text-xs text-muted">{{ u.display_name }}</div></td>
              <td>
                <select v-if="s.can('user.manage') && u.id !== s.me?.user.id" :value="u.role" :aria-label="`Role of ${u.email}`" @change="setRole.run(u, ($event.target as HTMLSelectElement).value)">
                  <option v-for="r in roles" :key="r" :value="r">{{ r }}</option>
                </select>
                <span v-else>{{ u.role }}</span>
              </td>
              <td class="text-xs text-muted">{{ relTime(u.created_at) }}</td>
              <td class="text-right"><Button v-if="s.can('user.manage') && u.id !== s.me?.user.id" size="sm" variant="ghost" @click="remove.run(u)">Remove</Button></td>
            </tr>
          </tbody>
        </table>
      </StateView>
    </Card>
  </div>
  <Modal :open="showAdd" title="Add member" @close="showAdd = false">
    <form id="nu" class="space-y-3" autocomplete="off" @submit.prevent="add.run()">
      <div class="space-y-1"><label for="nu-email">Email</label><input id="nu-email" v-model="nu.email" type="email" required class="w-full" /></div>
      <div class="space-y-1"><label for="nu-name">Display name</label><input id="nu-name" v-model="nu.display_name" class="w-full" /></div>
      <div class="space-y-1"><label for="nu-role">Role</label><select id="nu-role" v-model="nu.role" class="w-full"><option v-for="r in roles" :key="r">{{ r }}</option></select></div>
      <div class="space-y-1">
        <label for="nu-pw">Initial password (new users only)</label>
        <input id="nu-pw" v-model="nu.password" type="password" minlength="12" autocomplete="new-password" class="w-full" />
        <p class="text-xs text-muted">Leave empty to add an existing user. At least 12 characters.</p>
      </div>
      <ErrorText :error="add.error.value" />
    </form>
    <template #footer><Button @click="showAdd = false">Cancel</Button><Button type="submit" form="nu" variant="primary" :loading="add.busy.value">Add</Button></template>
  </Modal>
</template>
