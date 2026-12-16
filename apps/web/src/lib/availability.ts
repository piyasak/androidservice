import type { Capability, Image, Peripherals, Profile, Worker } from '@/api/types'

/** Engine -> ABIs that at least one online, non-draining worker can run right now. */
export type Availability = Map<string, Set<string>>

export function availability(workers: Pick<Worker, 'status' | 'draining' | 'capabilities'>[]): Availability {
  const out: Availability = new Map()
  for (const w of workers) {
    if (w.status !== 'online' || w.draining) continue
    for (const c of w.capabilities ?? []) {
      if (!c.supported) continue
      const abis = out.get(c.engine) ?? new Set<string>()
      for (const a of c.abis ?? []) abis.add(a)
      out.set(c.engine, abis)
    }
  }
  return out
}

/** Whether an image can be placed now. Unknown availability (workers not loaded) counts as available. */
export function canRun(img: Pick<Image, 'engine' | 'abi'>, avail: Availability | null): boolean {
  if (!avail) return true
  return avail.get(img.engine)?.has(img.abi) ?? false
}

/**
 * The image to preselect for a profile: an approved image of the profile's ABI that can run now, a real
 * engine before the simulated one; failing that, any approved image of that ABI.
 */
export function defaultImage(images: Image[], abi: string | undefined, avail: Availability | null): Image | undefined {
  const fits = images.filter((i) => i.approved && i.abi === abi)
  const runnable = fits.filter((i) => canRun(i, avail))
  return runnable.find((i) => i.engine !== 'mock') ?? runnable[0] ?? fits.find((i) => i.engine !== 'mock') ?? fits[0]
}

type FitWorker = Pick<Worker, 'status' | 'draining' | 'capabilities'>
type Shape = Pick<Profile, 'cpu_cores' | 'ram_mb' | 'width' | 'height' | 'abi'>

/** Supported capabilities of online, non-draining workers for an ABI, optionally of one engine. */
function capsFor(workers: FitWorker[], abi: string, engine?: string): Capability[] {
  return workers
    .filter((w) => w.status === 'online' && !w.draining)
    .flatMap((w) => w.capabilities ?? [])
    .filter((c) => c.supported && (!engine || c.engine === engine) && (c.abis ?? []).includes(abi))
}

function limitsExceeded(p: Shape, cap: Capability): string[] {
  const c = cap.details ?? {}
  const out: string[] = []
  if (c.max_cpu && p.cpu_cores > c.max_cpu) out.push(`needs ${p.cpu_cores} vCPUs, at most ${c.max_cpu}`)
  if (c.max_ram_mb && p.ram_mb > c.max_ram_mb) out.push(`needs ${p.ram_mb} MB RAM, at most ${c.max_ram_mb}`)
  if (c.max_width && c.max_height && (p.width > c.max_width || p.height > c.max_height))
    out.push(`screen ${p.width}×${p.height} is larger than ${c.max_width}×${c.max_height}`)
  return out
}

/**
 * Why no online worker can give a device this hardware ('' when one can, or when workers are unknown).
 * With an engine, only that engine counts; without one, any engine (the simulated one included).
 */
export function profileFit(p: Shape, workers: FitWorker[] | null, engine?: string): string {
  if (!workers) return ''
  const caps = capsFor(workers, p.abi, engine)
  if (!caps.length) return `${p.abi} not supported`
  const reasons = caps.map((c) => limitsExceeded(p, c))
  return reasons.some((r) => !r.length) ? '' : reasons[0].join(', ')
}

/** Hardware dimensions (cpu, ram, disk, display) an engine does not enforce on the workers that run it. */
export function notEnforced(engine: string | undefined, abi: string | undefined, workers: FitWorker[] | null): string[] {
  if (!workers || !engine || !abi) return []
  const honors = capsFor(workers, abi, engine).find((x) => x.details?.honors)?.details?.honors
  if (!honors) return []
  return ['cpu', 'ram', 'disk', 'display'].filter((d) => !honors.includes(d))
}

/** For each engine an online worker supports, whether it can give this hardware ('' = yes, else why not). */
export function fitByEngine(p: Shape, workers: FitWorker[] | null): { engine: string; problem: string }[] {
  if (!workers) return []
  const engines = new Set(
    workers.filter((w) => w.status === 'online' && !w.draining).flatMap((w) => (w.capabilities ?? []).filter((c) => c.supported).map((c) => c.engine)),
  )
  return [...engines].sort().map((engine) => ({ engine, problem: profileFit(p, workers, engine) }))
}

/** Template peripherals, in the order the adapters list them (adapters.PeripheralDimensions). */
export const PERIPHERAL_DIMENSIONS = ['cameras', 'sensors', 'gps', 'battery', 'audio', 'keyboard', 'orientation', 'navigation', 'cutout', 'refresh'] as const

/**
 * For each engine an online worker supports for this ABI, the template peripherals it does not apply
 * (engines that do not report what they honour are left out: nothing is known about them).
 */
export function peripheralsNotApplied(abi: string, workers: FitWorker[] | null): { engine: string; missing: string[] }[] {
  if (!workers) return []
  const byEngine = new Map<string, string[]>()
  for (const c of capsFor(workers, abi)) {
    const honors = c.details?.honors
    if (honors && !byEngine.has(c.engine)) byEngine.set(c.engine, PERIPHERAL_DIMENSIONS.filter((d) => !honors.includes(d)))
  }
  return [...byEngine].sort(([a], [b]) => a.localeCompare(b)).map(([engine, missing]) => ({ engine, missing }))
}

/** Whether two sets of peripherals are the same (field by field: stored JSON does not keep key order). */
export function samePeripherals(a: Peripherals | null | undefined, b: Peripherals | null | undefined): boolean {
  if (!a || !b) return !a && !b
  const keys = ['camera_back', 'camera_front', 'gps', 'battery', 'audio', 'keyboard', 'orientation', 'navigation', 'cutout', 'refresh_hz'] as const
  return keys.every((k) => a[k] === b[k]) && [...(a.sensors ?? [])].sort().join() === [...(b.sensors ?? [])].sort().join()
}
