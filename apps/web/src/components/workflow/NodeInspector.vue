<script setup lang="ts">
import { computed } from 'vue'
import type { GraphNode, NodeSpec, ParamSpec, Selector } from '@/api/types'
import { nodeTitle } from '@/lib/nodeMeta'
import Button from '@/components/ui/Button.vue'

const props = defineProps<{ node: GraphNode; spec?: NodeSpec; issues: string[]; readonly: boolean; secrets: string[] }>()
const emit = defineEmits<{ change: [GraphNode]; remove: [] }>()

const params = computed(() => props.node.params ?? {})

function setParam(name: string, value: unknown) {
  const next = { ...params.value }
  if (value === '' || value === undefined || (typeof value === 'number' && Number.isNaN(value))) delete next[name]
  else next[name] = value
  emit('change', { ...props.node, params: next })
}
function selector(name: string): Selector {
  return (params.value[name] as Selector | undefined) ?? { by: 'id', value: '' }
}
function setSelector(name: string, patch: Partial<Selector>, required: boolean) {
  const cur = { ...selector(name), ...patch }
  if (cur.by === 'coords') {
    delete cur.value
  } else {
    delete cur.x
    delete cur.y
  }
  if (!required && cur.by !== 'coords' && !cur.value) return setParam(name, undefined)
  setParam(name, cur)
}
function setRetry(patch: Partial<NonNullable<GraphNode['retry']>>) {
  const cur = props.node.retry ?? { max_attempts: 1, backoff_ms: 1000, retry_safe: false }
  const next = { ...cur, ...patch }
  emit('change', { ...props.node, retry: next.max_attempts > 1 ? next : undefined })
}
function inputType(p: ParamSpec) {
  return p.kind === 'int' || p.kind === 'number' ? 'number' : 'text'
}
</script>

<template>
  <div class="space-y-3 text-sm">
    <div>
      <div class="text-xs text-muted">Node</div>
      <div class="font-semibold">{{ nodeTitle(node.type) }} <span class="font-mono text-xs text-muted">{{ node.id }}</span></div>
      <div v-if="spec && !spec.idempotent" class="mt-1 text-xs text-warn">Not idempotent: retries require explicit “retry safe”.</div>
    </div>
    <ul v-if="issues.length" class="space-y-0.5 rounded bg-danger/10 p-2 text-xs text-danger">
      <li v-for="(i, k) in issues" :key="k">{{ i }}</li>
    </ul>
    <fieldset :disabled="readonly" class="space-y-3">
      <div v-for="p in spec?.params ?? []" :key="p.name" class="space-y-1">
        <label :for="`p-${p.name}`" class="text-xs">{{ p.name }}<span v-if="p.required" class="text-danger"> *</span></label>
        <template v-if="p.kind === 'selector'">
          <div class="flex gap-1">
            <select :id="`p-${p.name}`" class="w-24" :value="selector(p.name).by" @change="setSelector(p.name, { by: ($event.target as HTMLSelectElement).value as Selector['by'] }, p.required)">
              <option value="id">id</option>
              <option value="text">text</option>
              <option value="desc">desc</option>
              <option value="coords">coords</option>
              <option value="image" disabled>image (unsupported)</option>
            </select>
            <template v-if="selector(p.name).by === 'coords'">
              <input type="number" class="w-20" aria-label="x" :value="selector(p.name).x" @change="setSelector(p.name, { x: Number(($event.target as HTMLInputElement).value) }, p.required)" />
              <input type="number" class="w-20" aria-label="y" :value="selector(p.name).y" @change="setSelector(p.name, { y: Number(($event.target as HTMLInputElement).value) }, p.required)" />
            </template>
            <input v-else class="min-w-0 flex-1" aria-label="selector value" :value="selector(p.name).value" @change="setSelector(p.name, { value: ($event.target as HTMLInputElement).value }, p.required)" />
          </div>
          <p v-if="selector(p.name).by === 'coords'" class="text-[11px] text-warn">Coordinates are brittle across screen sizes; prefer id/text.</p>
        </template>
        <select v-else-if="p.kind === 'enum'" :id="`p-${p.name}`" class="w-full" :value="params[p.name] ?? ''" @change="setParam(p.name, ($event.target as HTMLSelectElement).value)">
          <option value="">—</option>
          <option v-for="o in p.enum" :key="o" :value="o">{{ o }}</option>
        </select>
        <input v-else-if="p.kind === 'bool'" :id="`p-${p.name}`" type="checkbox" :checked="params[p.name] === true" @change="setParam(p.name, ($event.target as HTMLInputElement).checked || undefined)" />
        <select v-else-if="node.type === 'type_secret' && p.name === 'secret'" :id="`p-${p.name}`" class="w-full" :value="params[p.name] ?? ''" @change="setParam(p.name, ($event.target as HTMLSelectElement).value)">
          <option value="">Choose a secret…</option>
          <option v-for="sname in secrets" :key="sname" :value="sname">{{ sname }}</option>
          <option v-if="params[p.name] && !secrets.includes(String(params[p.name]))" :value="params[p.name]">{{ params[p.name] }} (missing)</option>
        </select>
        <textarea
          v-else-if="p.max_len && p.max_len > 256"
          :id="`p-${p.name}`"
          class="w-full"
          rows="3"
          :maxlength="p.max_len"
          :value="String(params[p.name] ?? '')"
          @change="setParam(p.name, ($event.target as HTMLTextAreaElement).value)"
        />
        <input
          v-else
          :id="`p-${p.name}`"
          class="w-full"
          :type="inputType(p)"
          :min="p.min"
          :max="p.max || undefined"
          :maxlength="p.max_len"
          :step="p.kind === 'number' ? 'any' : undefined"
          :value="params[p.name] ?? ''"
          @change="setParam(p.name, p.kind === 'int' || p.kind === 'number' ? Number(($event.target as HTMLInputElement).value) : ($event.target as HTMLInputElement).value)"
        />
        <p v-if="p.allow_template" class="text-[11px] text-muted">Supports <span class="font-mono" v-text="'{{inputs.name}}'" /></p>
        <p v-if="(p.kind === 'int' || p.kind === 'number') && (p.min || p.max)" class="text-[11px] text-muted">{{ p.min ?? 0 }} – {{ p.max }}</p>
      </div>
      <div v-if="!spec?.trigger" class="space-y-2 border-t border-line pt-3">
        <div class="text-xs font-medium">Reliability</div>
        <div class="flex gap-2">
          <div class="space-y-1">
            <label for="r-max" class="text-xs">Max attempts</label>
            <input id="r-max" type="number" min="1" max="5" class="w-20" :value="node.retry?.max_attempts ?? 1" @change="setRetry({ max_attempts: Number(($event.target as HTMLInputElement).value) })" />
          </div>
          <div class="space-y-1">
            <label for="r-back" class="text-xs">Backoff ms</label>
            <input id="r-back" type="number" min="0" max="60000" class="w-24" :value="node.retry?.backoff_ms ?? 1000" @change="setRetry({ backoff_ms: Number(($event.target as HTMLInputElement).value) })" />
          </div>
          <div class="space-y-1">
            <label for="r-to" class="text-xs">Timeout ms</label>
            <input id="r-to" type="number" min="0" max="600000" class="w-24" :value="node.timeout_ms ?? ''" @change="emit('change', { ...node, timeout_ms: Number(($event.target as HTMLInputElement).value) || undefined })" />
          </div>
        </div>
        <label v-if="spec && !spec.idempotent" class="flex items-center gap-2 text-xs font-normal">
          <input type="checkbox" :checked="node.retry?.retry_safe" @change="setRetry({ retry_safe: ($event.target as HTMLInputElement).checked })" /> Retry safe (I confirm repeating this step has no side effects)
        </label>
      </div>
    </fieldset>
    <Button v-if="!readonly" size="sm" variant="danger" @click="emit('remove')">Delete node</Button>
  </div>
</template>
