import { describe, expect, it } from 'vitest'
import { readyToInstall, setupPercent, shortPath, type SetupLicense } from './desktop'

const lic = (id: string, accepted = false): SetupLicense => ({ id, text: 't', sha256: 'h', accepted })

describe('android setup helpers', () => {
  it('computes download percent safely', () => {
    expect(setupPercent(undefined)).toBe(0)
    expect(setupPercent({ phase: 'download', package: 'emulator', done: 0, total: 0 })).toBe(0)
    expect(setupPercent({ phase: 'download', package: 'emulator', done: 50, total: 200 })).toBe(25)
    expect(setupPercent({ phase: 'done', package: '', done: 300, total: 200 })).toBe(100)
  })

  it('needs every unaccepted licence ticked', () => {
    const ls = [lic('a'), lic('b'), lic('c', true)]
    expect(readyToInstall(ls, {})).toBe(false)
    expect(readyToInstall(ls, { a: true })).toBe(false)
    expect(readyToInstall(ls, { a: true, b: false })).toBe(false)
    expect(readyToInstall(ls, { a: true, b: true })).toBe(true)
    expect(readyToInstall([lic('c', true)], {})).toBe(true)
  })
})

describe('shortPath', () => {
  it('shows the home folder as ~', () => {
    expect(shortPath('/Users/someone/Library/Android/sdk')).toBe('~/Library/Android/sdk')
    expect(shortPath('/home/someone/Android/Sdk')).toBe('~/Android/Sdk')
    expect(shortPath('C:\\Users\\someone\\AppData\\Local\\Android\\Sdk')).toBe('~\\AppData\\Local\\Android\\Sdk')
    expect(shortPath('/opt/android-sdk')).toBe('/opt/android-sdk')
  })
})
