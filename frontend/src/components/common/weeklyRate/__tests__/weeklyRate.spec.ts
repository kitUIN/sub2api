import { describe, expect, it } from 'vitest'
import { beijingTime, hour, parseBeijing, previewScenario, validField, weeklyConfig, weeklyPlan } from '../weeklyRate'

describe('weekly rate simulation', () => {
  // Same independent reference vectors as TestWeeklyRateMatchesSevenDaySchedule.
  it('matches the server at a non-midnight reset, including the final minutes', () => {
    const reset = parseBeijing('2026-12-28T11:30')
    expect(reset).toBe(Date.parse('2026-12-28T03:30:00Z'))
    expect(beijingTime(reset)).toBe('2026-12-28T11:30:00')
    const plan = weeklyPlan(reset, true, weeklyConfig())
    for (const [hours, used, expected] of [
      [168, 0, 1], [126, 15, 0.8387], [126, 88, 2], [73, 54, 0.7698],
      [40, 55, 0.3998], [24, 99, 2], [13, 99, 1.236], [6, 86, 0.4287],
      [2, 99.95, 1], [1, 99.95, 1], [0.001, 60, 0.001]
    ]) {
      expect(plan.at(hours).rate(used)).toBe(expected)
    }
    expect(plan.at(20).rate(100)).toBeNull()
    expect(plan.at(0).rate(20)).toBeNull()
  })

  it('keeps the plan continuous and allocates one complete week across all reset days', () => {
    const reset = parseBeijing('2026-12-28T11:33:31')
    for (const weekend of [true, false]) {
      for (let i = 0; i < 7; i++) {
        const plan = weeklyPlan(reset + i * 24 * hour, weekend, weeklyConfig())
        expect(plan.weekday * 5 + plan.weekend * 2).toBeCloseTo(100, 10)
        expect(plan.segments.filter(s => s.kind === 'night').reduce((v, s) => v + s.end - s.start, 0)).toBeCloseTo(40)
        expect(plan.segments.filter(s => s.kind === 'weekend').reduce((v, s) => v + s.end - s.start, 0)).toBeCloseTo(48)
        let previous = 0
        for (let h = 1; h <= 168; h++) {
          const point = plan.at(h)
          expect(point.planned).toBeGreaterThan(previous)
          expect(point.rate((1 - point.planned) * 100)).toBe(1)
          previous = point.planned
        }
        expect(previous).toBe(1)
      }
    }
  })

  it('matches TestWeeklyRateCustomSchedule including zero quota, custom bounds and taper', () => {
    const c = { min_multiplier: 0.2, max_multiplier: 1.8, sensitivity: 2, early_finish_hours: 4,
      fade_hours: 84, weekend_percent: 0, night_percent: 0, buffer_percent: 0 }
    const reset = parseBeijing('2026-12-28T00:00')
    const plan = weeklyPlan(reset, true, c)
    expect(plan.at(84).rate(50)).toBe(0.49)
    expect(plan.at(60).rate(90)).toBe(1.56)
    expect(plan.at(48).planned).toBe(0)
    expect(plan.at(48).rate(99)).toBe(0.2)
    c.early_finish_hours = c.fade_hours = 0
    expect(weeklyPlan(reset, true, c).at(60).rate(90)).toBe(1.8)
    c.buffer_percent = 10
    expect(weeklyPlan(reset, true, c).at(84).rate(50)).toBe(0.5625)
    expect(validField('min_multiplier', 0.0011)).toBe(true)
    expect(validField('min_multiplier', 0.00111)).toBe(false)
    expect(validField('buffer_percent', 0)).toBe(true)
    expect(validField('night_percent', 101)).toBe(false)
  })

  it('uses the current countdown with the last known usage and rejects stale or malformed windows', () => {
    expect(previewScenario({ status: 'active', multiplier: 0.7698, remaining_percent: 46,
      reset_at: '2026-12-28T03:30:00Z', quoted_at: '2026-12-25T02:30:00Z'
    }, Date.parse('2026-12-25T04:00:00Z'))).toMatchObject({ hours: 71.5, used: 54, account: true })
    const now = Date.parse('2026-12-27T11:00:00Z')
    const window = { quoted_at: '2026-12-27T05:00:00Z', reset_at: '2026-12-28T03:30:00Z' }
    expect(previewScenario({ ...window, remaining_percent: 0 }, now)).toMatchObject({ used: 100, hours: 16.5, account: true })
    expect(previewScenario({ ...window, status: 'exhausted', multiplier: 1.2 }, now)).toMatchObject({ used: 100, account: true })
    expect(previewScenario({ ...window, remaining_percent: 100 }, now)).toMatchObject({ used: 0, account: true })
    expect(previewScenario({ ...window, remaining_percent: 36 }, Date.parse(window.reset_at)).account).toBe(false)
    expect(previewScenario({ ...window, remaining_percent: 36, quoted_at: 'broken' }, now).account).toBe(false)
    expect(previewScenario({ ...window, remaining_percent: 36, reset_at: '2027-01-10T00:00:00Z' }, now).account).toBe(false)
    expect(previewScenario({ ...window, remaining_percent: 110 }, now).account).toBe(false)
    expect(previewScenario({ ...window, status: 'snapshot', multiplier: 1.3, remaining_percent: 50 }, now).account).toBe(false)
    expect(previewScenario({ status: 'account', multiplier: 0.85 }).account).toBe(false)
    expect(previewScenario().account).toBe(false)
  })
})
