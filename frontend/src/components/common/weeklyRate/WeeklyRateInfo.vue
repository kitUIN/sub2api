<template>
  <template v-if="general || policy">
    <button ref="trigger" type="button" data-testid="weekly-rate-info" aria-haspopup="dialog"
      :aria-label="title" :title="title" :aria-expanded="open"
      class="inline-flex shrink-0 items-center justify-center gap-1 whitespace-nowrap rounded-md text-xs font-medium text-teal-700 hover:bg-teal-100 focus-visible:ring-2 focus-visible:ring-teal-500 dark:text-teal-300 dark:hover:bg-teal-900/50"
      :class="general ? 'px-2 py-2' : 'bg-teal-50 px-1.5 py-1 dark:bg-teal-900/25'"
      @click.stop="open = true">
      <Icon name="infoCircle" size="sm" aria-hidden="true" />
      {{ t(k + (general ? 'title' : 'badge')) }}
    </button>
    <BaseDialog v-if="open" :show="true" :title="title" width="extra-wide" :z-index="70"
      close-on-click-outside @close="close">
      <div class="space-y-4 whitespace-normal text-left text-sm font-normal leading-6 text-gray-900 dark:text-gray-100"
        style="container-type: inline-size" data-testid="weekly-rate-explanation">
        <p v-if="general" class="text-xs text-gray-500 dark:text-gray-400">{{ t(k + 'general') }}</p>
        <p>{{ t(k + 'intro') }}</p>
        <dl class="grid grid-cols-3 gap-x-2 rounded-xl bg-teal-50 p-3 text-center tabular-nums dark:bg-teal-900/20">
          <div v-for="item in stats" :key="item.label">
            <dt class="text-xs text-teal-800 dark:text-teal-300">{{ t(k + item.label) }}</dt>
            <dd class="mt-1 font-semibold tracking-tight sm:text-lg">{{ item.value }}</dd>
          </div>
        </dl>
        <div class="weekly-info-grid grid min-w-0 items-start gap-4">
          <WeeklyRatePreview public-example :config="config" :weekend="weekend" :fallback="policy?.fallback_multiplier">
            <template #parameters="{ showCharts }">
              <WeeklyRateParameters :class="{ 'col-span-full': !showCharts }" :config="config" :weekend="weekend"
                :general="general" :fallback="policy?.fallback_multiplier" />
            </template>
          </WeeklyRatePreview>
        </div>
      </div>
    </BaseDialog>
  </template>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import type { WeeklyRatePolicy } from '@/types'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Icon from '@/components/icons/Icon.vue'
import WeeklyRatePreview from './WeeklyRatePreview.vue'
import WeeklyRateParameters from './WeeklyRateParameters.vue'
import { dailyAllocation, weeklyConfig } from './weeklyRate'

const props = defineProps<{ general?: boolean; policy?: WeeklyRatePolicy; name?: string }>()
const { t } = useI18n()
const k = 'common.weeklyRate.'
const open = ref(false)
const trigger = ref<HTMLButtonElement>()
function close() {
  open.value = false
  trigger.value?.focus()
}
const title = computed(() => props.name ? t(k + 'groupTitle', { name: props.name }) : t(k + 'title'))
const config = computed(() => props.policy?.config ?? weeklyConfig())
const weekend = computed(() => props.policy?.weekend ?? true)
const stats = computed(() => {
  const daily = dailyAllocation(weekend.value, config.value)
  return [
    { label: 'range', value: `${config.value.min_multiplier}–${config.value.max_multiplier}×` },
    { label: 'weekday', value: daily.weekday.toFixed(2) + '%' },
    { label: 'weekend', value: daily.weekend.toFixed(2) + '%' }
  ]
})
</script>

<style scoped>
@container (min-width: 820px) {
  .weekly-info-grid {
    grid-template-columns: minmax(0, 1fr) minmax(300px, 32%);
  }
}
</style>
