<script setup lang="ts">
import { computed } from 'vue'
import { ApiError } from '@/api/client'

const props = defineProps<{ error: unknown }>()
const text = computed(() => {
  if (!props.error) return ''
  if (props.error instanceof ApiError) {
    const details = props.error.details
    let extra = ''
    if (Array.isArray(details)) {
      extra = details
        .map((d) => {
          if (typeof d === 'string') return d
          if (d && typeof d === 'object') {
            const o = d as { node_id?: string; field?: string; message?: string; worker?: string; reasons?: string[] }
            if (o.worker) return `${o.worker === '*' ? 'all workers' : o.worker}: ${(o.reasons ?? []).join(', ')}`
            return [o.node_id, o.field, o.message].filter(Boolean).join(' ')
          }
          return ''
        })
        .filter(Boolean)
        .join('; ')
    }
    return extra ? `${props.error.message}: ${extra}` : props.error.message
  }
  if (props.error instanceof Error) return props.error.message
  return String(props.error)
})
</script>

<template>
  <p v-if="text" class="rounded-md bg-danger/10 px-3 py-2 text-sm text-danger" role="alert">{{ text }}</p>
</template>
