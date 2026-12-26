<template>
  <details class="card group min-w-0 tabular-nums" :open="!embedded" data-testid="weekly-rate-rules">
    <summary class="flex cursor-pointer list-none items-center gap-3 rounded-2xl p-4 sm:px-5">
      <span class="flex flex-1 flex-wrap items-center justify-between gap-x-3 gap-y-1">
        <strong class="font-semibold">{{ t(k + 'title') }}</strong>
        <span class="text-xs text-gray-500 dark:text-gray-400">
          {{ t(k + 'scenario', { hours: fmt(hours), used: fmt(used) }) }}
        </span>
      </span>
      <Icon name="chevronDown" size="sm" class="shrink-0 transition-transform group-open:rotate-180" />
    </summary>
    <div class="border-t border-gray-100 p-4 dark:border-dark-700 sm:p-5">
      <div class="rules-grid grid gap-5">
        <section>
          <h3>01 · {{ t(k + 'plan') }}</h3>
          <p>{{ t(k + 'weights', { w: weekend ? config.weekend_percent / 100 : 1, n: config.night_percent / 100 }) }}</p>
          <code>D = 1 / (5 + 2w)&emsp; q = D / (16 + 8n)<br />P = {{ t(k + 'sum') }}</code>
          <p>{{ t(k + 'hourly') }}</p>
          <b class="text-teal-700 dark:text-teal-400">{{ t(k + 'remaining', { p: pct(point.planned) }) }}</b>
        </section>
        <section>
          <h3>02 · {{ t(k + 'band') }}</h3>
          <p>{{ t(k + 'allowance', { a: config.early_finish_hours, tail: pct(point.tail) }) }}</p>
          <code>A = 1 − U&emsp; E = max(0, (P − T) / (1 − T))<br />E ≤ A ≤ P&emsp; ⇒&emsp; 1×</code>
          <p>{{ t(k + 'bandHint') }}</p>
          <b class="text-teal-700 dark:text-teal-400" data-testid="rule-band">{{ band }}</b>
        </section>
        <section>
          <h3>03 · {{ t(k + 'adjust') }}</h3>
          <p>{{ t(k + 'limits', { s: config.sensitivity, lo: config.min_multiplier, hi: config.max_multiplier }) }}</p>
          <code>R = clamp(A, E, P)&emsp; B = min({{ config.buffer_percent }}%, P)<br />
            m = clamp(((R + B) / (A + B))<sup>s</sup>, L, H)</code>
          <p>{{ t(k + 'direction') }}</p>
          <b v-if="calculation" data-testid="rule-adjustment">
            R ≈ {{ pct(calculation.reference) }} · B ≈ {{ pct(point.buffer) }} · m ≈ {{ fmt(calculation.limited) }}×
          </b>
        </section>
        <section>
          <h3>04 · {{ t(k + 'ceiling') }}</h3>
          <p>{{ t(k + 'taper', { f: config.fade_hours, a: config.early_finish_hours }) }}</p>
          <code>
            <template v-if="config.fade_hours > config.early_finish_hours">k = clamp((h − a) / (f − a), 0, 1)</template>
            <template v-else>{{ t(k + 'step') }}</template>
            <br />M = min(m, 1) + k × max(0, m − 1)
          </code>
          <p>{{ t(k + 'capHint', { k: pct(point.share) }) }}</p>
          <b class="text-violet-600 dark:text-violet-400" data-testid="rule-cap">{{ plateau }}</b>
        </section>
      </div>
      <div class="mt-5 flex flex-wrap items-center justify-between gap-2 rounded-xl bg-gray-50 px-3 py-2.5 dark:bg-dark-900">
        <span class="text-xs text-gray-600 dark:text-gray-300">{{ t(k + 'price') }}</span>
        <strong v-if="calculation" class="break-all font-semibold" data-testid="rule-price">
          {{ priceFormula }}
        </strong>
        <strong v-else-if="userView && !usingSnapshot" class="font-semibold">
          {{ t('common.weeklyRate.empty') }} <span v-if="fallback != null">{{ fallback }}×</span>
        </strong>
        <strong v-else class="font-semibold">{{ fallback == null ? t('admin.groups.weeklyRate.exhausted') : t(k + 'empty', { rate: fallback }) }}</strong>
      </div>
      <p class="mt-2 text-xs leading-5 text-gray-500 dark:text-gray-400">
        {{ userView ? t('common.weeklyRate.fallback') : t(k + 'fallback', { rate: fallback }) }}
      </p>
    </div>
  </details>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import Icon from '@/components/icons/Icon.vue'
import type { WeeklyRateConfig } from '@/types'
import type { WeeklyPoint } from './weeklyRate'

const props = defineProps<{
  embedded?: boolean
  config: WeeklyRateConfig
  weekend: boolean
  hours: number
  used: number
  point: WeeklyPoint
  fallback?: number
  userView?: boolean
  usingSnapshot?: boolean
  priceFormula: string
}>()
const { t } = useI18n()
const k = 'admin.groups.weeklyRate.rules.'
const fmt = (n: number, digits = 4) => String(Number(n.toFixed(digits)))
const pct = (n: number) => fmt(n * 100, 3) + '%'
const calculation = computed(() => props.point.breakdown(props.used))
const band = computed(() => {
  const { planned, early } = props.point
  if (planned === 0) return t(k + 'depleted')
  if (planned === early) return t(k + 'single', { used: pct(1 - planned) })
  if (early === 0) return t(k + 'untilEmpty', { from: pct(1 - planned) })
  return t(k + 'interval', { from: pct(1 - planned), to: pct(1 - early) })
})
const plateau = computed(() => {
  const { ceiling, cappedFrom } = props.point
  if (ceiling === 1) return t(k + 'noPremium')
  if (cappedFrom == null) return t(k + 'belowCap', { ceiling })
  return t(k + 'capped', { ceiling, used: pct(cappedFrom) })
})
</script>

<style scoped>
@container (min-width: 820px) {
  .rules-grid {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}
section {
  @apply min-w-0 space-y-1.5 text-xs leading-5 text-gray-600 dark:text-gray-300;
}
h3 {
  @apply text-sm font-semibold text-gray-900 dark:text-gray-100;
}
code {
  @apply block rounded-lg bg-gray-50 px-3 py-2 text-gray-800 dark:bg-dark-900 dark:text-gray-200;
  overflow-wrap: anywhere;
}
b {
  @apply block font-medium;
}
</style>
