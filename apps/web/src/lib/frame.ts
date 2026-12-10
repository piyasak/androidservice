// Binary stream frame: [2-byte big-endian header length][JSON FrameHeader][JPEG bytes].
export interface FrameHeader {
  s: string // session id
  n: number // sequence
  t: number // capture time (unix ms)
  w: number
  h: number
  ct: string // content type
}

export interface Frame {
  header: FrameHeader
  image: Uint8Array
}

export function parseFrame(buf: ArrayBuffer): Frame | null {
  const bytes = new Uint8Array(buf)
  if (bytes.length < 3) return null
  const hl = (bytes[0] << 8) | bytes[1]
  if (hl === 0 || 2 + hl > bytes.length) return null
  let header: FrameHeader
  try {
    header = JSON.parse(new TextDecoder().decode(bytes.subarray(2, 2 + hl))) as FrameHeader
  } catch {
    return null
  }
  if (typeof header.w !== 'number' || typeof header.h !== 'number' || header.ct !== 'image/jpeg') return null
  return { header, image: bytes.subarray(2 + hl) }
}

// toDeviceCoords maps a click on the rendered image to device pixels.
export function toDeviceCoords(
  clickX: number,
  clickY: number,
  rendered: { width: number; height: number },
  device: { w: number; h: number },
): { x: number; y: number } {
  const x = Math.round((clickX / rendered.width) * device.w)
  const y = Math.round((clickY / rendered.height) * device.h)
  return { x: Math.min(Math.max(0, x), device.w - 1), y: Math.min(Math.max(0, y), device.h - 1) }
}
