<template>
  <div>
    <PageHeader
      v-if="!embedded"
      eyebrow="运营成长"
      title="运营学堂"
      subtitle="为你下发的更新信息与运营技巧,助你把业务做得更好。"
    />

    <a-card>
      <a-spin :spinning="loading">
        <a-empty v-if="!loading && !sortedItems.length" description="暂无内容" />

        <a-list v-else :data-source="sortedItems" item-layout="vertical" :split="true">
          <template #renderItem="{ item }">
            <a-list-item class="biz-item" @click="openDetail(item)">
              <a-list-item-meta>
                <template #title>
                  <span class="biz-item__title">
                    <a-tag v-if="item.pinned" color="orange" class="biz-item__pin">置顶</a-tag>
                    {{ item.title }}
                  </span>
                </template>
                <template #description>
                  <span class="biz-item__time">{{ fmtTime(item.created_at) }}</span>
                </template>
              </a-list-item-meta>
              <div class="biz-item__excerpt">{{ excerpt(item.content) }}</div>
            </a-list-item>
          </template>
        </a-list>
      </a-spin>
    </a-card>

    <!-- 详情:content 是运营者录入的纯文本(textarea「支持换行」),按纯文本渲染(white-space:pre-wrap 保留换行);
         绝不走 v-html(录入端本就纯文本,且 v-html 会折叠换行 + 引入代理→客户的存储型 XSS 面)。 -->
    <a-drawer v-model:open="detailOpen" :title="detail?.title || '运营学堂'" placement="right" width="640">
      <template v-if="detail">
        <div class="biz-detail__meta">
          <a-tag v-if="detail.pinned" color="orange">置顶</a-tag>
          <span class="biz-detail__time">{{ fmtTime(detail.created_at) }}</span>
        </div>
        <a-divider style="margin: 12px 0" />
        <div class="biz-detail__body">{{ detail.content }}</div>
      </template>
    </a-drawer>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import PageHeader from '@/components/PageHeader.vue'
import { bizSchoolApi, type BizSchoolItem } from '@/api/bizSchool'
import { formatDateTimeMinute } from '@/utils/dateTime'

// embedded=true:被「运营中心」聚合页作为「运营学堂」Tab 复用,隐藏自身 PageHeader(由聚合页统一头部)。
defineProps<{ embedded?: boolean }>()

const items = ref<BizSchoolItem[]>([])
const loading = ref(false)
const detailOpen = ref(false)
const detail = ref<BizSchoolItem | null>(null)

// 置顶优先,其次按发布时间倒序。
const sortedItems = computed(() =>
  [...items.value].sort((a, b) => {
    if (!!b.pinned !== !!a.pinned) return (b.pinned ? 1 : 0) - (a.pinned ? 1 : 0)
    return (b.created_at || '').localeCompare(a.created_at || '')
  }),
)

const fmtTime = (value?: string) => formatDateTimeMinute(value, '')

// 列表摘要:正文是纯文本,折叠空白取前若干字(详情走 pre-wrap 纯文本渲染)。
function excerpt(text: string) {
  const s = (text || '').replace(/\s+/g, ' ').trim()
  return s.length > 80 ? s.slice(0, 80) + '…' : s
}

function openDetail(item: BizSchoolItem) {
  detail.value = item
  detailOpen.value = true
}

async function load() {
  loading.value = true
  try {
    const { data } = await bizSchoolApi.list()
    items.value = data.items || []
  } catch {
    items.value = []
  } finally {
    loading.value = false
  }
}

onMounted(load)
</script>

<style scoped>
.biz-item {
  cursor: pointer;
  transition: background var(--g-trans-fast, 0.15s);
  padding-left: 8px;
  padding-right: 8px;
  border-radius: var(--g-radius-md, 8px);
}
.biz-item:hover {
  background: var(--g-primary-bg-2, #f5f7ff);
}
.biz-item__title {
  font-weight: 600;
  color: var(--g-text-1, #1a1a1a);
}
.biz-item__pin {
  margin-right: 6px;
}
.biz-item__time {
  font-size: 12px;
  color: var(--g-text-3, #999);
}
.biz-item__excerpt {
  font-size: 13px;
  color: var(--g-text-3, #8c8c8c);
  line-height: 1.7;
  margin-top: 4px;
}
.biz-detail__meta {
  display: flex;
  align-items: center;
  gap: 8px;
}
.biz-detail__time {
  font-size: 12px;
  color: var(--g-text-3, #999);
}

/* 商学院正文:纯文本 + 保留换行(white-space:pre-wrap),与录入端 textarea「支持换行」对齐;不渲染 HTML。 */
.biz-detail__body {
  font-size: 15px;
  line-height: 1.9;
  color: var(--g-text-1, #1f2937);
  white-space: pre-wrap;
  word-break: break-word;
}
</style>
