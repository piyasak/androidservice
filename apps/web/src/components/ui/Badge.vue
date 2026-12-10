<script setup lang="ts">
import { computed } from 'vue'
import { toneOf, type Tone } from '@/lib/state'

const props = defineProps<{ tone?: Tone; state?: string | null }>()
const tone = computed<Tone>(() => props.tone ?? toneOf(props.state))
const cls: Record<Tone, string> = {
  ok: 'bg-ok/10 text-ok ring-ok/30',
  warn: 'bg-warn/10 text-warn ring-warn/30',
  danger: 'bg-danger/10 text-danger ring-danger/30',
  info: 'bg-brand/10 text-brand ring-brand/30',
  muted: 'bg-muted/10 text-muted ring-muted/30',
}
</script>

<template>
  <span class="inline-flex items-center gap-1 whitespace-nowrap rounded-full px-2 py-0.5 text-xs font-medium ring-1 ring-inset" :class="cls[tone]">
    <slot>{{ props.state?.replace(/_/g, ' ') }}</slot>
  </span>
</template>
