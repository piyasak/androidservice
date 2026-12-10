<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { onBeforeRouteLeave } from 'vue-router'
import { VueFlow, type Connection, type NodeMouseEvent } from '@vue-flow/core'
import { Background } from '@vue-flow/background'
import { Controls } from '@vue-flow/controls'
import { MiniMap } from '@vue-flow/minimap'
import '@vue-flow/core/dist/style.css'
import '@vue-flow/core/dist/theme-default.css'
import '@vue-flow/controls/dist/style.css'
import '@vue-flow/minimap/dist/style.css'
import { api } from '@/api/client'
import type { Graph, GraphInput, GraphNode, Issue, NodeSpec, SecretRef, WorkflowDetail } from '@/api/types'
import { useSession } from '@/stores/session'
import { useAction, useResource } from '@/composables/useResource'
import { toast } from '@/composables/toast'
import { checkLocal, fromFlow, nextNodeId, templateInputs, toFlow, type FlowEdge, type FlowNode } from '@/lib/graph'
import { nodeGroups, nodeTitle } from '@/lib/nodeMeta'
import { relTime } from '@/lib/format'
import Button from '@/components/ui/Button.vue'
import Badge from '@/components/ui/Badge.vue'
import StateView from '@/components/ui/StateView.vue'
import ErrorText from '@/components/ui/ErrorText.vue'
import FlowNodeView from '@/components/workflow/FlowNode.vue'
import NodeInspector from '@/components/workflow/NodeInspector.vue'
import RunDialog from '@/components/workflow/RunDialog.vue'

const props = defineProps<{ id: string }>()
const s = useSession()
const canEdit = computed(() => s.can('workflow.edit'))

const wf = useResource(() => api.get<WorkflowDetail>(`/workflows/${props.id}`))
const catalog = useResource(() => api.get<{ items: NodeSpec[] }>('/workflows/node-types'))
const secretList = useResource(() => api.get<{ items: SecretRef[] }>('/secrets'))
const specs = computed(() => new Map((catalog.data.value?.items ?? []).map((n) => [n.type, n])))

const nodes = ref<FlowNode[]>([])
const edges = ref<FlowEdge[]>([])
const inputs = ref<GraphInput[]>([])
const selectedId = ref<string | null>(null)
const serverIssues = shallowRef<Issue[]>([])
const dirty = ref(false)
const showRun = ref(false)
let loadedVersion = 0

watch([() => wf.data.value, () => catalog.data.value], ([w]) => {
  if (!w?.latest || !catalog.data.value) return
  if (dirty.value && loadedVersion === w.latest.version) return
  const f = toFlow(w.latest.graph, specs.value)
  nodes.value = f.nodes
  edges.value = f.edges
  inputs.value = [...(w.latest.graph.inputs ?? [])]
  loadedVersion = w.latest.version
  dirty.value = false
  serverIssues.value = []
  recompute()
})

const graph = computed<Graph>(() => fromFlow(nodes.value, edges.value, inputs.value))

function recompute() {
  const local = checkLocal(graph.value, specs.value)
  for (const n of nodes.value) {
    const fromServer = serverIssues.value.filter((i) => i.node_id === n.id).map((i) => [i.field, i.message].filter(Boolean).join(': '))
    n.data = { ...n.data, spec: specs.value.get(n.data.node.type), issues: [...(local.get(n.id) ?? []), ...fromServer] }
  }
}
const graphIssues = computed(() => serverIssues.value.filter((i) => !i.node_id))
const issueCount = computed(() => nodes.value.reduce((a, n) => a + n.data.issues.length, 0) + graphIssues.value.length)
const missingInputs = computed(() => templateInputs(graph.value).filter((n) => !inputs.value.some((i) => i.name === n)))

function touch() {
  dirty.value = true
  recompute()
}

function addNode(type: string) {
  if (!canEdit.value) return
  const id = nextNodeId(type, nodes.value.map((n) => n.id))
  const sel = nodes.value.find((n) => n.id === selectedId.value)
  const pos = sel ? { x: sel.position.x, y: sel.position.y + 120 } : { x: 40, y: (nodes.value.length + 1) * 110 }
  const node: GraphNode = { id, type, params: {} }
  nodes.value = [...nodes.value, { id, type: 'df', position: pos, data: { node, spec: specs.value.get(type), issues: [] } }]
  if (sel) {
    const label = specs.value.get(sel.data.node.type)?.labels[0] ?? 'next'
    if (!edges.value.some((e) => e.source === sel.id && (e.sourceHandle ?? 'next') === label)) {
      edges.value = [...edges.value, { id: `${sel.id}->${id}:${label}`, source: sel.id, target: id, sourceHandle: label, label: label === 'next' ? undefined : label }]
    }
  }
  selectedId.value = id
  touch()
}

function onConnect(c: Connection) {
  if (!canEdit.value || !c.source || !c.target) return
  const label = c.sourceHandle ?? 'next'
  edges.value = [
    ...edges.value.filter((e) => !(e.source === c.source && (e.sourceHandle ?? 'next') === label)),
    { id: `${c.source}->${c.target}:${label}`, source: c.source, target: c.target, sourceHandle: label, label: label === 'next' ? undefined : label },
  ]
  touch()
}

const selected = computed(() => nodes.value.find((n) => n.id === selectedId.value) ?? null)
function updateNode(n: GraphNode) {
  const fn = nodes.value.find((x) => x.id === n.id)
  if (!fn) return
  fn.data = { ...fn.data, node: n }
  touch()
}
function removeSelected() {
  const id = selectedId.value
  if (!id) return
  nodes.value = nodes.value.filter((n) => n.id !== id)
  edges.value = edges.value.filter((e) => e.source !== id && e.target !== id)
  selectedId.value = null
  touch()
}
function removeEdge(id: string) {
  if (!canEdit.value) return
  edges.value = edges.value.filter((e) => e.id !== id)
  touch()
}

function addInput() {
  inputs.value = [...inputs.value, { name: missingInputs.value[0] ?? `input_${inputs.value.length + 1}`, type: 'string', required: false }]
  touch()
}
function removeInput(i: number) {
  inputs.value = inputs.value.filter((_, k) => k !== i)
  touch()
}

const validate = useAction(async () => {
  const out = await api.post<{ valid: boolean; issues: Issue[] }>('/workflows/validate', { graph: graph.value })
  serverIssues.value = out.issues ?? []
  recompute()
  toast(out.valid ? 'Workflow is valid' : `${out.issues.length} issue(s) found`, out.valid ? 'info' : 'error')
})
const save = useAction(async () => {
  const out = await api.put<{ version: number; valid: boolean; issues: Issue[] }>(`/workflows/${props.id}/draft`, { graph: graph.value })
  serverIssues.value = out.issues ?? []
  dirty.value = false
  toast(`Saved draft v${out.version}${out.valid ? '' : ` — ${out.issues.length} issue(s) block publishing`}`)
  await wf.reload(true)
})
const publish = useAction(async () => {
  const v = wf.data.value?.latest?.version
  if (!v) return
  await api.post(`/workflows/${props.id}/versions/${v}/publish`)
  toast(`Published v${v}. Published versions are immutable.`)
  await wf.reload(true)
})

const latest = computed(() => wf.data.value?.latest ?? null)
const canPublish = computed(() => canEdit.value && !dirty.value && latest.value?.status === 'draft')

function onKey(e: KeyboardEvent) {
  const t = e.target as HTMLElement
  if (['INPUT', 'TEXTAREA', 'SELECT'].includes(t.tagName)) return
  if ((e.key === 'Delete' || e.key === 'Backspace') && selectedId.value && canEdit.value) removeSelected()
  if ((e.metaKey || e.ctrlKey) && e.key === 's') {
    e.preventDefault()
    if (canEdit.value && dirty.value) void save.run()
  }
}
document.addEventListener('keydown', onKey)
onBeforeUnmount(() => document.removeEventListener('keydown', onKey))
onBeforeRouteLeave(() => (dirty.value ? confirm('Discard unsaved changes?') : true))
</script>

<template>
  <StateView :loading="wf.loading.value || catalog.loading.value" :error="wf.error.value ?? catalog.error.value" @retry="wf.reload()">
    <template v-if="wf.data.value">
      <div class="mb-3 flex flex-wrap items-center justify-between gap-2">
        <div>
          <RouterLink to="/workflows" class="text-xs text-muted hover:underline">← Workflows</RouterLink>
          <h1 class="text-lg font-semibold">{{ wf.data.value.name }}</h1>
          <div class="flex flex-wrap items-center gap-2 text-xs text-muted">
            <span>v{{ latest?.version }}</span>
            <Badge :state="latest?.status === 'published' ? 'succeeded' : 'pending'">{{ latest?.status }}</Badge>
            <span v-if="wf.data.value.published_version">published v{{ wf.data.value.published_version }}</span>
            <span v-if="dirty" class="text-warn">unsaved changes</span>
            <span v-if="issueCount" class="text-danger">{{ issueCount }} issue(s)</span>
            <span>updated {{ relTime(wf.data.value.updated_at) }}</span>
          </div>
        </div>
        <div class="flex flex-wrap gap-2">
          <Button :loading="validate.busy.value" @click="validate.run()">Validate</Button>
          <Button v-if="canEdit" :disabled="!dirty" :loading="save.busy.value" @click="save.run()">Save draft</Button>
          <Button v-if="canEdit" :disabled="!canPublish" :loading="publish.busy.value" title="Publish the latest saved draft" @click="publish.run()">Publish</Button>
          <Button v-if="s.can('run.execute')" variant="primary" :disabled="!wf.data.value.published_version" title="Runs use the latest published version" @click="showRun = true">Run…</Button>
        </div>
      </div>
      <ErrorText :error="save.error.value ?? publish.error.value ?? validate.error.value" class="mb-2" />
      <p v-if="latest?.status === 'published' && canEdit" class="mb-2 text-xs text-muted">Editing a published version creates a new draft version when you save.</p>

      <div class="grid h-[calc(100vh-13rem)] min-h-[520px] grid-cols-1 gap-3 lg:grid-cols-[180px_1fr_300px]">
        <aside class="overflow-y-auto rounded-lg border border-line bg-panel p-2" aria-label="Node palette">
          <div v-for="g in nodeGroups" :key="g.name" class="mb-3">
            <div class="px-1 text-[11px] font-semibold uppercase tracking-wide text-muted">{{ g.name }}</div>
            <button
              v-for="t in g.types.filter((x) => specs.has(x))"
              :key="t"
              class="mt-0.5 block w-full rounded px-2 py-1 text-left text-xs hover:bg-surface disabled:opacity-50"
              :disabled="!canEdit"
              @click="addNode(t)"
            >
              + {{ nodeTitle(t) }}
            </button>
          </div>
        </aside>
        <div class="overflow-hidden rounded-lg border border-line bg-panel">
          <VueFlow
            v-model:nodes="nodes"
            v-model:edges="edges"
            :nodes-draggable="canEdit"
            :nodes-connectable="canEdit"
            :edges-updatable="false"
            :delete-key-code="null"
            fit-view-on-init
            :default-edge-options="{ type: 'smoothstep', markerEnd: 'arrowclosed' }"
            @connect="onConnect"
            @node-click="(e: NodeMouseEvent) => (selectedId = e.node.id)"
            @node-drag-stop="touch"
            @pane-click="selectedId = null"
            @edge-double-click="(e: { edge: { id: string } }) => removeEdge(e.edge.id)"
          >
            <template #node-df="np">
              <FlowNodeView :id="np.id" :data="np.data" :selected="np.id === selectedId" />
            </template>
            <Background :gap="18" />
            <Controls />
            <MiniMap pannable zoomable />
          </VueFlow>
        </div>
        <aside class="overflow-y-auto rounded-lg border border-line bg-panel p-3" aria-label="Inspector">
          <NodeInspector
            v-if="selected"
            :key="selected.id"
            :node="selected.data.node"
            :spec="specs.get(selected.data.node.type)"
            :issues="selected.data.issues"
            :readonly="!canEdit"
            :secrets="(secretList.data.value?.items ?? []).map((x) => x.name)"
            @change="updateNode"
            @remove="removeSelected"
          />
          <div v-else class="space-y-3 text-sm">
            <div class="font-semibold">Workflow inputs</div>
            <p class="text-xs text-muted">Reference inputs in text params as <span class="font-mono" v-text="'{{inputs.name}}'" />. Select a node to edit it; double-click an edge to delete it.</p>
            <div v-for="(inp, i) in inputs" :key="i" class="space-y-1 rounded border border-line p-2">
              <div class="flex gap-1">
                <input v-model="inp.name" :disabled="!canEdit" aria-label="input name" class="min-w-0 flex-1 font-mono text-xs" @change="touch" />
                <select v-model="inp.type" :disabled="!canEdit" aria-label="input type" class="w-24 text-xs" @change="touch">
                  <option>string</option><option>number</option><option>bool</option>
                </select>
              </div>
              <div class="flex items-center gap-2 text-xs">
                <label class="flex items-center gap-1 font-normal"><input v-model="inp.required" type="checkbox" :disabled="!canEdit" @change="touch" /> required</label>
                <input
                  :value="inp.default ?? ''"
                  :disabled="!canEdit"
                  placeholder="default"
                  aria-label="default value"
                  class="min-w-0 flex-1 text-xs"
                  @change="(inp.default = ($event.target as HTMLInputElement).value || undefined), touch()"
                />
                <button v-if="canEdit" class="text-danger" aria-label="Remove input" @click="removeInput(i)">✕</button>
              </div>
            </div>
            <p v-if="missingInputs.length" class="text-xs text-danger">Undeclared: {{ missingInputs.join(', ') }}</p>
            <Button v-if="canEdit" size="sm" @click="addInput">Add input</Button>
            <ul v-if="graphIssues.length" class="space-y-0.5 rounded bg-danger/10 p-2 text-xs text-danger">
              <li v-for="(i, k) in graphIssues" :key="k">{{ i.message }}</li>
            </ul>
            <div class="border-t border-line pt-3 text-xs">
              <div class="font-semibold">Versions</div>
              <ul class="mt-1 space-y-0.5">
                <li v-for="v in wf.data.value.versions" :key="v.id" class="flex justify-between">
                  <span>v{{ v.version }} <span class="text-muted">{{ v.status }}</span></span>
                  <span class="font-mono text-muted">{{ v.checksum.slice(0, 8) }}</span>
                </li>
              </ul>
            </div>
          </div>
        </aside>
      </div>
      <RunDialog :open="showRun" :workflow-id="props.id" :version="wf.data.value.published_version" :inputs="latest?.status === 'published' ? inputs : (latest?.graph.inputs ?? [])" @close="showRun = false" />
    </template>
  </StateView>
</template>
