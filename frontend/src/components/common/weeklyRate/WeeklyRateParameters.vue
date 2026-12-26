<template>
  <section class="card min-w-0 space-y-4 p-4 text-sm tabular-nums sm:p-5"
    data-testid="weekly-rate-parameters" style="container-type: inline-size">
    <header class="flex flex-wrap items-center justify-between gap-2">
      <h2 class="font-semibold">{{ t(info + (general ? 'defaults' : 'parameters')) }}</h2>
      <span class="rounded-md bg-gray-100 px-2 py-1 text-xs text-gray-600 dark:bg-dark-700 dark:text-gray-300">
        {{ t(info + 'readOnly') }}
      </span>
    </header>
    <div class="parameter-sections grid gap-4">
      <section v-for="section in weeklySections" :key="section.title"
        class="min-w-0 border-t border-gray-100 pt-3 dark:border-dark-700">
        <h3 class="mb-2 font-medium">{{ t(k + section.title) }}</h3>
        <dl class="space-y-2 text-xs leading-5">
          <div v-if="section.title === 'allocation'">
            <dt>{{ t(k + 'weekend') }}</dt>
            <dd data-testid="policy-weekend" :class="weekend ? 'text-teal-700 dark:text-teal-400' : 'text-gray-500 dark:text-gray-400'">
              {{ t(weekend ? 'common.enabled' : 'common.disabled') }}
            </dd>
          </div>
          <div v-for="key in section.fields" :key="key">
            <dt>{{ t(labels[key] ?? k + key) }}</dt>
            <dd :data-testid="'policy-' + key">
              {{ config[key] }}{{ fieldRanges[key][2] }}
              <span v-if="key === 'weekend_percent' && !weekend" class="block font-normal text-gray-500 dark:text-gray-400">
                {{ t(info + 'unused') }}
              </span>
            </dd>
          </div>
          <div v-if="section.title === 'limits' && fallback != null">
            <dt>{{ t(k + 'fallback') }}</dt>
            <dd data-testid="policy-fallback">{{ fallback }}×</dd>
          </div>
        </dl>
        <p class="mt-3 text-xs leading-5 text-gray-500 dark:text-gray-400">
          <template v-if="section.title === 'allocation'">{{ t(info + 'schedule', { night: config.night_percent }) }}</template>
          <template v-else-if="section.title === 'timing'">{{ t(info + 'timing') }}</template>
          <template v-else>{{ t(k + 'limitsHint') }}</template>
        </p>
      </section>
    </div>
  </section>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import type { WeeklyRateConfig } from '@/types'
import { fieldRanges, weeklySections } from './weeklyRate'

defineProps<{
  config: WeeklyRateConfig
  weekend: boolean
  fallback?: number
  general?: boolean
}>()
const { t } = useI18n()
const k = 'admin.groups.weeklyRate.'
const info = 'common.weeklyRate.'
const labels: Partial<Record<keyof WeeklyRateConfig, string>> = {
  night_percent: info + 'nightShare',
  weekend_percent: info + 'weekendShare'
}
</script>

<style scoped>
@container (min-width: 710px) {
  .parameter-sections {
    grid-template-columns: repeat(3, minmax(0, 1fr));
  }
}
dl > div {
  @apply flex items-baseline justify-between gap-3;
}
dt {
  @apply text-gray-600 dark:text-gray-300;
}
dd {
  @apply min-w-0 text-right font-semibold;
  overflow-wrap: anywhere;
}
</style>
