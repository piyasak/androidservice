import { describe, expect, it } from 'vitest'
import { nodeAccent, nodeGroups, nodeSummary, nodeTitle } from './nodeMeta'

describe('condition steps', () => {
  it('are in the palette with titles and summaries', () => {
    expect(nodeGroups.find((g) => g.name === 'Conditions')?.types).toEqual(['set_network', 'set_battery', 'set_location', 'rotate'])
    expect(nodeTitle('set_location')).toBe('Set location')
    expect(nodeAccent('rotate')).toBe('border-l-orange-500')
    expect(nodeSummary('set_battery', { level: 15, charging: true })).toBe('15%, charging')
    expect(nodeSummary('set_network', { profile: 'edge' })).toBe('edge')
    expect(nodeSummary('set_location', { lat: 13.75, lon: 100.5 })).toBe('13.75, 100.5')
  })
})
