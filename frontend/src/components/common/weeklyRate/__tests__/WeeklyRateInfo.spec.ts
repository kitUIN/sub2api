import { afterEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { nextTick } from 'vue'
import WeeklyRateInfo from '../WeeklyRateInfo.vue'
import { weeklyConfig } from '../weeklyRate'
import common from '@/i18n/locales/zh/common'
import overview from '@/i18n/locales/zh/admin/overview'
import en from '@/i18n/locales/en/common'
import enOverview from '@/i18n/locales/en/admin/overview'

function options(locale = 'zh') {
  return {
    plugins: [createI18n({ legacy: false, locale, messages: {
      zh: { ...common, admin: overview }, en: { ...en, admin: enOverview }
    } })],
    stubs: { teleport: true }
  }
}
const field = (name: string) => `[data-testid="${name}"]`

describe('WeeklyRateInfo', () => {
  afterEach(() => vi.useRealTimers())
  it('does not tag a fixed group as dynamic', () => {
    const view = mount(WeeklyRateInfo, { global: options() })
    expect(view.find('button').exists()).toBe(false)
    view.unmount()
  })

  it('shows a clearly marked example, including both plateaus and expanded charts with read-only defaults', async () => {
    const view = mount(WeeklyRateInfo, { props: { general: true }, global: options(), attachTo: document.body })
    const button = view.get(field('weekly-rate-info'))
    expect(button.attributes('aria-haspopup')).toBe('dialog')
    await button.trigger('click')
    const dialog = view.get('[role="dialog"]')
    expect(dialog.text()).toContain('默认参数')
    expect(dialog.text()).toContain('模拟数据')
    expect(dialog.text()).toContain('16.67%')
    expect(dialog.text()).toContain('8.33%')
    expect(dialog.text()).toContain('1× 平台')
    expect(dialog.text()).toContain('末端平台')
    expect(dialog.get(field('weekly-rate-rules')).attributes('open')).toBeDefined()
    expect(dialog.get(field('rule-price')).text()).toContain('$8 × 0.7698 ≈ $6.1584')
    expect(dialog.find('[role="switch"]').exists()).toBe(false)
    const parameters = dialog.get(field('weekly-rate-parameters'))
    expect(parameters.find('input').exists()).toBe(false)
    expect(parameters.get(field('policy-weekend')).text()).toBe('已启用')
    expect(parameters.find(field('policy-fallback')).exists()).toBe(false)
    expect(dialog.get(field('weekly-example-toggle')).attributes('aria-expanded')).toBe('true')
    expect(dialog.findAll('svg[role="img"]')).toHaveLength(2)
    await dialog.get(field('weekly-example-toggle')).trigger('click')
    expect(dialog.findAll('svg[role="img"]')).toHaveLength(0)
    expect(parameters.classes()).toContain('col-span-full')
    await dialog.get(field('weekly-example-toggle')).trigger('click')
    expect(parameters.classes()).not.toContain('col-span-full')
    expect(dialog.findAll('svg[role="img"]')).toHaveLength(2)
    expect(dialog.find(field('compare-rate')).exists()).toBe(false)
    await dialog.get(field('scenario-used')).setValue('100')
    expect(dialog.text()).toContain('模拟额度已用完')
    expect(dialog.text()).not.toMatch(/undefined|NaN|账号快照|应用到分组/)
    await dialog.get(field('on-plan')).trigger('click')
    expect(dialog.get(field('metric-estimate')).text()).toBe('1×')
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await nextTick()
    expect(view.find('[role="dialog"]').exists()).toBe(false)
    expect(document.activeElement).toBe(button.element)
    view.unmount()
  })

  it('shows every configured parameter and the fallback without letting the user edit them', async () => {
    const config = {
      min_multiplier: 0.0525, max_multiplier: 1.6, sensitivity: 1.45, buffer_percent: 0,
      night_percent: 11.2, weekend_percent: 32, early_finish_hours: 0, fade_hours: 9.5
    }
    const policy = { weekend: false, config, fallback_multiplier: 1.125 }
    const view = mount(WeeklyRateInfo, { props: { policy, name: 'Pro' }, global: options() })
    await view.get(field('weekly-rate-info')).trigger('click')
    const panel = view.get(field('weekly-rate-parameters'))
    expect(panel.text()).toContain('分组计价参数')
    expect(panel.find('input, select, button').exists()).toBe(false)
    expect(view.findAll('svg[role="img"]')).toHaveLength(2)
    for (const [key, value] of Object.entries({
      min_multiplier: '0.0525×', max_multiplier: '1.6×', sensitivity: '1.45', buffer_percent: '0%',
      night_percent: '11.2%', weekend_percent: '32%', early_finish_hours: '0h', fade_hours: '9.5h',
      weekend: '已禁用', fallback: '1.125×'
    })) {
      expect(panel.get(field('policy-' + key)).text()).toContain(value)
    }
    expect(panel.get(field('policy-weekend_percent')).text()).toContain('未生效')
    expect(view.text()).toContain('14.29%')
    await view.get(field('scenario-used')).setValue('100')
    expect(view.get(field('weekly-rate-rules')).text()).toContain('1.125×')
    await view.get(field('weekly-example-toggle')).trigger('click')
    await view.get('[aria-label="Close modal"]').trigger('click')
    await view.get(field('weekly-rate-info')).trigger('click')
    expect(view.findAll('svg[role="img"]')).toHaveLength(2)
    view.unmount()
  })

  it('counts down from now, keeps a manual scenario separate and restores the most recent reading', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-12-25T02:30:00Z'))
    const snapshot = { remaining_percent: 37.5, reset_at: '2026-12-28T03:30:00Z', quoted_at: '2026-12-25T00:15:00Z' }
    const policy = { weekend: true, config: weeklyConfig(), fallback_multiplier: 1.3, snapshot }
    const view = mount(WeeklyRateInfo, { props: { policy, name: 'Pro' }, global: options() })
    await view.get(field('weekly-rate-info')).trigger('click')
    const input = (key: string) => view.get<HTMLInputElement>(field('scenario-' + key))
    const label = () => view.get(field('scenario-source')).text()
    expect(label()).toBe('当前分组数据')
    expect(view.get(field('scenario-as-of')).text()).toContain('2026-12-25 08:15:00')
    expect(view.get(field('metric-remaining')).text()).toBe('37.5%')
    expect(input('percent').element.value).toBe('62.5')
    expect(input('reset').element.value).toBe('2026-12-28T11:30')
    expect(input('minutes').element.value).toBe('4380')
    await vi.advanceTimersByTimeAsync(60000)
    expect(input('minutes').element.value).toBe('4379')
    await input('minutes').setValue('3600')
    await input('price').setValue('16')
    await view.get(field('on-plan')).trigger('click')
    expect(label()).toBe('模拟数据')
    expect(view.get(field('metric-estimate')).text()).toBe('1×')
    expect(input('price').element.value).toBe('16')
    await vi.advanceTimersByTimeAsync(60000)
    await view.setProps({ policy: { ...policy, snapshot: { ...snapshot, remaining_percent: 18 } } })
    expect(input('minutes').element.value).toBe('3600')
    expect(view.get(field('metric-estimate')).text()).toBe('1×')
    await view.get(field('restore-scenario')).trigger('click')
    expect(input('minutes').element.value).toBe('4378')
    expect(input('percent').element.value).toBe('82')
    expect(input('price').element.value).toBe('8')
    expect(label()).toBe('当前分组数据')
    await view.setProps({ policy: { ...policy, snapshot: { ...snapshot, remaining_percent: 0 } } })
    expect(view.get(field('metric-remaining')).text()).toBe('0%')
    expect(view.get(field('metric-estimate')).text()).toBe('1.3×')
    expect(view.get(field('metric-price')).text()).toBe('$10.4')
    expect(view.text()).toContain('使用固定倍率 · 1.3×')
    expect(view.text()).not.toContain('模拟额度已用完')
    vi.setSystemTime(new Date(snapshot.reset_at))
    await vi.advanceTimersByTimeAsync(1000)
    expect(label()).toBe('模拟数据')
    view.unmount()
  })

  it('selects a live group for the general guide and switches the data with the selected policy', async () => {
    const snapshot = { remaining_percent: 20, quoted_at: new Date().toISOString(),
      reset_at: new Date(Date.now() + 3600000).toISOString() }
    const groups = [
      { id: 1, name: 'Fixed' },
      { id: 2, name: 'Inactive', weekly_rate_policy: { weekend: false, config: weeklyConfig() } },
      { id: 3, name: 'Current', weekly_rate_policy: { weekend: true, config: weeklyConfig(), snapshot } }
    ]
    const view = mount(WeeklyRateInfo, { props: { general: true, groups }, global: options() })
    await view.get(field('weekly-rate-info')).trigger('click')
    const picker = view.get<HTMLSelectElement>(field('weekly-group'))
    expect(picker.element.value).toBe('3')
    expect(picker.findAll('option')).toHaveLength(2)
    expect(view.get(field('metric-remaining')).text()).toBe('20%')
    await picker.setValue('2')
    expect(view.get(field('scenario-source')).text()).toBe('模拟数据')
    expect(view.get(field('policy-weekend')).text()).toBe('已禁用')
    await picker.setValue('3')
    expect(view.get(field('scenario-source')).text()).toBe('当前分组数据')
    view.unmount()
  })

  it('uses the selected group policy in English and stops the parent click', async () => {
    const policy = { weekend: false, config: { ...weeklyConfig(), night_percent: 0, max_multiplier: 1.45 } }
    const select = vi.fn()
    const view = mount({
      components: { WeeklyRateInfo },
      setup: () => ({ policy, select }),
      template: '<div @click="select"><WeeklyRateInfo name="Pro" :policy="policy" /></div>'
    }, { global: options('en') })
    await view.get(field('weekly-rate-info')).trigger('click')
    expect(select).not.toHaveBeenCalled()
    const dialog = view.get('[role="dialog"]')
    expect(dialog.text()).toContain('Pro · How dynamic rates work')
    expect(dialog.text()).toContain('0.001–1.45×')
    expect(dialog.text()).toContain('14.29%')
    expect(dialog.text()).toContain('w = 1')
    expect(dialog.text()).toContain('n = 0')
    expect(dialog.text()).not.toContain('admin.groups.')
    expect(dialog.text()).not.toContain('default settings')
    view.unmount()
  })
})
