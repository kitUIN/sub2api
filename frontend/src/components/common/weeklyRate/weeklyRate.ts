import type { WeeklyRateConfig, WeeklyRateMode, WeeklyRateQuote, WeeklyRateSnapshot } from '@/types'

export interface WeeklySettings {
  weekly_rate_mode: WeeklyRateMode
  weekly_rate_config: WeeklyRateConfig
  rate_multiplier: number
}

export const weeklySections = [
  { title: 'limits', fields: ['min_multiplier', 'max_multiplier', 'sensitivity', 'buffer_percent'] },
  { title: 'allocation', fields: ['night_percent', 'weekend_percent'] },
  { title: 'timing', fields: ['early_finish_hours', 'fade_hours'] }
] as const

export const fieldRanges = {
  min_multiplier: [0.001, 1, '×'],
  max_multiplier: [1, 2, '×'],
  sensitivity: [0.1, 5, ''],
  buffer_percent: [0, 100, '%'],
  night_percent: [0, 100, '%'],
  weekend_percent: [0, 100, '%'],
  early_finish_hours: [0, 48, 'h'],
  fade_hours: [0, 168, 'h']
} as const

export function weeklyConfig(config?: WeeklyRateConfig): WeeklyRateConfig {
  return {
    min_multiplier: 0.001, max_multiplier: 2, sensitivity: 1, buffer_percent: 5,
    weekend_percent: 50, night_percent: 25, early_finish_hours: 2, fade_hours: 24,
    ...config
  }
}

export function sameWeeklyConfig(a: WeeklyRateConfig, b?: WeeklyRateConfig) {
  const other = weeklyConfig(b)
  return (Object.keys(fieldRanges) as (keyof WeeklyRateConfig)[]).every(key => a[key] === other[key])
}

export function validFixedRate(value: number) {
  return Number.isFinite(value) && value >= 0.001 && value <= 999999.9999 &&
    Math.round(value * 10000) / 10000 === value
}

export function validField(key: keyof WeeklyRateConfig, value: number) {
  const [min, max, unit] = fieldRanges[key]
  return Number.isFinite(value) && value >= min && value <= max &&
    (unit !== '×' || Math.round(value * 10000) / 10000 === value)
}

export const hour = 3600000
export const week = 168
const offset = 8 * hour

// Shift to a fixed UTC+8 wall clock for both the timeline and datetime-local.
// Never parse a Beijing input in the browser's local time zone.
export function beijingTime(ms: number) {
  return new Date(ms + offset).toISOString().slice(0, 19)
}

export function parseBeijing(value: string) {
  return Date.parse(value + '+08:00')
}

// The reading can predate opening the dialog. Count down to the reset from
// now, keeping the last known usage until another reading is available.
export function previewScenario(input?: WeeklyRateQuote | WeeklyRateSnapshot, now = Date.now()) {
  const status = input && 'status' in input ? input.status : undefined
  const remaining = status === 'exhausted' ? 0 : input?.remaining_percent
  const reset = Date.parse(input?.reset_at || '')
  const quoted = Date.parse(input?.quoted_at || '')
  const hours = (reset - now) / hour
  if ((!status || status === 'active' || status === 'exhausted') &&
      typeof remaining === 'number' && remaining >= 0 && remaining <= 100 &&
      reset > quoted && reset - quoted <= week * hour && hours > 0 && hours <= week) {
    return { reset, hours, used: 100 - remaining, account: true, quotedAt: quoted }
  }
  const nextMonday = new Date(now + offset)
  nextMonday.setUTCDate(nextMonday.getUTCDate() + 8 - (nextMonday.getUTCDay() || 7))
  nextMonday.setUTCHours(11, 30, 0, 0)
  return { reset: nextMonday.getTime() - offset, hours: 73, used: 54, account: false }
}

export interface QuotaSegment {
  start: number
  end: number
  kind: 'weekend' | 'night' | 'day'
  weight: number
}

export function dailyAllocation(weekend: boolean, config: WeeklyRateConfig) {
  const w = weekend ? config.weekend_percent / 100 : 1
  const days = 5 + 2 * w
  return { w, days, weekday: 100 / days, weekend: 100 * w / days }
}

// Mirror backend/internal/service/group_weekly_rate.go. Break only at Beijing
// midnight and weekday 08:00 so partial days and the actual elbows are exact.
export function weeklyPlan(reset: number, weekend: boolean, c: WeeklyRateConfig) {
  const { w, days, weekday, weekend: weekendShare } = dailyAllocation(weekend, c)
  const n = c.night_percent / 100
  const segments: QuotaSegment[] = []
  const start = reset - week * hour
  for (let t = start; t < reset;) {
    const clock = new Date(t + offset)
    const off = clock.getUTCDay() === 0 || clock.getUTCDay() === 6
    const night = !off && clock.getUTCHours() < 8
    const boundary = clock.setUTCHours(night ? 8 : 24, 0, 0, 0) - offset
    const end = Math.min(reset, boundary)
    const weight = off ? w / 24 : (night ? n : 1) / (16 + 8 * n)
    segments.push({ start: (t - start) / hour, end: (end - start) / hour,
      kind: off ? 'weekend' : night ? 'night' : 'day', weight })
    t = end
  }
  function remaining(hoursLeft: number) {
    if (hoursLeft >= week) return 1
    let sum = 0
    for (const s of segments) {
      sum += Math.max(0, s.end - Math.max(s.start, week - hoursLeft)) * s.weight
    }
    return Math.min(1, sum / days)
  }
  const tail = remaining(c.early_finish_hours)
  function at(hoursLeft: number) {
    const planned = remaining(hoursLeft)
    const early = Math.max(0, (planned - tail) / (1 - tail))
    const buffer = Math.min(c.buffer_percent / 100, planned)
    const share = hoursLeft <= c.early_finish_hours ? 0 : hoursLeft >= c.fade_hours ? 1 :
      (hoursLeft - c.early_finish_hours) / (c.fade_hours - c.early_finish_hours)
    const taper = (v: number) => v > 1 && share < 1 ? 1 + (v - 1) * share : v
    const round = (v: number) => Math.round(v * 10000) / 10000

    function breakdown(used: number) {
      // The server falls back at exhaustion or reset. Keep that separate from
      // the continuous curve for valid snapshots just before the boundary.
      if (used >= 100 || hoursLeft <= 0) return null
      const actual = (100 - used) / 100
      const reference = Math.min(planned, Math.max(early, actual))
      const raw = ((reference + buffer) / (actual + buffer)) ** c.sensitivity
      const limited = Math.min(c.max_multiplier, Math.max(c.min_multiplier, raw))
      return { actual, reference, limited, multiplier: round(taper(limited)) }
    }
    const rate = (used: number) => breakdown(used)?.multiplier ?? null

    // Solve the fast-use branch for the configured ceiling. A large buffer
    // may keep the whole curve below the ceiling even at near-zero quota.
    const capRemaining = (early + buffer) / c.max_multiplier ** (1 / c.sensitivity) - buffer
    const ceiling = round(taper(c.max_multiplier))
    const cappedFrom = ceiling > 1 && capRemaining > 0 ? 1 - capRemaining : null
    return { planned, early, tail, buffer, share, ceiling, cappedFrom, breakdown, rate }
  }
  return { segments, at, weekday, weekend: weekendShare }
}

export type WeeklyPoint = ReturnType<ReturnType<typeof weeklyPlan>['at']>
