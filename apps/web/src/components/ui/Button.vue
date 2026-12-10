<script setup lang="ts">
const props = withDefaults(
  defineProps<{ variant?: 'primary' | 'secondary' | 'ghost' | 'danger'; size?: 'sm' | 'md'; loading?: boolean; disabled?: boolean; type?: 'button' | 'submit' }>(),
  { variant: 'secondary', size: 'md', loading: false, disabled: false, type: 'button' },
)
const variants = {
  primary: 'bg-brand text-brand-fg hover:opacity-90 border-transparent',
  secondary: 'bg-panel text-fg border-line hover:bg-surface',
  ghost: 'bg-transparent text-fg border-transparent hover:bg-surface',
  danger: 'bg-danger text-white border-transparent hover:opacity-90',
}
</script>

<template>
  <button
    :type="props.type"
    :disabled="props.disabled || props.loading"
    :aria-busy="props.loading"
    class="inline-flex items-center justify-center gap-1.5 rounded-md border font-medium transition disabled:cursor-not-allowed disabled:opacity-50"
    :class="[variants[props.variant], props.size === 'sm' ? 'px-2 py-1 text-xs' : 'px-3 py-1.5 text-sm']"
  >
    <span v-if="props.loading" class="size-3 animate-spin rounded-full border-2 border-current border-t-transparent" aria-hidden="true" />
    <slot />
  </button>
</template>
