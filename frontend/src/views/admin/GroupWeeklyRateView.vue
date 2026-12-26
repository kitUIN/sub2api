<template>
  <AppLayout>
    <div class="mx-auto max-w-7xl">
      <RouterLink :to="{ name: 'AdminGroups' }"
        class="mb-4 inline-flex items-center gap-1.5 text-sm font-medium text-primary-600 hover:underline dark:text-primary-400">
        <Icon name="arrowLeft" size="sm" />{{ t('admin.groups.title') }}
      </RouterLink>
      <p v-if="loading" class="text-sm text-gray-500">{{ t('common.loading') }}</p>
      <p v-else-if="error" role="alert" class="card p-5 text-sm text-red-500">{{ error }}</p>
      <WeeklyRateEditor v-else-if="group" :key="group.id" :group="group" :initial="{
        weekly_rate_mode: group.weekly_rate_mode ?? '',
        weekly_rate_config: weeklyConfig(group.weekly_rate_config),
        rate_multiplier: group.rate_multiplier
      }" :saving="saving" @apply="save" @dirty="dirty = $event"
        @cancel="router.push({ name: 'AdminGroups' })" />
    </div>
  </AppLayout>
</template>

<script setup lang="ts">
import { ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { onBeforeRouteLeave, onBeforeRouteUpdate, useRoute, useRouter } from 'vue-router'
import { adminAPI } from '@/api/admin'
import WeeklyRateEditor from '@/components/admin/group/WeeklyRateEditor.vue'
import { weeklyConfig, type WeeklySettings } from '@/components/common/weeklyRate/weeklyRate'
import Icon from '@/components/icons/Icon.vue'
import AppLayout from '@/components/layout/AppLayout.vue'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import type { AdminGroup } from '@/types'
import { extractApiErrorMessage } from '@/utils/apiError'

const route = useRoute()
const router = useRouter()
const app = useAppStore()
const auth = useAuthStore()
const { t } = useI18n()
const group = ref<AdminGroup>()
const loading = ref(false)
const saving = ref(false)
const dirty = ref(false)
const error = ref('')

function canLeave() {
  return !saving.value && (!dirty.value || window.confirm(t('admin.groups.weeklyRate.discard')))
}
onBeforeRouteLeave(canLeave)
onBeforeRouteUpdate((to, from) => to.params.id === from.params.id || canLeave())

watch(() => route.params.id, async (id, _, onCleanup) => {
  let current = true
  onCleanup(() => { current = false })
  group.value = undefined
  dirty.value = false
  error.value = ''
  loading.value = true
  try {
    if (!auth.isSimpleMode && Number.isSafeInteger(Number(id)) && Number(id) > 0) {
      const result = await adminAPI.groups.getById(Number(id))
      if (!current) return
      if (result.platform === 'openai') {
        group.value = result
        return
      }
    }
    error.value = t('admin.groups.weeklyRate.unsupported')
  } catch (err) {
    if (current) error.value = extractApiErrorMessage(err, t('admin.groups.failedToLoad'))
  } finally {
    if (current) loading.value = false
  }
}, { immediate: true })

async function save(settings: WeeklySettings) {
  if (!group.value || saving.value) return
  saving.value = true
  try {
    group.value = await adminAPI.groups.update(group.value.id, settings)
    dirty.value = false
    app.showSuccess(t('admin.groups.groupUpdated'))
  } catch (err) {
    app.showError(extractApiErrorMessage(err, t('admin.groups.failedToUpdate')))
  } finally {
    saving.value = false
  }
}
</script>
