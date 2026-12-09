// Visual vocabulary for device / run / operation states.
export type Tone = 'ok' | 'warn' | 'danger' | 'info' | 'muted'

const tones: Record<string, Tone> = {
  running: 'ok',
  succeeded: 'ok',
  online: 'ok',
  installed: 'ok',
  resolved: 'ok',
  ready: 'ok',
  stopped: 'muted',
  cancelled: 'muted',
  offline: 'danger',
  revoked: 'danger',
  error: 'danger',
  failed: 'danger',
  critical: 'danger',
  needs_reconciliation: 'danger',
  unknown: 'warn',
  warning: 'warn',
  waiting_approval: 'warn',
  acknowledged: 'warn',
  open: 'warn',
  creating: 'info',
  starting: 'info',
  stopping: 'info',
  deleting: 'info',
  queued: 'info',
  pending: 'info',
  provisioning: 'info',
  partial: 'warn',
  approved: 'ok',
  rejected: 'danger',
  proposed: 'info',
  executed: 'ok',
  cancelling: 'info',
  installing: 'info',
  skipped: 'muted',
  info: 'info',
}

export function toneOf(state: string | null | undefined): Tone {
  return tones[state ?? ''] ?? 'muted'
}

export const terminalRunStates = new Set(['succeeded', 'failed', 'cancelled', 'needs_reconciliation'])

export function canStart(d: { state: string; quarantined: boolean; worker_status: string | null }): boolean {
  return !d.quarantined && d.worker_status === 'online' && (d.state === 'stopped' || d.state === 'error')
}

export function canStop(d: { state: string; worker_status: string | null }): boolean {
  return d.worker_status === 'online' && (d.state === 'running' || d.state === 'starting' || d.state === 'error')
}
