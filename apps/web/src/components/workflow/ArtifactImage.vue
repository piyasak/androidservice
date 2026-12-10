<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { api } from '@/api/client'

// Fetches a short-lived signed URL for a tenant artifact, then displays it.
const props = defineProps<{ id: string; alt: string }>()
const url = ref<string | null>(null)
const failed = ref(false)
onMounted(async () => {
  try {
    url.value = (await api.post<{ url: string }>(`/artifacts/${props.id}/url`)).url
  } catch {
    failed.value = true
  }
})
</script>

<template>
  <a v-if="url" :href="url" target="_blank" rel="noopener" class="block">
    <img :src="url" :alt="alt" class="h-40 rounded border border-line object-contain" loading="lazy" />
  </a>
  <span v-else-if="failed" class="text-xs text-muted">screenshot unavailable (expired or deleted)</span>
  <span v-else class="text-xs text-muted">loading screenshot…</span>
</template>
