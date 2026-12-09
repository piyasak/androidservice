import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import StateView from './StateView.vue'
import { ApiError } from '@/api/client'

describe('StateView', () => {
  it('renders loading, permission, unsupported, error, empty and content states', () => {
    expect(mount(StateView, { props: { loading: true } }).text()).toContain('Loading')
    expect(mount(StateView, { props: { error: new ApiError(403, 'forbidden', 'role viewer lacks permission') } }).text()).toContain("don't have permission")
    expect(mount(StateView, { props: { error: new ApiError(422, 'unsupported_or_no_capacity', 'no worker can host this device') } }).text()).toContain('Not available')
    const err = mount(StateView, { props: { error: new ApiError(500, 'internal', 'boom', 'req-9') } })
    expect(err.text()).toContain('boom')
    expect(err.text()).toContain('req-9')
    expect(mount(StateView, { props: { empty: true, emptyText: 'No devices' } }).text()).toContain('No devices')
    expect(mount(StateView, { slots: { default: '<p>content</p>' } }).html()).toContain('content')
  })
  it('emits retry from the error state', async () => {
    const w = mount(StateView, { props: { error: new ApiError(500, 'internal', 'boom') } })
    await w.find('button').trigger('click')
    expect(w.emitted('retry')).toHaveLength(1)
  })
})
