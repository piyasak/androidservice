// Desktop-only routes (ADR 0006): served by the desktop core through the webview, not by the control plane.
import { ApiError } from './client'

export interface SetupPackage {
  path: string
  display: string
  revision: string
  license: string
  size: number
}

export interface SetupLicense {
  id: string
  text: string
  sha256: string
  accepted: boolean
}

export interface SetupProgress {
  phase: 'download' | 'extract' | 'done'
  package: string
  done: number
  total: number
}

export type SetupState = 'installed' | 'needs_setup' | 'installing' | 'unavailable' | 'unsupported'

export interface AndroidSetup {
  state: SetupState
  sdk_root: string
  missing: string[]
  packages: SetupPackage[]
  licenses: SetupLicense[]
  bytes: number
  progress?: SetupProgress
  error?: string
  /** The emulator's hardware acceleration check, once installed. Android cannot run without it. */
  accel?: { ok: boolean; message: string; help?: string }
}

async function call<T>(method: string, path: string, body?: unknown): Promise<T> {
  let resp: Response
  try {
    resp = await fetch(`/desktop/android-sdk${path}`, {
      method,
      headers: body === undefined ? { Accept: 'application/json' } : { Accept: 'application/json', 'Content-Type': 'application/json' },
      body: body === undefined ? undefined : JSON.stringify(body),
    })
  } catch {
    throw new ApiError(0, 'network_error', 'The desktop core is not reachable.')
  }
  const data = (await resp.json().catch(() => ({}))) as { error?: { code?: string; message?: string } }
  if (!resp.ok) {
    throw new ApiError(resp.status, data.error?.code ?? 'error', data.error?.message ?? `HTTP ${resp.status}`)
  }
  return data as T
}

export const androidSetup = {
  status: () => call<AndroidSetup>('GET', ''),
  install: (accepted: Pick<SetupLicense, 'id' | 'sha256'>[]) => call<AndroidSetup>('POST', '/install', { accepted }),
  cancel: () => call<{ cancelling: boolean }>('POST', '/cancel', {}),
}

/** Percent of the download done, 0–100. */
export function setupPercent(p: SetupProgress | undefined): number {
  if (!p || p.total <= 0) return 0
  return Math.min(100, Math.max(0, Math.floor((p.done / p.total) * 100)))
}

/** Licences still to accept, and whether every one has been ticked. */
export function readyToInstall(licenses: SetupLicense[], ticked: Record<string, boolean>): boolean {
  return licenses.every((l) => l.accepted || ticked[l.id] === true)
}

const SKIP_KEY = 'df.androidSetup.skipped'

export function setupSkipped(): boolean {
  try {
    return localStorage.getItem(SKIP_KEY) === '1'
  } catch {
    return false
  }
}

export function skipSetup(skip = true): void {
  try {
    if (skip) localStorage.setItem(SKIP_KEY, '1')
    else localStorage.removeItem(SKIP_KEY)
  } catch {
    /* storage unavailable: the prompt shows again next launch */
  }
}

const PROMPTED_KEY = 'df.androidSetup.prompted'

/** Whether Android setup was already opened by itself once (later launches show a banner on Devices instead). */
export function setupPrompted(): boolean {
  try {
    return localStorage.getItem(PROMPTED_KEY) === '1'
  } catch {
    return false
  }
}

export function markSetupPrompted(): void {
  try {
    localStorage.setItem(PROMPTED_KEY, '1')
  } catch {
    /* storage unavailable: the prompt may show again next launch */
  }
}

/** A path with the home folder shown as "~" (the full path stays available as a tooltip). */
export function shortPath(p: string): string {
  return p.replace(/^\/(Users|home)\/[^/]+(?=\/|$)/, '~').replace(/^[A-Za-z]:\\Users\\[^\\]+(?=\\|$)/, '~')
}
