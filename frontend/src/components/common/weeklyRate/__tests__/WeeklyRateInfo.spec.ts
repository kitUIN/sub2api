import { describe, expect, it, vi } from 'vitest'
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
