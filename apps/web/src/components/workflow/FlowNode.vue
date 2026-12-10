<script setup lang="ts">
import { computed } from 'vue'
import { Handle, Position } from '@vue-flow/core'
import type { FlowNode } from '@/lib/graph'
import { nodeAccent, nodeSummary, nodeTitle } from '@/lib/nodeMeta'

const props = defineProps<{ id: string; data: FlowNode['data']; selected?: boolean }>()
const labels = computed(() => props.data.spec?.labels ?? ['next'])
const isTrigger = computed(() => props.data.spec?.trigger ?? false)
</script>

<template>
  <div
    class="w-56 rounded-md border border-l-4 bg-panel px-3 py-2 text-left shadow-sm"
    :class="[nodeAccent(data.node.type), selected ? 'ring-2 ring-brand' : '', data.issues.length ? 'border-danger' : 'border-line']"
  >
    <Handle v-if="!isTrigger" type="target" :position="Position.Top" />
    <div class="flex items-center justify-between gap-2">
      <span class="text-xs font-semibold">{{ nodeTitle(data.node.type) }}</span>
      <span class="font-mono text-[10px] text-muted">{{ id }}</span>
    </div>
    <div class="mt-0.5 truncate text-[11px] text-muted" :title="nodeSummary(data.node.type, data.node.params)">{{ nodeSummary(data.node.type, data.node.params) || '—' }}</div>
    <div v-if="data.node.retry?.max_attempts && data.node.retry.max_attempts > 1" class="mt-0.5 text-[10px] text-muted">retry ×{{ data.node.retry.max_attempts }}</div>
    <div v-if="data.issues.length" class="mt-1 text-[10px] text-danger">{{ data.issues[0] }}<span v-if="data.issues.length > 1"> (+{{ data.issues.length - 1 }})</span></div>
    <div v-if="labels.length > 1" class="mt-1 flex justify-around text-[10px] text-muted">
      <span v-for="l in labels" :key="l">{{ l }}</span>
    </div>
    <Handle
      v-for="(l, i) in labels"
      :id="l"
      :key="l"
      type="source"
      :position="Position.Bottom"
      :style="labels.length > 1 ? { left: `${((i + 1) / (labels.length + 1)) * 100}%` } : {}"
    />
  </div>
</template>
