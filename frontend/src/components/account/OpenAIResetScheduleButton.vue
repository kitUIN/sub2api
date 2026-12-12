<template>
  <button
    type="button"
    data-testid="schedule-reset"
    class="inline-flex max-w-full items-center gap-1 rounded px-1.5 py-0.5 text-[10px] font-medium tabular-nums transition-colors hover:bg-gray-100 disabled:cursor-not-allowed disabled:opacity-50 dark:hover:bg-dark-700"
    :class="statusClass"
    :disabled="disabled || busy || (!job && account.status !== 'active')"
    :title="[t(`${key}.title`), jobTime, timeZone, job?.error_code].filter(Boolean).join(' · ')"
    @click="open"
  >
    <Icon name="clock" size="xs" />
    {{ job ? statusLabel : t(`${key}.button`) }}
    <span v-if="job?.status === 'pending'">{{ jobTime.slice(5) }}</span>
  </button>

  <BaseDialog v-if="show" :show="show" :title="t(`${key}.title`)" width="narrow" @close="close">
    <div class="space-y-4 text-sm text-gray-600 dark:text-gray-300">
      <div class="break-words font-medium text-gray-900 dark:text-white">{{ account.name }}</div>
      <div v-if="job" class="rounded-lg bg-gray-50 p-3 dark:bg-dark-800">
        <div class="flex flex-wrap justify-between gap-1">
          <span :class="statusClass">{{ statusLabel }}</span>
          <span class="tabular-nums">{{ jobTime }}</span>
        </div>
        <p v-if="job.status === 'unknown'" class="mt-1">{{ t(`${key}.verify`) }}</p>
        <p v-if="job.error_code" class="mt-1 break-all text-xs">{{ job.error_code }}</p>
      </div>
      <template v-if="job?.status !== 'running' && account.status === 'active'">
        <label class="block">
          <span class="mb-1 block font-medium">{{ t(`${key}.when`, { zone: timeZone }) }}</span>
          <input v-model="input" type="datetime-local" step="1" :min="minimum" class="input w-full" :disabled="busy" />
        </label>
        <p>{{ t(`${key}.hint`) }}</p>
        <p v-if="account.extra?.auto_reset_credit_enabled" class="text-amber-600 dark:text-amber-400">
          {{ t(`${key}.autoWarning`) }}
        </p>
        <p v-if="allExpire" class="text-amber-600 dark:text-amber-400">{{ t(`${key}.expiryWarning`) }}</p>
      </template>
      <p v-else-if="account.status !== 'active'">{{ t(`${key}.inactive`) }}</p>
      <p v-if="error" role="alert" class="text-red-600 dark:text-red-400">{{ error }}</p>
    </div>
    <template #footer>
      <div class="flex flex-wrap justify-end gap-2">
        <button v-if="editingID" type="button" class="btn btn-danger mr-auto" :disabled="busy" data-testid="cancel-schedule" @click="submit(true)">
          {{ t(`${key}.cancel`) }}
        </button>
        <button type="button" class="btn btn-secondary" :disabled="busy" @click="close">{{ t('common.close') }}</button>
        <button
          v-if="job?.status !== 'running' && account.status === 'active'"
          type="button" class="btn btn-primary" :disabled="busy || !input" data-testid="save-schedule" @click="submit(false)"
        >
          {{ editingID ? t(`${key}.edit`) : t(`${key}.save`) }}
        </button>
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { Account, OpenAIResetSchedule } from '@/types'
import { cancelOpenAIQuotaReset, scheduleOpenAIQuotaReset } from '@/api/admin/accounts'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Icon from '@/components/icons/Icon.vue'
import { extractApiErrorMessage } from '@/utils/apiError'
import { formatDateTimeLocalInput, getBrowserTimeZone, parseDateTimeLocalInput } from '@/utils/format'

const props = defineProps<{ account: Account; disabled: boolean; expirations: string[] }>()
const emit = defineEmits<{ updated: [job: OpenAIResetSchedule | null] }>()
const { t } = useI18n()
const key = 'admin.accounts.openaiQuotaReset.schedule'
const timeZone = computed(() => getBrowserTimeZone())
const show = ref(false)
const busy = ref(false)
const error = ref('')
const input = ref('')
const minimum = ref('')
const editingID = ref<string>()
const job = computed(() => props.account.openai_reset_schedule)
const statusLabel = computed(() => job.value?.status === 'success' && job.value.error_code
  ? t(`${key}.warning`)
  : t(`${key}.status.${job.value?.status}`))
const statusClass = computed(() => {
  if (!job.value || job.value.status === 'pending' || job.value.status === 'running') return 'text-indigo-600 dark:text-indigo-400'
  if (job.value.status === 'success' && !job.value.error_code) return 'text-emerald-600 dark:text-emerald-400'
  return 'text-amber-600 dark:text-amber-400'
})
const localInput = (date: Date) => `${formatDateTimeLocalInput(date.getTime() / 1000)}:${String(date.getSeconds()).padStart(2, '0')}`
const jobTime = computed(() => job.value ? localInput(new Date(job.value.scheduled_at)).replace('T', ' ') : '')
const selected = computed(() => {
  // Browsers may omit zero seconds or append a zero fractional part. Reject
  // nonexistent local times (e.g. DST gaps) rather than silently shifting them.
  const raw = input.value.replace(/\.0+$/, '')
  const at = parseDateTimeLocalInput(raw)
  if (!at) return null
  const normalized = raw.length === 16 ? `${raw}:00` : raw
  return localInput(new Date(at * 1000)) === normalized ? at : null
})
const allExpire = computed(() => {
  const at = selected.value
  return at !== null && props.expirations.length > 0 && props.expirations.every(expiry => Date.parse(expiry) <= at * 1000)
})

function open() {
  error.value = ''
  minimum.value = localInput(new Date(Date.now() + 1000))
  editingID.value = job.value?.status === 'pending' ? job.value.id : undefined
  input.value = editingID.value ? jobTime.value.replace(' ', 'T') : ''
  show.value = true
}

function close() {
  if (!busy.value) show.value = false
}

// Never apply a draft to a different revision if a list refresh races the dialog.
watch([() => job.value?.id, () => job.value?.status], close)

async function submit(cancel: boolean) {
  if (busy.value) return
  const id = props.account.id
  const at = selected.value
  if (!cancel && (!at || at * 1000 <= Date.now())) {
    error.value = t(`${key}.invalid`)
    return
  }
  busy.value = true
  error.value = ''
  try {
    if (cancel && editingID.value) {
      await cancelOpenAIQuotaReset(id, editingID.value)
      emit('updated', null)
    } else if (!cancel && at) {
      const saved = await scheduleOpenAIQuotaReset(id, new Date(at * 1000).toISOString(), editingID.value)
      emit('updated', saved)
    }
    show.value = false
  } catch (e) {
    error.value = extractApiErrorMessage(e, t('common.error'), {
      OPENAI_RESET_SCHEDULE_CHANGED: t(`${key}.changed`),
      OPENAI_RESET_SCHEDULE_TIME_INVALID: t(`${key}.invalid`),
      OPENAI_RESET_SCHEDULE_INELIGIBLE: t(`${key}.inactive`)
    })
  } finally {
    busy.value = false
  }
}
</script>
