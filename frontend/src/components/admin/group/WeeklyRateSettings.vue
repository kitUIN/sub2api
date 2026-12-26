<template>
  <section class="rounded-xl border border-gray-200 p-4 dark:border-dark-600">
    <label class="flex cursor-pointer items-center justify-between gap-2 text-sm font-medium text-gray-900 dark:text-gray-100">
      {{ t('admin.groups.weeklyRate.enable') }}
      <Toggle v-model="enabled" data-testid="weekly-rate-enabled" :aria-label="t('admin.groups.weeklyRate.enable')" />
    </label>
    <p class="input-hint">{{ t('admin.groups.weeklyRate.hint') }}</p>
    <button type="button" class="btn btn-secondary btn-sm mt-3" data-testid="open-weekly-editor" @click="open = true">
      <Icon name="chart" size="sm" />{{ t('admin.groups.weeklyRate.open') }}
    </button>
    <BaseDialog v-if="open" :show="true" :title="t('admin.groups.weeklyRate.open')" width="extra-wide"
      :z-index="60" @close="open = false">
      <WeeklyRateEditor ref="editor" embedded :initial="{ weekly_rate_mode: mode, weekly_rate_config: config, rate_multiplier: fallback }"
        :group="group" @apply="apply" />
      <template #footer>
        <button type="button" class="btn btn-secondary btn-sm" data-testid="cancel-weekly-rate" @click="open = false">
          {{ t('common.cancel') }}
        </button>
        <button type="button" class="btn btn-primary btn-sm" data-testid="apply-weekly-rate"
          :disabled="!editor?.valid" @click="editor?.apply()">
          {{ t('admin.groups.weeklyRate.apply') }}
        </button>
      </template>
    </BaseDialog>
    <div v-if="enabled" class="mt-3 space-y-3">
      <div v-if="quote?.status === 'active'" class="rounded-lg bg-teal-50 p-3 dark:bg-teal-900/20">
        <dl class="grid grid-cols-3 gap-2 text-xs text-gray-600 dark:text-gray-300">
          <div>
            <dt>{{ t('admin.groups.weeklyRate.current') }}</dt>
            <dd class="mt-1 text-base font-semibold tabular-nums text-teal-700 dark:text-teal-300">{{ quote.multiplier }}×</dd>
          </div>
          <div>
            <dt>{{ t('admin.groups.weeklyRate.remaining') }}</dt>
            <dd class="mt-1 text-base font-medium tabular-nums">{{ percent(quote.remaining_percent) }}</dd>
          </div>
          <div>
            <dt>{{ t('admin.groups.weeklyRate.planned') }}</dt>
            <dd class="mt-1 text-base font-medium tabular-nums">{{ percent(quote.planned_remaining_percent ?? 0) }}</dd>
          </div>
        </dl>
        <p v-if="resetTime" class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
          {{ t('admin.groups.weeklyRate.resets') }} · {{ resetTime }}
        </p>
      </div>
      <p v-else-if="quote" class="rounded-lg bg-amber-50 p-3 text-xs leading-5 text-amber-800 dark:bg-amber-900/20 dark:text-amber-300">
        {{ t('admin.groups.weeklyRate.standby') }} · {{ quote.multiplier }}×
        <br />
        {{ t('admin.groups.weeklyRate.' + quote.status) }}
      </p>
      <p v-else class="input-hint">{{ t('admin.groups.weeklyRate.pending') }}</p>
      <div>
        <label class="flex cursor-pointer items-center justify-between gap-2 text-sm text-gray-700 dark:text-gray-300">
          {{ t('admin.groups.weeklyRate.weekend') }}
          <Toggle v-model="weekend" data-testid="weekly-rate-weekend" :aria-label="t('admin.groups.weeklyRate.weekend')" />
        </label>
        <p class="input-hint">{{ t('admin.groups.weeklyRate.schedule') }}</p>
      </div>
      <p class="input-hint">{{ t('admin.groups.weeklyRate.policy', { min: config.min_multiplier, max: config.max_multiplier }) }}</p>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import type { AdminGroup, WeeklyRateConfig, WeeklyRateMode } from '@/types'
import Toggle from '@/components/common/Toggle.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Icon from '@/components/icons/Icon.vue'
import WeeklyRateEditor from './WeeklyRateEditor.vue'
import { sameWeeklyConfig, type WeeklySettings } from './weeklyRate'

const { t, locale } = useI18n()
const props = defineProps<{ group?: AdminGroup }>()
const mode = defineModel<WeeklyRateMode>({ required: true })
const config = defineModel<WeeklyRateConfig>('config', { required: true })
const fallback = defineModel<number>('fallback', { required: true })
const open = ref(false)
const editor = ref<InstanceType<typeof WeeklyRateEditor>>()
function apply(settings: WeeklySettings) {
  mode.value = settings.weekly_rate_mode
  config.value = settings.weekly_rate_config
  fallback.value = settings.rate_multiplier
  open.value = false
}
const enabled = computed({
  get: () => !!mode.value,
  set: (on: boolean) => { mode.value = on ? 'standard' : '' }
})
const weekend = computed({
  get: () => mode.value === 'weekend',
  set: (on: boolean) => { mode.value = on ? 'weekend' : 'standard' }
})
// Only show a quote while it matches the saved policy.
const quote = computed(() =>
  props.group?.weekly_rate_mode === mode.value && sameWeeklyConfig(config.value, props.group.weekly_rate_config) &&
  (props.group.weekly_rate?.status === 'active' || props.group.rate_multiplier === fallback.value)
    ? props.group.weekly_rate : undefined
)
const percent = (value?: number) => value == null ? '—' : `${value.toFixed(2)}%`
const resetTime = computed(() => {
  if (!quote.value?.reset_at) return ''
  return new Date(quote.value.reset_at).toLocaleString(locale?.value, {
    timeZone: 'Asia/Shanghai', month: '2-digit', day: '2-digit',
    hour: '2-digit', minute: '2-digit', hourCycle: 'h23'
  })
})
</script>
