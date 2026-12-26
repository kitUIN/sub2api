<template>
  <div>
    <label>
      <span class="input-label">{{ t(dynamic ? 'admin.groups.weeklyRate.fallback' : 'admin.groups.form.rateMultiplier') }}</span>
      <input
        v-model.number="rate"
        type="number"
        step="0.0001"
        min="0.001"
        required
        :disabled="dynamic"
        class="input disabled:text-gray-400"
        data-tour="group-form-multiplier"
      />
    </label>
    <p v-if="dynamic" class="input-hint">{{ t('admin.groups.weeklyRate.fixedLocked') }}</p>
    <p v-else-if="showHint" class="input-hint">{{ t('admin.groups.rateMultiplierHint') }}</p>
  </div>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'

defineProps<{ dynamic: boolean; showHint?: boolean }>()
const rate = defineModel<number>({ required: true })
const { t } = useI18n()
</script>
