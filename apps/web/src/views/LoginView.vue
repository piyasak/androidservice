<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ApiError } from '@/api/client'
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
const linkSentTo = ref<string | null>(null)
const ready = ref(false)
const supabase = computed(() => s.authMode === 'supabase')

const next = computed(() => (typeof route.query.next === 'string' && route.query.next.startsWith('/') && !route.query.next.startsWith('//') ? route.query.next : '/'))

// refusal turns a server refusal into advice; access is by invitation only.
const refusal = computed(() => {
  const e = error.value ?? s.authError
  if (e instanceof ApiError && e.code === 'not_invited') return 'This account has not been invited. Ask a tenant owner to add your email address under Settings → Users, then sign in again.'
  if (e instanceof ApiError && e.code === 'email_unconfirmed') return 'Confirm your email address first, using the link Supabase sent you, then sign in again.'
  return null
})

onMounted(async () => {
  await s.loadConfig()
  ready.value = true
  // Returning from a sign-in link: the session is already in place.
  if (s.token && !s.me) await enter()
})

async function enter(): Promise<void> {
  try {
    await s.loadMe()
    await router.push(next.value)
  } catch (e) {
    error.value = e
    s.logout()
  }
}

async function submit() {
  // Supabase without a password: Enter sends a sign-in link.
  if (supabase.value && !password.value) return sendLink()
  busy.value = true
  error.value = null
  s.authError = null
  try {
    await s.login(email.value, password.value)
    await router.push(next.value)
  } catch (e) {
    error.value = e
    if (supabase.value) s.logout()
  } finally {
    busy.value = false
  }
}

async function sendLink() {
  if (!email.value) {
    error.value = new Error('Enter your email address first.')
    return
  }
  busy.value = true
  error.value = null
  s.authError = null
  try {
    await s.sendSignInLink(email.value, next.value)
    linkSentTo.value = email.value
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
      <p v-if="refusal" class="rounded-md bg-danger/10 px-3 py-2 text-sm text-danger" role="alert" data-testid="refusal">{{ refusal }}</p>
      <p v-if="linkSentTo" class="rounded-md bg-surface px-3 py-2 text-sm" role="status" data-testid="link-sent">
        Check <span class="font-mono">{{ linkSentTo }}</span> for a sign-in link. Open it in this browser.
      </p>
      <div class="space-y-1">
        <label for="email">Email</label>
        <input id="email" v-model="email" type="email" autocomplete="username" required class="w-full" />
      </div>
      <div class="space-y-1">
        <label for="password">Password<span v-if="supabase" class="text-muted"> (if you set one)</span></label>
        <input id="password" v-model="password" type="password" autocomplete="current-password" :required="!supabase" class="w-full" />
      </div>
      <ErrorText v-if="!refusal" :error="error ?? s.authError" />
      <Button type="submit" variant="primary" class="w-full" :loading="busy" :disabled="!ready">Sign in</Button>
      <template v-if="supabase">
        <Button type="button" class="w-full" :disabled="busy || !ready" data-testid="send-link" @click="sendLink">Email me a sign-in link</Button>
        <p class="text-xs text-muted">Signed in with Supabase. Access is by invitation: a tenant owner adds your email address first.</p>
      </template>
      <p v-else-if="ready" class="text-xs text-muted">
        Local demo accounts: <span class="font-mono">owner@demo.local</span>, <span class="font-mono">admin@</span>, <span class="font-mono">operator@</span>,
        <span class="font-mono">viewer@</span>, <span class="font-mono">auditor@demo.local</span>. The password is <span class="font-mono">DEMO_PASSWORD</span> from
        your <span class="font-mono">.env</span> (or the one printed in the control-plane log).
      </p>
    </form>
  </div>
</template>
