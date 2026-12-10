<script setup lang="ts">
defineProps<{ label: string; for?: string; hint?: string }>()
</script>

<template>
  <div class="space-y-1">
    <label :for="$props.for">{{ label }}</label>
    <slot />
    <p v-if="hint" class="text-xs text-muted">{{ hint }}</p>
  </div>
</template>
