<script setup lang="ts">
import { nextTick, onBeforeUnmount, ref, watch } from 'vue'

const props = defineProps<{ open: boolean; title: string; wide?: boolean }>()
const emit = defineEmits<{ close: [] }>()
const panel = ref<HTMLElement | null>(null)
let previous: Element | null = null

function onKey(e: KeyboardEvent) {
  if (e.key === 'Escape') emit('close')
}

watch(
  () => props.open,
  async (open) => {
    if (open) {
      previous = document.activeElement
      document.addEventListener('keydown', onKey)
      await nextTick()
      panel.value?.querySelector<HTMLElement>('input, select, textarea, button')?.focus()
    } else {
      document.removeEventListener('keydown', onKey)
      ;(previous as HTMLElement | null)?.focus?.()
    }
  },
  { immediate: true },
)
onBeforeUnmount(() => document.removeEventListener('keydown', onKey))
</script>

<template>
  <Teleport to="body">
    <div v-if="props.open" class="fixed inset-0 z-50 flex items-start justify-center overflow-y-auto bg-black/40 p-4 pt-[8vh]" @mousedown.self="emit('close')">
      <div
        ref="panel"
        role="dialog"
        aria-modal="true"
        :aria-label="props.title"
        class="w-full rounded-lg border border-line bg-panel shadow-xl"
        :class="props.wide ? 'max-w-3xl' : 'max-w-lg'"
      >
        <header class="flex items-center justify-between border-b border-line px-4 py-3">
          <h2 class="text-sm font-semibold">{{ props.title }}</h2>
          <button class="rounded p-1 text-muted hover:text-fg" aria-label="Close" @click="emit('close')">✕</button>
        </header>
        <div class="space-y-3 p-4"><slot /></div>
        <footer v-if="$slots.footer" class="flex justify-end gap-2 border-t border-line px-4 py-3"><slot name="footer" /></footer>
      </div>
    </div>
  </Teleport>
</template>
