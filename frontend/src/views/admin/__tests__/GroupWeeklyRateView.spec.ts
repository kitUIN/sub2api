import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, RouterLinkStub } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import GroupWeeklyRateView from '../GroupWeeklyRateView.vue'
import { weeklyConfig } from '@/components/common/weeklyRate/weeklyRate'
import overview from '@/i18n/locales/zh/admin/overview'
import common from '@/i18n/locales/zh/common'

const { getById, update, showError, showSuccess } = vi.hoisted(() => ({
  getById: vi.fn(), update: vi.fn(), showError: vi.fn(), showSuccess: vi.fn()
}))
vi.mock('@/api/admin', () => ({ adminAPI: { groups: { getById, update } } }))
vi.mock('@/stores/app', () => ({ useAppStore: () => ({ showError, showSuccess }) }))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => ({ isSimpleMode: false }) }))
vi.mock('@/components/layout/AppLayout.vue', () => ({ default: { template: '<main><slot /></main>' } }))

const group = {
  id: 42, platform: 'openai', name: 'Weekly', weekly_rate_mode: 'weekend',
  weekly_rate_config: weeklyConfig(), rate_multiplier: 1.7,
  weekly_rate: {
    status: 'active', multiplier: 0.7698, remaining_percent: 46,
    reset_at: '2026-12-28T03:30:00Z', quoted_at: '2026-12-25T02:30:00Z'
  }
}

async function open() {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/admin/groups', name: 'AdminGroups', component: { template: '<div />' } },
      { path: '/admin/groups/:id/weekly-rate', component: GroupWeeklyRateView }
    ]
  })
  await router.push('/admin/groups/42/weekly-rate')
  const i18n = createI18n({ legacy: false, locale: 'zh', messages: { zh: { ...common, admin: overview } } })
  const wrapper = mount({ template: '<RouterView />' }, {
    global: { plugins: [router, i18n], stubs: { RouterLink: RouterLinkStub } }
  })
  await flushPromises()
  expect(getById).toHaveBeenCalledWith(42)
  return wrapper
}
const field = (key: string) => `[data-testid="${key}"]`

describe('GroupWeeklyRateView', () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date(group.weekly_rate.quoted_at))
    getById.mockResolvedValue(group)
    update.mockImplementation(async (id, changes) => ({ ...group, ...changes, id }))
  })
  afterEach(() => {
    vi.useRealTimers()
    vi.clearAllMocks()
  })

  it('renders the current rate only and keeps the scenario and prices separate from saved settings', async () => {
    const wrapper = await open()
    expect(wrapper.findAll('svg[role="img"]')).toHaveLength(2)
    expect(wrapper.get(field('scenario-source')).text()).toBe('当前分组数据')
    expect(wrapper.get(field('metric-estimate')).text()).toBe('0.7698×')
    expect(wrapper.get(field('metric-price')).text()).toBe('$6.1584')
    await wrapper.get(field('on-plan')).trigger('click')
    expect(wrapper.get(field('metric-estimate')).text()).toBe('1×')
    await wrapper.get(field('scenario-used')).setValue('100')
    expect(wrapper.get(field('metric-estimate')).text()).toBe('—')
    expect(wrapper.text()).toContain('本周额度已用完')
    await wrapper.get(field('restore-scenario')).trigger('click')
    expect(wrapper.get(field('metric-estimate')).text()).toBe('0.7698×')
    await wrapper.get(field('scenario-price')).setValue('12')
    await wrapper.get(field('axis-usd')).trigger('click')
    expect(wrapper.get(field('metric-price')).text()).toBe('$9.2376')
    expect(wrapper.findAll('svg[role="img"]')[1].text()).toContain('$24')
    expect(wrapper.find(field('compare-rate')).exists()).toBe(false)
    const [quota, price] = wrapper.findAll('svg[role="img"]')
    expect(quota.findAll('polyline')).toHaveLength(2)
    expect(price.findAll('polyline')).toHaveLength(1)
    expect(wrapper.text()).not.toMatch(/对照线|对照曲线|早期周末算法|固定涨跌幅/)
    await wrapper.get(field('scenario-minutes')).setValue('1440')
    await wrapper.get(field('scenario-used')).setValue('99')
    await wrapper.get(field('max_multiplier')).setValue('1.6')
    expect(wrapper.get(field('metric-estimate')).text()).toBe('1.6×')
    expect(wrapper.html()).not.toContain('NaN')
    expect(update).not.toHaveBeenCalled()
    await wrapper.get(field('apply-weekly-rate')).trigger('click')
    await flushPromises()
    expect(update).toHaveBeenCalledWith(42, {
      weekly_rate_mode: 'weekend', weekly_rate_config: { ...weeklyConfig(), max_multiplier: 1.6 }, rate_multiplier: 1.7
    })
    expect(showSuccess).toHaveBeenCalledOnce()
    expect(group.weekly_rate_config.max_multiplier).toBe(2)
    wrapper.unmount()
  })

  it('seeds a fixed group preview from the current reading without enabling it', async () => {
    getById.mockResolvedValueOnce({ ...group, weekly_rate_mode: '', weekly_rate: undefined,
      weekly_rate_preview: { remaining_percent: 31.5, reset_at: group.weekly_rate.reset_at, quoted_at: group.weekly_rate.quoted_at } })
    vi.setSystemTime(new Date('2026-12-25T06:00:00Z'))
    const wrapper = await open()
    expect(wrapper.get(field('editor-enabled')).attributes('aria-checked')).toBe('false')
    expect(wrapper.get(field('metric-remaining')).text()).toBe('31.5%')
    expect(wrapper.get<HTMLInputElement>(field('scenario-minutes')).element.value).toBe('4170')
    await wrapper.get(field('editor-enabled')).trigger('click')
    expect(wrapper.get(field('metric-remaining')).text()).toBe('31.5%')
    expect(update).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('rejects invalid settings, restores defaults and lets admins retry after a failed save', async () => {
    const wrapper = await open()
    const save = wrapper.get(field('apply-weekly-rate'))
    for (const [key, value] of [['min_multiplier', '0.0001'], ['max_multiplier', '2.1'], ['sensitivity', ''],
      ['night_percent', '-1'], ['buffer_percent', '101'], ['fade_hours', '1']]) {
      await wrapper.get(field(key)).setValue(value)
      expect(save.attributes('disabled')).toBeDefined()
      expect(wrapper.html()).not.toContain('NaN')
      await wrapper.get(field('defaults')).trigger('click')
      expect(save.attributes('disabled')).toBeUndefined()
    }
    await wrapper.get(field('weekend_percent')).setValue('0')
    await wrapper.get(field('editor-enabled')).trigger('click')
    expect(wrapper.get(field('editor-weekend')).attributes('disabled')).toBeDefined()
    expect(wrapper.get(field('editor-weekend')).attributes('aria-checked')).toBe('true')
    update.mockRejectedValueOnce(new Error('failed'))
    await save.trigger('click')
    await flushPromises()
    expect(showError).toHaveBeenCalledOnce()
    await save.trigger('click')
    await flushPromises()
    expect(update).toHaveBeenLastCalledWith(42, {
      weekly_rate_mode: '', weekly_rate_config: { ...weeklyConfig(), weekend_percent: 0 }, rate_multiplier: 1.7
    })
    wrapper.unmount()
  })

  it('shows live formulas after the charts, including the two plateaus, equal cutoffs and fallback', async () => {
    const wrapper = await open()
    const rules = wrapper.get(field('weekly-rate-rules'))
    expect(rules.attributes('open')).toBeDefined()
    expect(wrapper.get('.weekly-columns').element.lastElementChild).toBe(rules.element)
    expect(rules.text()).toContain('算法规则与公式')
    expect(wrapper.get(field('rule-band')).text()).toContain('65.741%')
    expect(wrapper.get(field('rule-price')).text()).toContain('$8 × 0.7698 ≈ $6.1584')
    const weekend = wrapper.get(field('editor-weekend'))
    expect(weekend.attributes('role')).toBe('switch')
    expect(weekend.attributes('aria-checked')).toBe('true')
    await weekend.trigger('click')
    expect(rules.text()).toContain('w = 1')
    expect(wrapper.get(field('rule-band')).text()).not.toContain('65.741%')
    await weekend.trigger('click')
    await wrapper.get(field('scenario-minutes')).setValue('1260')
    expect(wrapper.get(field('rule-cap')).text()).toContain('1.8636×')
    await wrapper.get(field('scenario-minutes')).setValue('780')
    expect(wrapper.get(field('rule-cap')).text()).toContain('不会触顶')
    await wrapper.get(field('fade_hours')).setValue('2')
    expect(rules.text()).not.toContain('/ (f − a)')
    await wrapper.get(field('scenario-minutes')).setValue('120')
    expect(wrapper.get(field('rule-cap')).text()).toContain('不再加价')
    await wrapper.get(field('scenario-used')).setValue('100')
    expect(rules.text()).toContain('回退至 1.7×')
    expect(rules.text()).not.toMatch(/NaN|Infinity/)
    expect(wrapper.find(field('rule-price')).exists()).toBe(false)
    expect(update).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('previews weekend allocation before first activation and protects the fixed rate', async () => {
    getById.mockResolvedValueOnce({ ...group, weekly_rate_mode: '', weekly_rate: undefined })
    const wrapper = await open()
    const toggle = wrapper.get(field('editor-enabled'))
    const fixed = wrapper.get(field('fallback'))
    expect(wrapper.get(field('editor-weekend')).attributes('aria-checked')).toBe('true')
    expect(wrapper.text()).toContain('周末每天 8.33%')
    await fixed.setValue('')
    expect(toggle.attributes('disabled')).toBeDefined()
    await fixed.setValue(1.25)
    await toggle.trigger('click')
    expect(fixed.attributes('disabled')).toBeDefined()
    expect(wrapper.get(field('editor-weekend')).attributes('disabled')).toBeUndefined()
    await wrapper.get(field('apply-weekly-rate')).trigger('click')
    await flushPromises()
    expect(update).toHaveBeenCalledWith(42, expect.objectContaining({ weekly_rate_mode: 'weekend', rate_multiplier: 1.25 }))
    wrapper.unmount()
  })

  it('prevents editing unsupported groups', async () => {
    getById.mockResolvedValueOnce({ ...group, platform: 'gemini' })
    const wrapper = await open()
    expect(wrapper.find(field('apply-weekly-rate')).exists()).toBe(false)
    expect(wrapper.get('[role="alert"]').text()).toContain('OpenAI')
    wrapper.unmount()
  })
})
