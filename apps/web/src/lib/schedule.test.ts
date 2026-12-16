import { describe, expect, it } from 'vitest'
import { cronFor, describeCron } from './schedule'

describe('simple schedules', () => {
  it('turn into cron and back into words', () => {
    expect(cronFor('weekdays', '09:00')).toBe('0 9 * * 1-5')
    expect(cronFor('daily', '18:30')).toBe('30 18 * * *')
    expect(cronFor('hourly', '07:15')).toBe('15 * * * *')
    expect(cronFor('weekly', '08:05', 0)).toBe('5 8 * * 0')
    expect(describeCron('0 9 * * 1-5')).toBe('Weekdays at 09:00')
    expect(describeCron('30 18 * * *')).toBe('Every day at 18:30')
    expect(describeCron('15 * * * *')).toBe('Every hour at :15')
    expect(describeCron('5 8 * * 0')).toBe('Every Sunday at 08:05')
    expect(describeCron('*/5 * * * *')).toBe('*/5 * * * *')
  })
})
