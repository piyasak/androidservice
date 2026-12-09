import { describe, expect, it } from 'vitest'
import { parseFrame, toDeviceCoords } from './frame'

function frame(header: object, payload: number[]): ArrayBuffer {
  const h = new TextEncoder().encode(JSON.stringify(header))
  const out = new Uint8Array(2 + h.length + payload.length)
  out[0] = h.length >> 8
  out[1] = h.length & 0xff
  out.set(h, 2)
  out.set(payload, 2 + h.length)
  return out.buffer
}

describe('parseFrame', () => {
  it('decodes header and JPEG payload', () => {
    const f = parseFrame(frame({ s: 'x', n: 3, t: 1, w: 1080, h: 2340, ct: 'image/jpeg' }, [0xff, 0xd8, 0xff]))
    expect(f?.header.w).toBe(1080)
    expect(f?.header.n).toBe(3)
    expect(Array.from(f!.image)).toEqual([0xff, 0xd8, 0xff])
  })
  it('rejects truncated, malformed and non-JPEG frames', () => {
    expect(parseFrame(new Uint8Array([0, 50, 1]).buffer)).toBeNull()
    expect(parseFrame(new Uint8Array([0, 0, 1]).buffer)).toBeNull()
    const bad = new Uint8Array([0, 3, 0x7b, 0x7b, 0x7b, 1])
    expect(parseFrame(bad.buffer)).toBeNull()
    expect(parseFrame(frame({ s: 'x', n: 1, t: 1, w: 1, h: 1, ct: 'text/html' }, [1]))).toBeNull()
  })
})

describe('toDeviceCoords', () => {
  it('scales clicks to device pixels and clamps', () => {
    expect(toDeviceCoords(180, 390, { width: 360, height: 780 }, { w: 1080, h: 2340 })).toEqual({ x: 540, y: 1170 })
    expect(toDeviceCoords(-5, 9999, { width: 360, height: 780 }, { w: 1080, h: 2340 })).toEqual({ x: 0, y: 2339 })
  })
})
