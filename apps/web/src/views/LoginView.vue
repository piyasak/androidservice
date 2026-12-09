<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api } from '@/api/client'
import { useSession } from '@/stores/session'
import Button from '@/components/ui/Button.vue'
import ErrorText from '@/components/ui/ErrorText.vue'

const s = useSession()
const router = useRouter()
const route = useRoute()
const email = ref('')
const password = ref('')
const busy = ref(false)
const error = ref<unknown>(null)
const mode = ref<'local' | 'supabase' | null>(null)

onMounted(async () => {
  try {
    mode.value = (await api.get<{ mode: 'local' | 'supabase' }>('/auth/config')).mode
  } catch {
    mode.value = 'local'
  }
})

async function submit() {
  busy.value = true
  error.value = null
  try {
    await s.login(email.value, password.value)
    const next = typeof route.query.next === 'string' && route.query.next.startsWith('/') ? route.query.next : '/'
    await router.push(next)
  } catch (e) {
    error.value = e
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div class="flex min-h-screen items-center justify-center p-4">
    <form class="w-full max-w-sm space-y-4 rounded-lg border border-line bg-panel p-6 shadow-sm" @submit.prevent="submit">
      <div class="flex items-center gap-2">
        <img src="/favicon.svg" alt="" class="size-8" />
        <div>
          <h1 class="text-lg font-semibold leading-tight">DroidFleet AI</h1>
          <p class="text-xs text-muted">Sign in to your fleet</p>
        </div>
      </div>
      <p v-if="s.expired" class="rounded-md bg-warn/10 px-3 py-2 text-sm text-warn">Your session expired. Sign in again.</p>
      <p v-if="mode === 'supabase'" class="rounded-md bg-surface px-3 py-2 text-sm text-muted">
        This deployment uses Supabase authentication. Sign in through your identity provider; password login is disabled.
      </p>
      <template v-else>
        <div class="space-y-1">
          <label for="email">Email</label>
          <input id="email" v-model="email" type="email" autocomplete="username" required class="w-full" />
        </div>
        <div class="space-y-1">
          <label for="password">Password</label>
          <input id="password" v-model="password" type="password" autocomplete="current-password" required class="w-full" />
        </div>
        <ErrorText :error="error" />
        <Button type="submit" variant="primary" class="w-full" :loading="busy">Sign in</Button>
        <p class="text-xs text-muted">
          Local demo accounts: <span class="font-mono">owner@demo.local</span>, <span class="font-mono">admin@</span>, <span class="font-mono">operator@</span>,
          <span class="font-mono">viewer@</span>, <span class="font-mono">auditor@demo.local</span>. The password is <span class="font-mono">DEMO_PASSWORD</span> from
          your <span class="font-mono">.env</span> (or the one printed in the control-plane log).
        </p>
      </template>
    </form>
  </div>
</template>
