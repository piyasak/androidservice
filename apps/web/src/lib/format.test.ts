import { describe, expect, it } from 'vitest'
import { bytes, duration, labelsToText, parseLabels, relTime } from './format'

describe('format', () => {
  it('relTime', () => {
    const now = Date.parse('2026-01-01T00:10:00Z')
    expect(relTime('2026-01-01T00:09:58Z', now)).toBe('just now')
    expect(relTime('2026-01-01T00:09:00Z', now)).toBe('1m ago')
    expect(relTime('2026-01-01T02:10:00Z', now)).toBe('in 2h')
    expect(relTime(null)).toBe('—')
  })
  it('bytes and duration', () => {
    expect(bytes(512)).toBe('512 B')
    expect(bytes(1536)).toBe('1.5 KB')
    expect(bytes(5 * 1024 * 1024 * 1024)).toBe('5.0 GB')
    expect(duration('2026-01-01T00:00:00Z', '2026-01-01T00:00:01.500Z')).toBe('1.5s')
    expect(duration('2026-01-01T00:00:00Z', '2026-01-01T00:02:05Z')).toBe('2m 5s')
  })
  it('labels round-trip and validation', () => {
    expect(parseLabels('pool=qa, team=mobile')).toEqual({ pool: 'qa', team: 'mobile' })
    expect(parseLabels('')).toEqual({})
    expect(typeof parseLabels('bad label')).toBe('string')
    expect(typeof parseLabels('a=b;rm')).toBe('string')
    expect(labelsToText({ a: '1', b: '2' })).toBe('a=1, b=2')
  })
})
