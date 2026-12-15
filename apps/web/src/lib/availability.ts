import type { Image, Worker } from '@/api/types'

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
