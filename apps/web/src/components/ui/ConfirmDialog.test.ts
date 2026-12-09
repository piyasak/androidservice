import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import ConfirmDialog from './ConfirmDialog.vue'

describe('ConfirmDialog', () => {
  it('requires the exact name before confirming', async () => {
    const w = mount(ConfirmDialog, {
      props: { open: true, title: 'Delete device', message: 'gone', typeToConfirm: 'dev-1' },
      attachTo: document.body,
      global: { stubs: { teleport: true } },
    })
    const confirmBtn = () => w.findAll('button').find((b) => b.text() === 'Confirm')!
    expect(confirmBtn().attributes('disabled')).toBeDefined()
    await w.find('input').setValue('dev-')
    expect(confirmBtn().attributes('disabled')).toBeDefined()
    await w.find('input').setValue('dev-1')
    expect(confirmBtn().attributes('disabled')).toBeUndefined()
    await confirmBtn().trigger('click')
    expect(w.emitted('confirm')).toHaveLength(1)
    w.unmount()
  })
})
