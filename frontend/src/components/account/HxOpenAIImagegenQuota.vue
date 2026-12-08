<template>
  <!--
    hx patch: the ChatGPT daily image allowance (x-codex-active-limit:
    imagegen_premium), stored by the backend in extra.codex_imagegen_*.
    Kept in its own component so the patch rebases onto new releases easily.
  -->
  <div v-if="usedPercent !== null" class="space-y-0.5">
    <UsageProgressBar
      :label="text.label"
      :utilization="windowOver ? 0 : usedPercent"
      :resets-at="windowOver ? null : resetAt"
      :show-now-when-idle="true"
      color="amber"
    />
    <div class="text-[10px] text-gray-500 dark:text-gray-400">
      {{ text.resetAt }}
      <time v-if="resetAt" :datetime="resetAt">{{ formatDateTime(resetAt) }}</time>
      <span v-else>{{ text.unknown }}</span>
      <span v-if="windowOver">{{ text.windowOver }}</span>
    </div>
    <div class="text-[10px] text-gray-500 dark:text-gray-400">
      {{ text.observedAt }}
      <time v-if="updatedAt" :datetime="updatedAt">{{ formatDateTime(updatedAt) }}</time>
      <span v-else>{{ text.unknown }}</span>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onUnmounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import type { Account } from '@/types'
import { formatDateTime } from '@/utils/format'
import UsageProgressBar from './UsageProgressBar.vue'

const props = defineProps<{ account: Account }>()
const i18n = useI18n()
const lang = computed(() => String(i18n.locale?.value ?? 'zh').toLowerCase())

const extra = computed(() => (props.account.extra ?? {}) as Record<string, unknown>)

const usedPercent = computed<number | null>(() => {
  const raw = extra.value.codex_imagegen_used_percent
  const value = typeof raw === 'number' ? raw : typeof raw === 'string' ? Number(raw) : NaN
  return Number.isFinite(value) ? value : null
})

const resetAt = computed(() => {
  const raw = extra.value.codex_imagegen_reset_at
  return typeof raw === 'string' && raw ? raw : null
})

const updatedAt = computed(() => {
  const raw = extra.value.codex_imagegen_updated_at
  return typeof raw === 'string' && raw ? raw : null
})

// Once the reset time has passed the allowance is fresh again, whatever the
// last sample said. Re-check once a minute.
const now = ref(Date.now())
const timer = window.setInterval(() => {
  now.value = Date.now()
}, 60_000)
onUnmounted(() => window.clearInterval(timer))

const windowOver = computed(() => {
  if (!resetAt.value) return false
  const at = Date.parse(resetAt.value)
  return Number.isFinite(at) && at <= now.value
})

const text = computed(() =>
  lang.value.startsWith('zh')
    ? {
        label: '图',
        resetAt: '生图额度重置：',
        observedAt: '生图采样时间：',
        windowOver: '（已过重置时间，下次出图后更新）',
        unknown: '未知',
      }
    : {
        label: 'img',
        resetAt: 'Image quota resets: ',
        observedAt: 'Image quota observed: ',
        windowOver: ' (reset passed; updates after the next image)',
        unknown: 'unknown',
      },
)
</script>
