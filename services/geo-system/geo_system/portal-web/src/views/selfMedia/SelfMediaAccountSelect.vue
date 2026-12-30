<!--
  SelfMediaAccountSelect — 自媒体账号多选(自动发布配置用)。

  批量生成「生成完成后自动发布」与自动任务模板的自媒体通道共用:挂载时自行拉取
  平台与账号列表,选项展示「平台 · 账号名(状态)」。状态异常(失效/封禁)的账号
  不禁选 —— 配置存的是账号 id,跑任务前重新登录即可恢复;真正发布时服务端会按
  当时的登录态执行,失败会在「自媒体账号管理 → 发布记录」留痕。
-->
<template>
  <div>
    <a-select
      :value="value"
      mode="multiple"
      :options="options"
      :loading="loading"
      placeholder="选择要发布的自媒体账号(可多选)"
      style="width: 100%"
      @update:value="(v: number[]) => emit('update:value', v)"
    />
    <div v-if="!loading && !accounts.length" class="sm-accsel-empty">
      还没有已登录的自媒体账号,请先到「自媒体账号」登录添加
    </div>
    <div v-if="executionChannel === 'desktop' && unsupportedSelected.length" class="sm-accsel-warning">
      以下账号的平台尚未开放桌面发布，本次会跳过且不会改走线上：{{ unsupportedSelected.join('、') }}
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import {
  selfMediaApi,
  ACCOUNT_STATUS_LABELS,
  type Account,
  type Platform,
} from '@/api/selfMedia'
import { desktopAvailabilityLabel } from './desktopAvailability'

const props = withDefaults(defineProps<{ value: number[]; executionChannel?: 'online' | 'desktop' }>(), {
  executionChannel: 'online',
})
const emit = defineEmits<{ (e: 'update:value', v: number[]): void }>()

const platforms = ref<Platform[]>([])
const accounts = ref<Account[]>([])
const loading = ref(false)

const options = computed(() =>
  accounts.value.map((a) => {
    const info = platforms.value.find((p) => p.code === a.platform_code)
    const platform = info?.name || a.platform_code
    const name = a.account_name || a.login_name || `账号 #${a.id}`
    const statusSuffix = a.status !== 'healthy' ? `（${ACCOUNT_STATUS_LABELS[a.status] || a.status}）` : ''
    const desktopLabel = props.executionChannel === 'desktop' ? desktopAvailabilityLabel(info) : ''
    const desktopSuffix = desktopLabel ? `（${desktopLabel}）` : ''
    return { value: a.id, label: `${platform} · ${name}${statusSuffix}${desktopSuffix}` }
  }),
)

const unsupportedSelected = computed(() => {
  if (props.executionChannel !== 'desktop') return []
  return accounts.value.filter((a) => props.value.includes(a.id) &&
    !platforms.value.find((p) => p.code === a.platform_code)?.desktop_publish_enabled,
  ).map((a) => a.account_name || a.login_name || `账号 #${a.id}`)
})

onMounted(async () => {
  loading.value = true
  try {
    const [p, a] = await Promise.all([selfMediaApi.listPlatforms(), selfMediaApi.listAccounts()])
    platforms.value = p.data.items || []
    accounts.value = a.data.items || []
  } catch (e) {
    console.error('[selfmedia] load accounts for select failed', e)
  } finally {
    loading.value = false
  }
})
</script>

<style scoped>
.sm-accsel-empty {
  margin-top: 6px;
  font-size: var(--g-fs-sm, 12px);
  color: var(--g-text-3, #8c8c8c);
}
.sm-accsel-warning {
  margin-top: 6px;
  font-size: var(--g-fs-sm, 12px);
  color: var(--g-color-warning, #d48806);
}
</style>
