import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, RouterLinkStub } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import GroupWeeklyRateView from '../GroupWeeklyRateView.vue'
import { weeklyConfig } from '@/components/admin/group/weeklyRate'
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
    getById.mockResolvedValue(group)
    update.mockImplementation(async (id, changes) => ({ ...group, ...changes, id }))
  })
  afterEach(() => vi.clearAllMocks())

  it('renders both graphs and keeps scenario, comparisons and prices separate from saved settings', async () => {
    const wrapper = await open()
    expect(wrapper.findAll('svg[role="img"]')).toHaveLength(2)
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
    await wrapper.get(field('compare-rate')).setValue('fixed')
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
    await wrapper.get(field('editor-enabled')).setValue(false)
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

  it('prevents editing unsupported groups', async () => {
    getById.mockResolvedValueOnce({ ...group, platform: 'gemini' })
    const wrapper = await open()
    expect(wrapper.find(field('apply-weekly-rate')).exists()).toBe(false)
    expect(wrapper.get('[role="alert"]').text()).toContain('OpenAI')
    wrapper.unmount()
  })
})
