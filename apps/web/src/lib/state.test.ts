import { describe, expect, it } from 'vitest'
import { canStart, canStop, toneOf } from './state'

describe('state helpers', () => {
  it('maps states to tones', () => {
    expect(toneOf('running')).toBe('ok')
    expect(toneOf('unknown')).toBe('warn')
    expect(toneOf('error')).toBe('danger')
    expect(toneOf('whatever')).toBe('muted')
  })
  it('gates actions on worker status and quarantine', () => {
    expect(canStart({ state: 'stopped', quarantined: false, worker_status: 'online' })).toBe(true)
    expect(canStart({ state: 'stopped', quarantined: true, worker_status: 'online' })).toBe(false)
    expect(canStart({ state: 'stopped', quarantined: false, worker_status: 'offline' })).toBe(false)
    expect(canStop({ state: 'running', worker_status: 'online' })).toBe(true)
    expect(canStop({ state: 'unknown', worker_status: 'offline' })).toBe(false)
  })
})
