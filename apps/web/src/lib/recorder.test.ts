import { describe, expect, it } from 'vitest'
import { appendStep, describeStep } from './recorder'

describe('recorder', () => {
  it('merges consecutive typed text and collapses secret entries', () => {
    let s = appendStep([], { type: 'type_text', params: { text: 'ab' }, redacted: false })
    s = appendStep(s, { type: 'type_text', params: { text: 'c' }, redacted: false })
    s = appendStep(s, { type: 'type_secret', params: {}, redacted: true })
    s = appendStep(s, { type: 'type_secret', params: {}, redacted: true })
    expect(s).toHaveLength(2)
    expect(s[0].params.text).toBe('abc')
    expect(describeStep(s[1])).toContain('redacted')
  })
  it('describes selectors', () => {
    expect(describeStep({ type: 'tap', params: { selector: { by: 'id', value: 'login' } }, redacted: false })).toBe('tap id="login"')
    expect(describeStep({ type: 'tap', params: { selector: { by: 'coords', x: 1, y: 2 } }, redacted: false })).toBe('tap at 1,2')
  })
})
