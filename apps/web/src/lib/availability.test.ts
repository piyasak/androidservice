import { describe, expect, it } from 'vitest'
import type { Image } from '@/api/types'
import { availability, canRun, defaultImage, fitByEngine, notEnforced, peripheralsNotApplied, profileFit } from './availability'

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

describe('profileFit', () => {
  const shape = (cpu: number, ram: number, w: number, h: number, abi = 'arm64-v8a') => ({ cpu_cores: cpu, ram_mb: ram, width: w, height: h, abi })
  // An Apple Silicon Mac with 4 cores: mock runs anything, avd is limited by the host.
  const mac = [
    {
      status: 'online',
      draining: false,
      capabilities: [
        { engine: 'mock', supported: true, reasons: null, abis: ['arm64-v8a', 'x86_64'], details: { max_cpu: 16, max_ram_mb: 16384, max_width: 2160, max_height: 3840, honors: ['cpu', 'ram', 'disk', 'display'] } },
        { engine: 'avd', supported: true, reasons: null, abis: ['arm64-v8a'], details: { max_cpu: 4, max_ram_mb: 8192, max_width: 2160, max_height: 3840, honors: ['cpu', 'ram', 'disk', 'display'] } },
        { engine: 'redroid', supported: true, reasons: null, abis: ['arm64-v8a'], details: { max_cpu: 4, max_ram_mb: 16384, max_width: 2160, max_height: 3840, honors: ['cpu', 'ram', 'display'] } },
      ],
    },
  ]

  it('accepts a profile an engine can give', () => {
    expect(profileFit(shape(4, 4096, 1080, 2400), mac, 'avd')).toBe('')
    expect(profileFit(shape(6, 8192, 1440, 3120), mac)).toBe('') // mock can
  })

  it('names every limit the profile exceeds', () => {
    expect(profileFit(shape(6, 12288, 1440, 3120), mac, 'avd')).toBe('needs 6 vCPUs, at most 4, needs 12288 MB RAM, at most 8192')
    expect(profileFit(shape(2, 2048, 2400, 4000), mac, 'avd')).toBe('screen 2400×4000 is larger than 2160×3840')
  })

  it('rejects an ABI no engine runs and is permissive when workers are unknown', () => {
    expect(profileFit(shape(2, 2048, 720, 1600, 'x86_64'), mac, 'avd')).toBe('x86_64 not supported')
    expect(profileFit(shape(64, 999999, 9000, 9000), null, 'avd')).toBe('')
  })

  it('checks a shape against every supported engine', () => {
    expect(fitByEngine(shape(6, 4096, 1080, 2400), mac)).toEqual([
      { engine: 'avd', problem: 'needs 6 vCPUs, at most 4' },
      { engine: 'mock', problem: '' },
      { engine: 'redroid', problem: 'needs 6 vCPUs, at most 4' },
    ])
    expect(fitByEngine(shape(2, 2048, 720, 1600), null)).toEqual([])
  })

  it('reports dimensions an engine does not enforce', () => {
    expect(notEnforced('redroid', 'arm64-v8a', mac)).toEqual(['disk'])
    expect(notEnforced('avd', 'arm64-v8a', mac)).toEqual([])
    expect(notEnforced('avd', 'arm64-v8a', null)).toEqual([])
  })

  it('lists the peripherals each engine leaves out', () => {
    const out = peripheralsNotApplied('arm64-v8a', mac)
    expect(out.map((x) => x.engine)).toEqual(['avd', 'mock', 'redroid'])
    // These fixtures predate peripherals, so every engine reports none of them as honoured.
    expect(out[0].missing).toContain('cameras')
    const redroid = [{ status: 'online', draining: false, capabilities: [{ engine: 'redroid', supported: true, reasons: null, abis: ['x86_64'], details: { honors: ['cpu', 'ram', 'display', 'refresh', 'orientation', 'navigation'] } }] }]
    expect(peripheralsNotApplied('x86_64', redroid)).toEqual([{ engine: 'redroid', missing: ['cameras', 'sensors', 'gps', 'battery', 'audio', 'keyboard', 'cutout'] }])
    expect(peripheralsNotApplied('x86_64', null)).toEqual([])
  })
})
