<template>
  <div class="weekly-editor text-sm text-gray-900 dark:text-gray-100">
    <div class="mb-4 flex flex-wrap items-center justify-between gap-3">
      <div class="min-w-0">
        <h1 v-if="group?.name" class="break-words text-xl font-semibold">{{ group.name }}</h1>
        <p v-if="embedded" class="input-hint">{{ t(k + 'applyHint') }}</p>
        <p v-else class="input-hint">
          {{ t(k + 'current') }} · <b>{{ group?.weekly_rate?.multiplier ?? initial.rate_multiplier }}×</b>
          <span v-if="group?.weekly_rate?.status === 'active'" class="text-teal-600 dark:text-teal-400"> · {{ t(k + 'active') }}</span>
          <span v-else> · {{ t(k + 'standby') }}</span>
        </p>
      </div>
      <div v-if="!embedded" class="flex gap-2">
        <button type="button" class="btn btn-secondary btn-sm" :disabled="saving" @click="emit('cancel')">
          {{ t('common.cancel') }}
        </button>
        <button type="button" class="btn btn-primary btn-sm" :disabled="saving || !valid"
          data-testid="apply-weekly-rate" @click="apply">
          {{ saving ? t('common.saving') : t('common.save') }}
        </button>
      </div>
    </div>
    <div class="weekly-columns grid items-start gap-4">
      <fieldset :disabled="saving" class="card min-w-0 divide-y divide-gray-100 px-4 dark:divide-dark-700 sm:px-5">
        <div class="space-y-3 py-4">
          <label class="flex cursor-pointer items-center justify-between gap-2 font-semibold">
            {{ t(k + 'enable') }}
            <Toggle v-model="enabled" :disabled="!enabled && !validFallback" class="disabled:opacity-50"
              data-testid="editor-enabled" :aria-label="t(k + 'enable')" />
          </label>
          <p v-if="!enabled" class="text-xs leading-5 text-gray-500 dark:text-gray-400">{{ t(k + 'offHint') }}</p>
          <p v-else-if="group?.weekly_rate && group.weekly_rate.status !== 'active'"
            class="rounded-lg bg-amber-50 p-2 text-xs leading-5 text-amber-800 dark:bg-amber-900/20 dark:text-amber-300">
            {{ t(k + group.weekly_rate.status) }}
          </p>
          <p v-else class="text-xs leading-5 text-gray-500 dark:text-gray-400">{{ t(k + 'hint') }}</p>
          <label class="flex items-center justify-between gap-2 text-xs font-medium">
            {{ t(k + 'fallback') }}
            <span class="relative w-28">
              <input v-model.number="fallback" type="number" min="0.001" max="999999.9999" step="0.0001"
                :disabled="enabled" class="input py-1.5 pl-3 pr-8 tabular-nums disabled:text-gray-400" :class="{ 'input-error': !validFallback }" data-testid="fallback" />
              <span class="input-unit">×</span>
            </span>
          </label>
          <p v-if="!validFallback" class="input-error-text" role="alert">{{ t(k + 'invalidFallback') }}</p>
          <p v-else-if="enabled" class="input-hint">{{ t(k + 'fixedLocked') }}</p>
        </div>
        <div v-for="section in sections" :key="section.title" class="space-y-2.5 py-4">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <h2 class="font-semibold">{{ t(k + section.title) }}</h2>
            <button v-if="section.title === 'limits'" type="button" data-testid="defaults"
              class="text-xs font-medium text-primary-600 hover:underline dark:text-primary-400"
              @click="config = weeklyConfig()">{{ t(k + 'defaults') }}</button>
            <label v-if="section.title === 'allocation'" class="flex items-center gap-2 text-xs font-medium"
              :class="enabled ? 'cursor-pointer' : 'cursor-not-allowed text-gray-400'">
              {{ t(k + 'weekend') }}
              <Toggle v-model="weekend" :disabled="!enabled"
                class="disabled:cursor-not-allowed disabled:opacity-50" data-testid="editor-weekend" :aria-label="t(k + 'weekend')" />
            </label>
          </div>
          <div class="grid grid-cols-2 gap-x-3 gap-y-2.5">
            <label v-for="key in section.fields" :key="key" class="min-w-0 text-xs text-gray-600 dark:text-gray-300">
              {{ t(k + key) }}
              <span class="relative mt-1 block">
                <input v-model.number="config[key]" type="number" :min="fieldRanges[key][0]" :max="fieldRanges[key][1]"
                  :step="fieldRanges[key][2] === '×' ? '0.0001' : 'any'" :data-testid="key"
                  :disabled="key === 'weekend_percent' && (!enabled || !weekend) && validField(key, config[key])"
                  class="input py-1.5 pl-3 pr-7 tabular-nums" :class="{ 'input-error': !validField(key, config[key]) }"
                  :aria-invalid="!validField(key, config[key])" />
                <span class="input-unit">{{ fieldRanges[key][2] }}</span>
              </span>
              <span v-if="!validField(key, config[key])" class="input-error-text block" role="alert">
                {{ t(k + 'range') }} {{ fieldRanges[key][0] }} – {{ fieldRanges[key][1] }}
                {{ fieldRanges[key][2] === '×' ? t(k + 'precision') : '' }}
              </span>
            </label>
          </div>
          <p v-if="section.title === 'timing' && !validTiming" class="input-error-text" role="alert">
            {{ t(k + 'invalidTiming') }}
          </p>
          <p class="text-xs leading-5 text-gray-500 dark:text-gray-400">{{ t(k + section.title + 'Hint') }}</p>
          <p v-if="section.title === 'allocation' && validConfig" class="text-xs font-medium text-teal-700 dark:text-teal-400">
            {{ t(k + 'daily', { weekday: allocation.weekday.toFixed(2), weekend: allocation.weekend.toFixed(2) }) }}
          </p>
        </div>
      </fieldset>
      <WeeklyRatePreview :key="group?.weekly_rate?.quoted_at" :config="previewConfig" :weekend="weekend"
        :fallback="validFallback ? fallback : initial.rate_multiplier" :quote="group?.weekly_rate" :embedded="embedded">
        <p v-if="!valid" role="alert" class="text-xs text-red-500">{{ t(k + 'lastValid') }}</p>
      </WeeklyRatePreview>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { AdminGroup, WeeklyRateConfig } from '@/types'
import { dailyAllocation, fieldRanges, validField, validFixedRate, weeklyConfig, sameWeeklyConfig, type WeeklySettings } from '@/components/common/weeklyRate/weeklyRate'
import Toggle from '@/components/common/Toggle.vue'
import WeeklyRatePreview from '@/components/common/weeklyRate/WeeklyRatePreview.vue'

const props = withDefaults(defineProps<{
  initial: WeeklySettings
  group?: AdminGroup
  saving?: boolean
  embedded?: boolean
  preferWeekend?: boolean
}>(), { preferWeekend: true })
const emit = defineEmits<{ apply: [settings: WeeklySettings]; cancel: []; dirty: [value: boolean] }>()
const { t } = useI18n()
const k = 'admin.groups.weeklyRate.'
const sections = [
  { title: 'limits', fields: ['min_multiplier', 'max_multiplier', 'sensitivity', 'buffer_percent'] },
  { title: 'allocation', fields: ['night_percent', 'weekend_percent'] },
  { title: 'timing', fields: ['early_finish_hours', 'fade_hours'] }
] as const
const enabled = ref(!!props.initial.weekly_rate_mode)
const weekend = ref(props.initial.weekly_rate_mode ? props.initial.weekly_rate_mode === 'weekend' : props.preferWeekend)
const mode = computed(() => !enabled.value ? '' : weekend.value ? 'weekend' : 'standard')
const fallback = ref(props.initial.rate_multiplier)
const config = ref(weeklyConfig(props.initial.weekly_rate_config))
const previewConfig = ref(weeklyConfig(config.value))
const allocation = computed(() => dailyAllocation(weekend.value, config.value))
const validFallback = computed(() => validFixedRate(fallback.value))
const validTiming = computed(() => config.value.fade_hours >= config.value.early_finish_hours)
const validConfig = computed(() => validTiming.value &&
  (Object.keys(fieldRanges) as (keyof WeeklyRateConfig)[]).every(key => validField(key, config.value[key])))
const valid = computed(() => validConfig.value && validFallback.value)
watch(config, value => {
  if (validConfig.value) previewConfig.value = weeklyConfig(value)
}, { deep: true })

watch(() => mode.value !== props.initial.weekly_rate_mode || fallback.value !== props.initial.rate_multiplier ||
  !sameWeeklyConfig(config.value, props.initial.weekly_rate_config), dirty => emit('dirty', dirty))

function apply() {
  if (!valid.value || props.saving) return
  emit('apply', {
    weekly_rate_mode: mode.value,
    weekly_rate_config: weeklyConfig(config.value),
    rate_multiplier: fallback.value
  })
}
defineExpose({ valid, apply })
</script>

<style scoped>
.weekly-editor {
  container-type: inline-size;
}
@container (min-width: 820px) {
  .weekly-columns {
    grid-template-columns: minmax(310px, 34%) minmax(0, 1fr);
  }
}
.input-unit {
  @apply pointer-events-none absolute right-3 top-1/2 -translate-y-1/2 text-xs text-gray-400;
}
</style>
