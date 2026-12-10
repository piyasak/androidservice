<script setup lang="ts">
import { computed } from 'vue'
import { ApiError } from '@/api/client'
import Button from './Button.vue'

// One place for loading / error / permission / unsupported / empty states.
const props = defineProps<{ loading?: boolean; error?: unknown; empty?: boolean; emptyText?: string; emptyHint?: string }>()
const emit = defineEmits<{ retry: [] }>()
const err = computed(() => (props.error instanceof ApiError ? props.error : props.error ? new ApiError(0, 'error', String(props.error)) : null))
</script>

<template>
  <div v-if="props.loading" class="flex items-center gap-2 py-8 text-sm text-muted" role="status">
    <span class="size-4 animate-spin rounded-full border-2 border-current border-t-transparent" aria-hidden="true" /> Loading…
  </div>
  <div v-else-if="err && err.forbidden" class="rounded-md border border-warn/40 bg-warn/5 p-4 text-sm" role="alert">
    <p class="font-medium text-warn">You don't have permission to see this.</p>
    <p class="mt-1 text-muted">{{ err.message }}. Ask a tenant admin or owner for access.</p>
  </div>
  <div v-else-if="err && err.unsupported" class="rounded-md border border-line bg-surface p-4 text-sm" role="alert">
    <p class="font-medium">Not available on this deployment</p>
    <p class="mt-1 text-muted">{{ err.message }}</p>
  </div>
  <div v-else-if="err" class="rounded-md border border-danger/40 bg-danger/5 p-4 text-sm" role="alert">
    <p class="font-medium text-danger">Something went wrong</p>
    <p class="mt-1 text-muted">
      {{ err.message }} <span v-if="err.requestId" class="font-mono text-xs">(request {{ err.requestId }})</span>
    </p>
    <Button class="mt-3" size="sm" @click="emit('retry')">Retry</Button>
  </div>
  <div v-else-if="props.empty" class="py-10 text-center text-sm">
    <p class="font-medium">{{ props.emptyText ?? 'Nothing here yet' }}</p>
    <p v-if="props.emptyHint" class="mt-1 text-muted">{{ props.emptyHint }}</p>
    <div class="mt-3"><slot name="empty-action" /></div>
  </div>
  <slot v-else />
</template>
