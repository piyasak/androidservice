import { describe, expect, it } from 'vitest'
import type { Image } from '@/api/types'
import { availability, canRun, defaultImage } from './availability'

const img = (name: string, engine: string, abi: string, approved = true): Image =>
  ({ id: name, name, engine, abi, approved, source_ref: '', android_version: '15', license_note: null }) as Image

const avd = img('android-15-google-play-arm64', 'avd', 'arm64-v8a')
const mock = img('mock-android-14-arm64', 'mock', 'arm64-v8a')
const images = [avd, mock, img('mock-android-14-x86_64', 'mock', 'x86_64')]

describe('availability', () => {
  // A new desktop user who skipped Android setup: the worker runs mock, avd is probed but unsupported.
  const noSDK = availability([
    {
      status: 'online',
      draining: false,
      capabilities: [
        { engine: 'mock', supported: true, reasons: null, abis: ['arm64-v8a', 'x86_64'] },
        { engine: 'avd', supported: false, reasons: ['emulator not found'], abis: null },
      ],
    },
  ])

  it('only counts supported engines on online, non-draining workers', () => {
    expect(canRun(mock, noSDK)).toBe(true)
    expect(canRun(avd, noSDK)).toBe(false)
    const off = availability([{ status: 'offline', draining: false, capabilities: [{ engine: 'avd', supported: true, reasons: null, abis: ['arm64-v8a'] }] }])
    expect(canRun(avd, off)).toBe(false)
    const drain = availability([{ status: 'online', draining: true, capabilities: [{ engine: 'avd', supported: true, reasons: null, abis: ['arm64-v8a'] }] }])
    expect(canRun(avd, drain)).toBe(false)
  })

  it('treats unknown availability as available', () => {
    expect(canRun(avd, null)).toBe(true)
  })

  it('preselects an image that can run: real Android once set up, mock until then', () => {
    expect(defaultImage(images, 'arm64-v8a', noSDK)?.name).toBe('mock-android-14-arm64')
    const withSDK = availability([
      { status: 'online', draining: false, capabilities: [
        { engine: 'mock', supported: true, reasons: null, abis: ['arm64-v8a'] },
        { engine: 'avd', supported: true, reasons: null, abis: ['arm64-v8a'] },
      ] },
    ])
    expect(defaultImage(images, 'arm64-v8a', withSDK)?.name).toBe('android-15-google-play-arm64')
    expect(defaultImage(images, 'arm64-v8a', null)?.name).toBe('android-15-google-play-arm64')
  })

  it('never preselects an unapproved image', () => {
    expect(defaultImage([img('x', 'avd', 'arm64-v8a', false), mock], 'arm64-v8a', null)?.name).toBe('mock-android-14-arm64')
  })
})
