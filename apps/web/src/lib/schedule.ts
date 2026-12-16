// Plain-language schedules on top of 5-field cron (the API's format). "custom" keeps the cron text as typed.
export type Repeat = 'hourly' | 'daily' | 'weekdays' | 'weekly' | 'custom'

const DAYS = ['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday']

/** The cron expression for a simple schedule. time is "HH:MM"; weekday is 0 (Sunday) to 6. */
export function cronFor(repeat: Exclude<Repeat, 'custom'>, time: string, weekday = 1): string {
  const [h, m] = time.split(':').map((x) => Number.parseInt(x, 10))
  const hh = Number.isFinite(h) ? h : 9
  const mm = Number.isFinite(m) ? m : 0
  switch (repeat) {
    case 'hourly':
      return `${mm} * * * *`
    case 'daily':
      return `${mm} ${hh} * * *`
    case 'weekdays':
      return `${mm} ${hh} * * 1-5`
    case 'weekly':
      return `${mm} ${hh} * * ${weekday}`
  }
}

const two = (n: number) => String(n).padStart(2, '0')

/** A cron expression in words when it is one of the simple shapes above, else the expression itself. */
export function describeCron(cron: string): string {
  const f = cron.trim().split(/\s+/)
  if (f.length !== 5 || f[2] !== '*' || f[3] !== '*' || !/^\d+$/.test(f[0])) return cron
  const mm = Number(f[0])
  if (f[1] === '*' && f[4] === '*') return `Every hour at :${two(mm)}`
  if (!/^\d+$/.test(f[1])) return cron
  const at = `${two(Number(f[1]))}:${two(mm)}`
  if (f[4] === '*') return `Every day at ${at}`
  if (f[4] === '1-5') return `Weekdays at ${at}`
  if (/^[0-6]$/.test(f[4])) return `Every ${DAYS[Number(f[4])]} at ${at}`
  return cron
}
