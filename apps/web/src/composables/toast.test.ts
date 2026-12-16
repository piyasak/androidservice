import { describe, expect, it } from 'vitest'
import { clearOnNavigate, toast, toasts } from './toast'

describe('toasts', () => {
  it('drop older info toasts on navigation and keep errors and fresh ones', () => {
    toasts.splice(0)
    toast('installed')
    toast('failed', 'error')
    const later = Date.now() + 2000
    toast('creating')
    toasts[2].at = later
    clearOnNavigate(later)
    expect(toasts.map((t) => t.text)).toEqual(['failed', 'creating'])
  })
})
