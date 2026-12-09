<script setup lang="ts">
defineProps<{ title?: string; subtitle?: string }>()
</script>

<template>
  <section class="rounded-lg border border-line bg-panel">
    <header v-if="title || $slots.actions" class="flex flex-wrap items-center justify-between gap-2 border-b border-line px-4 py-3">
      <div>
        <h2 v-if="title" class="text-sm font-semibold">{{ title }}</h2>
        <p v-if="subtitle" class="text-xs text-muted">{{ subtitle }}</p>
      </div>
      <div class="flex flex-wrap items-center gap-2"><slot name="actions" /></div>
    </header>
    <div class="p-4"><slot /></div>
  </section>
</template>
