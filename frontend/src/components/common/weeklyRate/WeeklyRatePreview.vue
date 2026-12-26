<template>
  <div v-if="userView" class="col-span-full flex flex-wrap items-center justify-between gap-2 text-xs">
    <span class="min-w-0 flex-1 leading-5 text-gray-600 dark:text-gray-300">
      {{ showCharts ? t('common.weeklyRate.pricing') : t('common.weeklyRate.scenario', {
        source: sourceLabel, reset: beijingTime(reset).slice(0, 16).replace('T', ' ')
      }) }}
    </span>
    <button type="button" class="btn btn-secondary btn-sm shrink-0" data-testid="weekly-example-toggle"
      :aria-expanded="showCharts" @click="showCharts = !showCharts">
      <Icon name="chart" size="sm" />
      {{ t(showCharts ? 'common.weeklyRate.hideCharts' : 'common.weeklyRate.charts') }}
    </button>
  </div>
  <section v-if="showCharts" class="card min-w-0 space-y-4 p-4 text-sm tabular-nums sm:p-5">
    <slot />
    <header class="flex flex-wrap items-center justify-between gap-2">
      <div class="flex items-center gap-2">
        <h2 class="font-semibold">{{ t(k + 'preview') }}</h2>
        <span class="rounded-md px-2 py-1 text-xs" data-testid="scenario-source"
          :class="usingSnapshot ? 'bg-teal-50 text-teal-700 dark:bg-teal-900/30 dark:text-teal-300' : 'bg-gray-100 text-gray-600 dark:bg-dark-700 dark:text-gray-300'">
          {{ sourceLabel }}
        </span>
      </div>
      <button type="button" class="text-xs font-medium text-primary-600 hover:underline disabled:cursor-default disabled:opacity-50 disabled:no-underline dark:text-primary-400"
        data-testid="restore-scenario" :disabled="!manual && basePrice === 8" @click="restore">
        {{ t(k + (source.account ? 'restoreAccount' : 'restoreExample')) }}
      </button>
    </header>
    <p v-if="usingSnapshot" class="text-xs text-gray-500 dark:text-gray-400" data-testid="scenario-as-of">
      {{ t(k + 'asOf', { time: readTime }) }}
    </p>
    <div class="flex flex-wrap items-end gap-3">
      <label class="min-w-0 flex-[2_1_13rem]">
        <span class="mb-1 block text-xs">{{ t(usingSnapshot ? k + 'resets' : 'common.weeklyRate.exampleReset') }}</span>
        <input type="datetime-local" step="1" :value="beijingTime(reset)" class="input min-w-0 px-2 py-1.5"
          data-testid="scenario-reset" @change="changeReset" />
      </label>
      <label class="min-w-0 flex-[1_1_9rem]">
        <span class="mb-1 block text-xs">{{ t(k + 'listPrice') }}</span>
        <input type="number" min="0.000001" step="any" :value="basePrice" class="input px-2 py-1.5"
          data-testid="scenario-price" @change="changePrice" />
      </label>
    </div>
    <div class="grid grid-cols-2 gap-x-3 gap-y-2 rounded-xl bg-gray-50 p-3 dark:bg-dark-900 sm:grid-cols-4">
      <div v-for="item in metrics" :key="item.key">
        <div class="text-xs text-gray-500 dark:text-gray-400">{{ t(k + (item.key === 'estimate' && rate == null && displayRate != null ? 'fallback' : item.key)) }}</div>
        <div class="mt-0.5 break-all text-lg font-semibold tracking-tight" :class="item.color"
          :data-testid="'metric-' + item.key">{{ item.value }}</div>
      </div>
    </div>

    <div>
      <div class="flex flex-wrap items-center justify-between gap-x-2 gap-y-1">
        <h3 class="font-semibold">{{ t(k + 'quotaChart') }}</h3>
        <span class="text-xs text-gray-500 dark:text-gray-400">{{ selectedTime }}</span>
      </div>
      <div class="mt-2 flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-gray-600 dark:text-gray-300">
        <span><i class="inline-block w-4 align-middle border-t-2 border-teal-600"></i> {{ t(k + 'plan') }}</span>
        <span v-if="config.early_finish_hours"><i class="inline-block w-4 align-middle border-t-2 border-dashed border-teal-600"></i> {{ t(k + 'earlyLine') }}</span>
        <span><i class="mr-0.5 inline-block h-2 w-2 rotate-45 bg-amber-500"></i> {{ t(k + 'remaining') }}</span>
        <span><i class="inline-block h-2.5 w-2.5 rounded-sm bg-blue-500/25"></i> {{ t(k + 'night') }}</span>
        <span><i class="inline-block h-2.5 w-2.5 rounded-sm bg-amber-500/25"></i> {{ t(k + 'weekendDays') }}</span>
      </div>
      <WeeklyRateChart
        class="mt-1" :label="t(k + 'quotaChart')" color="#0d9488" :line="schedule.line"
        :secondary="config.early_finish_hours ? schedule.early : undefined"
        :bands="schedule.bands" :ticks="schedule.ticks" :format-y="percentTick"
        :cursor="1 - hours / week" :marker="point.planned" :actual="1 - used / 100"
        @select="hours = Math.max(1, Math.round((1 - $event) * week * 60)) / 60"
      />
      <div class="mt-1 flex items-center gap-2 text-xs font-medium">
        <span>{{ t(k + 'hoursLeft') }}</span>
        <input v-model.number="minutes" type="range" :aria-label="t(k + 'hoursLeft')" min="1" :max="week * 60"
          step="1" class="min-w-0 flex-1 cursor-pointer accent-teal-600" data-testid="scenario-minutes" />
        <label><input type="number" class="input w-12 px-1 py-1 text-center text-xs" min="0" :max="week"
          :value="Math.floor(minutes / 60)" :aria-label="t(k + 'hoursLeft') + ' (h)'"
          @change="changeDuration($event, true)" /> h</label>
        <label><input type="number" class="input w-10 px-1 py-1 text-center text-xs" min="0" max="59"
          :value="minutes % 60" :aria-label="t(k + 'hoursLeft') + ' (min)'"
          @change="changeDuration($event, false)" /> m</label>
      </div>
    </div>

    <div class="border-t border-gray-100 pt-4 dark:border-dark-700">
      <div class="flex flex-wrap items-center justify-between gap-2">
        <h3 class="font-semibold">{{ t(k + 'priceChart') }}</h3>
        <div class="flex rounded-lg bg-gray-100 p-0.5 text-xs dark:bg-dark-900">
          <button v-for="unit in ['rate', 'usd']" :key="unit" type="button"
            class="rounded-md px-3 py-1 font-medium" :aria-pressed="display === unit"
            :class="{ 'bg-white shadow-sm dark:bg-dark-700': display === unit }"
            :data-testid="'axis-' + unit" @click="display = unit">{{ t(k + unit) }}</button>
        </div>
      </div>
      <p class="mt-2 text-xs font-medium text-violet-600 dark:text-violet-400">
        <i class="inline-block w-4 align-middle border-t-2 border-current"></i>
        {{ t(k + (display === 'rate' ? 'estimate' : 'usd')) }} {{ rate == null ? '—' : formatRate(rate) }}
      </p>
      <WeeklyRateChart
        class="mt-1" :label="t(k + 'priceChart')" color="#8b5cf6" :line="priceLine"
        baseline :ticks="priceTicks" :format-y="priceTick"
        :bands="[{ from: 1 - point.planned, to: 1 - point.early, color: '#0d9488' }]"
        :cursor="used / 100" :marker="rate == null ? null : rate / 2"
        @select="used = Math.round($event * 10000) / 100"
      />
      <div class="mt-1 flex items-center gap-2 text-xs font-medium">
        <span>{{ t(k + 'used') }}</span>
        <input v-model.number="used" type="range" :aria-label="t(k + 'used')" min="0" max="100" step="0.01"
          class="min-w-0 flex-1 cursor-pointer accent-violet-600" data-testid="scenario-used" />
        <label><input type="number" class="input w-20 px-1 py-1 text-center text-xs" :aria-label="t(k + 'used') + ' (%)'"
          min="0" max="100" step="any" :value="number(used)" data-testid="scenario-percent" @change="changeUsed" /> %</label>
      </div>
      <div class="mt-3 flex flex-wrap justify-between gap-2 text-xs">
        <span>{{ t(k + 'corridor') }} {{ percentTick(point.early) }} – {{ percentTick(point.planned) }}</span>
        <button type="button" class="font-medium text-primary-600 hover:underline disabled:cursor-default disabled:opacity-50 disabled:no-underline dark:text-primary-400"
          :disabled="point.planned === 0 || used === (1 - point.planned) * 100" data-testid="on-plan" @click="used = (1 - point.planned) * 100">
          {{ t(k + 'onPlan') }}
        </button>
      </div>
    </div>
    <p v-if="rate == null" class="text-xs text-amber-700 dark:text-amber-400">
      <template v-if="userView && !usingSnapshot">
        {{ t('common.weeklyRate.empty') }} <b v-if="fallback != null">{{ fallback }}×</b>
      </template>
      <template v-else>{{ t(k + 'exhausted') }} <span v-if="fallback != null">{{ t(k + 'standby') }} · {{ fallback }}×</span></template>
    </p>
    <p class="text-xs leading-5 text-gray-500 dark:text-gray-400">{{ t(k + 'previewHint') }}</p>
  </section>
  <slot name="parameters" :show-charts="showCharts" />
  <WeeklyRateRules class="col-span-full" :embedded="embedded" :config="config" :weekend="weekend"
    :point="point" :hours="hours" :used="used" :fallback="fallback" :user-view="userView" :using-snapshot="usingSnapshot"
    :price-formula="rate == null ? '' : `${usd(basePrice)} × ${rate} ≈ ${usd(rate * basePrice)}`" />
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useIntervalFn } from '@vueuse/core'
import { useI18n } from 'vue-i18n'
import type { WeeklyRateConfig, WeeklyRateQuote, WeeklyRateSnapshot } from '@/types'
import { beijingTime, hour, parseBeijing, previewScenario, week, weeklyPlan } from './weeklyRate'
import Icon from '@/components/icons/Icon.vue'
import WeeklyRateChart from './WeeklyRateChart.vue'
import WeeklyRateRules from './WeeklyRateRules.vue'

const props = defineProps<{
  config: WeeklyRateConfig
  weekend: boolean
  fallback?: number
  userView?: boolean
  snapshot?: WeeklyRateQuote | WeeklyRateSnapshot
  embedded?: boolean
}>()
const { t } = useI18n()
const k = 'admin.groups.weeklyRate.'
const showCharts = ref(true)
const now = ref(Date.now())
const source = computed(() => previewScenario(props.snapshot, now.value))
// A manual trial freezes its own time and usage. Ticks and incoming readings
// only update the live view, never a scenario the user is exploring.
type Scenario = Pick<ReturnType<typeof previewScenario>, 'reset' | 'hours' | 'used'>
const manual = ref<Scenario>()
const scenario = computed(() => manual.value ?? source.value)
function trialField(field: keyof Scenario) {
  return computed({
    get: () => scenario.value[field],
    set: (value: number) => { manual.value = { ...scenario.value, [field]: value } }
  })
}
const reset = trialField('reset')
const hours = trialField('hours')
const used = trialField('used')
useIntervalFn(() => {
  if (source.value.account) now.value = Date.now()
}, 1000)
watch(() => props.snapshot, () => { now.value = Date.now() })
const basePrice = ref(8)
const display = ref('rate')
const minutes = computed({
  get: () => Math.max(1, Math.round(hours.value * 60)),
  set: (n: number) => { hours.value = Math.min(week * 60, Math.max(1, n)) / 60 }
})
const usingSnapshot = computed(() => !manual.value && source.value.account)
const sourceLabel = computed(() => t(k + (usingSnapshot.value ? 'fromAccount' : 'demo')))
const readTime = computed(() => source.value.quotedAt == null ? '' : beijingTime(source.value.quotedAt).replace('T', ' '))
const selectedTime = computed(() => beijingTime(reset.value - hours.value * hour).slice(5, 16).replace('T', ' ') + ' UTC+8')
const plan = computed(() => weeklyPlan(reset.value, props.weekend, props.config))
const point = computed(() => plan.value.at(hours.value))
const rate = computed(() => point.value.rate(used.value))
const number = (n: number, places = 4) => String(Number(n.toFixed(places)))
const percentTick = (n: number) => number(100 * n, 2) + '%'
const usd = (n: number) => '$' + ((n > 0 && n < 0.000001) || n >= 1e7 ? n.toExponential(2) : number(n, 6))
const formatRate = (n: number) => display.value === 'rate' ? number(n) + '×' : usd(n * basePrice.value)
const priceTick = (n: number) => display.value === 'usd' && n > 0
  ? '$' + Number((n * 2 * basePrice.value).toPrecision(4)).toString() : formatRate(n * 2)
const displayRate = computed(() => rate.value ?? (usingSnapshot.value ? props.fallback : undefined))
const metrics = computed(() => [
  { key: 'planned', value: percentTick(point.value.planned), color: 'text-teal-600 dark:text-teal-400' },
  { key: 'remaining', value: percentTick(1 - used.value / 100), color: 'text-amber-600 dark:text-amber-400' },
  { key: 'estimate', value: displayRate.value == null ? '—' : displayRate.value + '×', color: 'text-violet-600 dark:text-violet-400' },
  { key: 'price', value: displayRate.value == null ? '—' : usd(displayRate.value * basePrice.value), color: '' }
])

function restore() {
  now.value = Date.now()
  manual.value = undefined
  basePrice.value = 8
}
function changeDuration(event: Event, isHours: boolean) {
  const input = event.target as HTMLInputElement
  const n = input.valueAsNumber
  if (input.validity.valid && Number.isFinite(n)) {
    minutes.value = isHours ? n * 60 + minutes.value % 60 : Math.floor(minutes.value / 60) * 60 + n
  }
  input.value = String(isHours ? Math.floor(minutes.value / 60) : minutes.value % 60)
}
function changeUsed(event: Event) {
  const input = event.target as HTMLInputElement
  if (input.validity.valid && Number.isFinite(input.valueAsNumber)) used.value = input.valueAsNumber
  input.value = number(used.value)
}
function changeReset(event: Event) {
  const input = event.target as HTMLInputElement
  const time = parseBeijing(input.value)
  if (Number.isFinite(time) && /^\d{4}-/.test(input.value)) reset.value = time
  input.value = beijingTime(reset.value)
}
function changePrice(event: Event) {
  const input = event.target as HTMLInputElement
  if (input.validity.valid && Number.isFinite(input.valueAsNumber * 2)) basePrice.value = input.valueAsNumber
  input.value = String(basePrice.value)
}

const schedule = computed(() => {
  const { segments, at } = plan.value
  const steps = [...new Set([0, ...segments.map(s => s.end), week - props.config.early_finish_hours])].sort((a, b) => a - b)
  const rows = steps.map(h => ({ x: h / week, ...at(week - h) }))
  return {
    line: rows.map(p => ({ x: p.x, y: p.planned })),
    early: rows.map(p => ({ x: p.x, y: p.early })),
    bands: segments.filter(s => s.kind !== 'day').map(s => ({
      from: s.start / week, to: s.end / week, color: s.kind === 'night' ? '#3b82f6' : '#f59e0b'
    })),
    ticks: Array.from({ length: 8 }, (_, i) => ({
      at: i / 7, label: beijingTime(reset.value - (7 - i) * 24 * hour).slice(5, 10).replace('-', '/')
    }))
  }
})

const priceTicks = Array.from({ length: 6 }, (_, i) => ({ at: i / 5, label: i * 20 + '%' }))
const priceLine = computed(() => {
  const { planned, early, cappedFrom, rate } = point.value
  const samples = new Set(Array.from({ length: 400 }, (_, i) => i / 4))
  if (cappedFrom != null && cappedFrom < 1) samples.add(cappedFrom * 100)
  for (const v of [(1 - planned) * 100, (1 - early) * 100, 99.9, 99.99, 99.999, 99.99999]) {
    if (v < 100) samples.add(v)
  }
  return [...samples].sort((a, b) => a - b).map(v => ({ x: v / 100, y: (rate(v) ?? 0) / 2 }))
})
</script>
