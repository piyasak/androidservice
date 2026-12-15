<script setup lang="ts">
const props = defineProps<{ tabs: { id: string; label: string }[]; modelValue: string }>()
const emit = defineEmits<{ 'update:modelValue': [string] }>()
</script>

<template>
  <div class="mb-4 flex gap-1 overflow-x-auto border-b border-line" role="tablist">
    <button
      v-for="t in props.tabs"
      :key="t.id"
      role="tab"
      :aria-selected="t.id === props.modelValue"
      class="-mb-px whitespace-nowrap border-b-2 px-3 py-2 text-sm"
      :class="t.id === props.modelValue ? 'border-brand font-medium text-fg' : 'border-transparent text-muted hover:text-fg'"
      @click="emit('update:modelValue', t.id)"
    >
      {{ t.label }}
    </button>
  </div>
</template>
