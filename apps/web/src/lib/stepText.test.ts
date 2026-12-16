import { describe, expect, it } from 'vitest'
import { stepText } from './stepText'

describe('step output in words', () => {
  it('describes common steps and falls back to key: value', () => {
    expect(stepText('tap', { x: 360, y: 820, matched_by: 'id' })).toBe('Tapped at 360, 820 (found by id)')
    expect(stepText('type_text', { length: 5 })).toBe('Typed 5 characters')
    expect(stepText('open_app', { package: 'com.example' })).toBe('Opened com.example')
    expect(stepText('human_approval', { decision: 'approved' })).toBe('Approved')
    expect(stepText('set_battery', { set: ['battery'] })).toBe('Set battery')
    expect(stepText('custom', { a: 1, b: { c: 2 } })).toBe('a: 1 · b: {"c":2}')
    expect(stepText('tap', null)).toBe('')
  })
})
