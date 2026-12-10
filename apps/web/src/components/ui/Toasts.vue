<script setup lang="ts">
import { toasts, dismiss } from '@/composables/toast'
</script>

<template>
  <div class="pointer-events-none fixed bottom-4 right-4 z-[60] flex w-80 flex-col gap-2" aria-live="polite">
    <div
      v-for="t in toasts"
      :key="t.id"
      class="pointer-events-auto rounded-md border px-3 py-2 text-sm shadow-lg"
      :class="t.kind === 'error' ? 'border-danger/40 bg-panel text-danger' : 'border-line bg-panel'"
      role="status"
    >
      <div class="flex items-start justify-between gap-2">
        <span>{{ t.text }}</span>
        <button class="text-muted hover:text-fg" aria-label="Dismiss" @click="dismiss(t.id)">✕</button>
      </div>
    </div>
  </div>
</template>
