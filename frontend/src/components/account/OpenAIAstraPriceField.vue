<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import Toggle from '@/components/common/Toggle.vue'

defineProps<{ bulk?: boolean }>()
const { t } = useI18n()
const enabled = defineModel<boolean>({ required: true })
const apply = defineModel<boolean>('apply', { default: false })
</script>

<template>
  <div class="border-t border-gray-200 pt-4 dark:border-dark-600">
    <div class="flex items-center justify-between gap-4" :class="{ 'flex-wrap': bulk }">
      <div class="flex-1">
        <label
          class="input-label mb-0"
          :for="bulk ? 'bulk-edit-openai-astra-price-enabled' : 'openai-astra-price'"
        >
          {{ t('admin.accounts.openai.astraThirdPrice') }}
        </label>
        <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
          {{ t('admin.accounts.openai.astraThirdPriceDesc') }}
        </p>
      </div>
      <input
        v-if="bulk"
        id="bulk-edit-openai-astra-price-enabled"
        v-model="apply"
        type="checkbox"
        aria-controls="openai-astra-price"
        class="rounded border-gray-300 text-primary-600 focus:ring-primary-500"
      />
      <div class="flex items-center gap-3" :class="{ 'w-full': bulk }">
        <Toggle
          id="openai-astra-price"
          v-model="enabled"
          data-testid="openai-astra-price-toggle"
          :aria-label="t('admin.accounts.openai.astraThirdPrice')"
          :disabled="bulk && !apply"
          class="disabled:cursor-not-allowed disabled:opacity-50"
        />
        <span v-if="bulk" class="text-xs text-gray-500 dark:text-gray-400">
          {{ t('admin.accounts.openai.astraThirdPriceBulkHint') }}
        </span>
      </div>
    </div>
  </div>
</template>
