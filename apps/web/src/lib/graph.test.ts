import { describe, expect, it } from 'vitest'
import type { Graph, NodeSpec } from '@/api/types'
import { checkLocal, fromFlow, nextNodeId, templateInputs, toFlow } from './graph'

const specs = new Map<string, NodeSpec>([
  ['trigger_manual', { type: 'trigger_manual', labels: ['next'], idempotent: true, trigger: true, params: [] }],
  ['tap', { type: 'tap', labels: ['next'], idempotent: false, trigger: false, params: [{ name: 'selector', kind: 'selector', required: true }] }],
  ['condition', { type: 'condition', labels: ['true', 'false'], idempotent: true, trigger: false, params: [{ name: 'selector', kind: 'selector', required: true }] }],
  ['type_text', { type: 'type_text', labels: ['next'], idempotent: false, trigger: false, params: [{ name: 'text', kind: 'string', required: true, allow_template: true }] }],
])

const g: Graph = {
  schema_version: 1,
  inputs: [{ name: 'user', type: 'string', required: true }],
  nodes: [
    { id: 'start', type: 'trigger_manual', position: { x: 0, y: 0 } },
    { id: 'c', type: 'condition', params: { selector: { by: 'id', value: 'ok' } }, position: { x: 0, y: 100 } },
    { id: 'a', type: 'type_text', params: { text: 'hi {{inputs.user}} {{ inputs.other }}' }, position: { x: -100, y: 200 } },
    { id: 'b', type: 'tap', params: { selector: { by: 'text', value: 'Go' } }, position: { x: 100, y: 200 } },
  ],
  edges: [
    { from: 'start', to: 'c' },
    { from: 'c', to: 'a', label: 'true' },
    { from: 'c', to: 'b', label: 'false' },
  ],
}

describe('graph conversion', () => {
  it('round-trips through the editor model without loss', () => {
    const f = toFlow(g, specs)
    expect(f.nodes).toHaveLength(4)
    expect(f.edges.find((e) => e.source === 'c' && e.target === 'a')?.sourceHandle).toBe('true')
    const back = fromFlow(f.nodes, f.edges, g.inputs)
    expect(back).toEqual(g)
  })
  it('finds template inputs', () => {
    expect(templateInputs(g)).toEqual(['other', 'user'])
  })
  it('generates unique node ids', () => {
    expect(nextNodeId('tap', ['tap_1', 'tap_2'])).toBe('tap_3')
  })
})

describe('checkLocal', () => {
  it('accepts a well-formed graph', () => {
    expect(checkLocal(g, specs).size).toBe(0)
  })
  it('flags missing params, duplicate labels, bad labels and trigger count', () => {
    const bad: Graph = {
      schema_version: 1,
      nodes: [
        { id: 't', type: 'tap' },
        { id: 'u', type: 'nope' },
      ],
      edges: [
        { from: 't', to: 'u' },
        { from: 't', to: 'u' },
        { from: 't', to: 'u', label: 'true' },
      ],
    }
    const issues = checkLocal(bad, specs)
    const t = (issues.get('t') ?? []).join('|')
    expect(t).toContain('selector is required')
    expect(t).toContain('more than one "next" edge')
    expect(t).toContain('edge label "true" not allowed')
    expect(t).toContain('exactly one trigger')
    expect(issues.get('u')?.[0]).toContain('unknown node type')
  })
})
