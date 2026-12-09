import type { Graph, GraphEdge, GraphNode, NodeSpec } from '@/api/types'

// Conversion between the workflow graph contract and the editor's node/edge model.
// The server is the validator of record; checkLocal only catches obvious editing mistakes
// so the editor can highlight them before a round-trip.

export interface FlowNode {
  id: string
  type: string
  position: { x: number; y: number }
  data: { node: GraphNode; spec?: NodeSpec; issues: string[] }
}

export interface FlowEdge {
  id: string
  source: string
  target: string
  sourceHandle?: string
  label?: string
}

export function edgeId(e: GraphEdge): string {
  return `${e.from}->${e.to}:${e.label ?? 'next'}`
}

export function toFlow(g: Graph, specs: Map<string, NodeSpec>): { nodes: FlowNode[]; edges: FlowEdge[] } {
  const nodes = g.nodes.map((n, i) => ({
    id: n.id,
    type: 'df',
    position: n.position ?? { x: 0, y: i * 110 },
    data: { node: { ...n, params: { ...(n.params ?? {}) } }, spec: specs.get(n.type), issues: [] as string[] },
  }))
  const edges = g.edges.map((e) => ({
    id: edgeId(e),
    source: e.from,
    target: e.to,
    sourceHandle: e.label ?? 'next',
    label: e.label && e.label !== 'next' ? e.label : undefined,
  }))
  return { nodes, edges }
}

export function fromFlow(nodes: FlowNode[], edges: FlowEdge[], inputs: Graph['inputs']): Graph {
  return {
    schema_version: 1,
    inputs: inputs ?? [],
    nodes: nodes.map((n) => {
      const out: GraphNode = { ...n.data.node, position: { x: Math.round(n.position.x), y: Math.round(n.position.y) } }
      if (out.params && Object.keys(out.params).length === 0) delete out.params
      return out
    }),
    edges: edges.map((e) => {
      const label = e.sourceHandle && e.sourceHandle !== 'next' ? e.sourceHandle : undefined
      return label ? { from: e.source, to: e.target, label } : { from: e.source, to: e.target }
    }),
  }
}

export function nextNodeId(type: string, existing: Iterable<string>): string {
  const taken = new Set(existing)
  const base = type.replace(/[^a-zA-Z0-9_-]/g, '_')
  for (let i = 1; ; i++) {
    const id = `${base}_${i}`
    if (!taken.has(id)) return id
  }
}

export function checkLocal(g: Graph, specs: Map<string, NodeSpec>): Map<string, string[]> {
  const issues = new Map<string, string[]>()
  const add = (id: string, msg: string) => issues.set(id, [...(issues.get(id) ?? []), msg])
  const ids = new Set<string>()
  let triggers = 0
  for (const n of g.nodes) {
    if (ids.has(n.id)) add(n.id, 'duplicate node id')
    ids.add(n.id)
    const spec = specs.get(n.type)
    if (!spec) {
      add(n.id, `unknown node type ${n.type}`)
      continue
    }
    if (spec.trigger) triggers++
    for (const p of spec.params) {
      const v = n.params?.[p.name]
      if (p.required && (v === undefined || v === null || v === '')) add(n.id, `${p.name} is required`)
    }
  }
  if (triggers !== 1) add(g.nodes[0]?.id ?? '_graph', `workflow needs exactly one trigger (has ${triggers})`)
  const outLabels = new Map<string, Set<string>>()
  for (const e of g.edges) {
    if (!ids.has(e.from) || !ids.has(e.to)) add(e.from, `edge to unknown node ${e.to}`)
    const label = e.label ?? 'next'
    const seen = outLabels.get(e.from) ?? new Set<string>()
    if (seen.has(label)) add(e.from, `more than one "${label}" edge`)
    seen.add(label)
    outLabels.set(e.from, seen)
    const spec = specs.get(g.nodes.find((n) => n.id === e.from)?.type ?? '')
    if (spec && !spec.labels.includes(label)) add(e.from, `edge label "${label}" not allowed`)
  }
  return issues
}

// templateInputs lists {{inputs.x}} references in a graph's params.
export function templateInputs(g: Graph): string[] {
  const found = new Set<string>()
  const re = /\{\{\s*inputs\.([a-zA-Z0-9_]+)\s*\}\}/g
  for (const n of g.nodes) {
    for (const v of Object.values(n.params ?? {})) {
      if (typeof v !== 'string') continue
      for (const m of v.matchAll(re)) found.add(m[1])
    }
  }
  return [...found].sort()
}
