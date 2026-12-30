<!--
  WechatAutoReplyEditor — 微信公众号自动回复编辑器(需求4)。

  三类:被关注回复(subscribe,单条)/ 收到消息默认回复(default,单条)/ 关键词回复(keyword,多条)。
  说明:本系统填了「服务器配置(回调 URL+Token)」后,微信内置自动回复失效,改由本系统在回调里实现。
  内容类型当前支持纯文本。
-->
<template>
  <div class="ar">
    <a-alert
      type="info"
      show-icon
      class="ar__notice"
      message="开启回调后,微信公众平台内置的自动回复会失效,改由这里统一管理。"
    />

    <!-- 被关注回复 -->
    <section class="ar-block">
      <div class="ar-block__title">被关注回复<span class="ar-block__sub">用户首次关注公众号时自动回复一条</span></div>
      <a-textarea v-model:value="subscribe.content" :rows="3" placeholder="如:欢迎关注!回复「报告」查看最新 AI 可见度分析。" />
      <div class="ar-block__foot">
        <a-switch v-model:checked="subscribe.enabled" :checked-value="1" :un-checked-value="0" /> 启用
        <a-button type="primary" size="small" :loading="savingSub" @click="saveSingle('subscribe')">保存</a-button>
      </div>
    </section>

    <!-- 收到消息默认回复 -->
    <section class="ar-block">
      <div class="ar-block__title">收到消息默认回复<span class="ar-block__sub">用户发来的消息没有命中任何关键词时回复</span></div>
      <a-textarea v-model:value="fallback.content" :rows="3" placeholder="如:已收到你的消息,我们会尽快人工跟进。" />
      <div class="ar-block__foot">
        <a-switch v-model:checked="fallback.enabled" :checked-value="1" :un-checked-value="0" /> 启用
        <a-button type="primary" size="small" :loading="savingDef" @click="saveSingle('default')">保存</a-button>
      </div>
    </section>

    <!-- 关键词回复 -->
    <section class="ar-block">
      <div class="ar-block__title">
        关键词回复<span class="ar-block__sub">用户消息命中关键词时自动回复(全等优先于包含)</span>
        <a-button size="small" class="ar-block__add" @click="addKeyword">+ 添加关键词</a-button>
      </div>
      <a-empty v-if="!keywords.length" description="还没有关键词回复" />
      <div v-for="(k, i) in keywords" :key="k.id || `new-${i}`" class="ar-kw">
        <div class="ar-kw__row">
          <a-input v-model:value="k.keyword" placeholder="触发关键词" class="ar-kw__word" />
          <a-select v-model:value="k.match_mode" :options="matchOptions" class="ar-kw__mode" />
          <a-switch v-model:checked="k.enabled" :checked-value="1" :un-checked-value="0" />
          <span class="ar-kw__lbl">启用</span>
          <a-space class="ar-kw__ops">
            <a-button size="small" type="primary" :loading="k._saving" @click="saveKeyword(k, i)">保存</a-button>
            <a-button size="small" danger @click="removeKeyword(k, i)">删除</a-button>
          </a-space>
        </div>
        <a-textarea v-model:value="k.content" :rows="2" placeholder="命中后回复的内容" class="ar-kw__content" />
      </div>
    </section>
  </div>
</template>

<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { message } from 'ant-design-vue'
import { wechatMpApi, type WechatMpAutoReply } from '@/api/wechatMp'

interface KeywordRow extends WechatMpAutoReply {
  _saving?: boolean
}

const matchOptions = [
  { label: '全等', value: 'equal' },
  { label: '包含', value: 'contains' },
]

const subscribe = reactive<{ id: number; content: string; enabled: 0 | 1 }>({ id: 0, content: '', enabled: 1 })
const fallback = reactive<{ id: number; content: string; enabled: 0 | 1 }>({ id: 0, content: '', enabled: 1 })
const keywords = ref<KeywordRow[]>([])
const savingSub = ref(false)
const savingDef = ref(false)

async function load() {
  try {
    const { data } = await wechatMpApi.listAutoReplies()
    const items = data.items || []
    const sub = items.find((x) => x.reply_type === 'subscribe')
    if (sub) {
      subscribe.id = sub.id
      subscribe.content = sub.content
      subscribe.enabled = sub.enabled
    }
    const def = items.find((x) => x.reply_type === 'default')
    if (def) {
      fallback.id = def.id
      fallback.content = def.content
      fallback.enabled = def.enabled
    }
    keywords.value = items.filter((x) => x.reply_type === 'keyword').map((x) => ({ ...x }))
  } catch {
    /* 未配置/无权限 */
  }
}

async function saveSingle(type: 'subscribe' | 'default') {
  const model = type === 'subscribe' ? subscribe : fallback
  if (!model.content.trim()) {
    message.warning('回复内容不能为空')
    return
  }
  const loading = type === 'subscribe' ? savingSub : savingDef
  loading.value = true
  try {
    const { data } = await wechatMpApi.saveAutoReply({
      id: model.id || undefined,
      reply_type: type,
      keyword: '',
      match_mode: 'equal',
      content: model.content.trim(),
      priority: 0,
      enabled: model.enabled,
    })
    model.id = data.reply.id
    message.success('已保存')
  } finally {
    loading.value = false
  }
}

function addKeyword() {
  keywords.value.push({
    id: 0,
    mp_account_id: 0,
    reply_type: 'keyword',
    keyword: '',
    match_mode: 'equal',
    content_type: 'text',
    content: '',
    priority: 0,
    enabled: 1,
  })
}

async function saveKeyword(k: KeywordRow, _i: number) {
  if (!k.keyword.trim()) {
    message.warning('请填写触发关键词')
    return
  }
  if (!k.content.trim()) {
    message.warning('请填写回复内容')
    return
  }
  k._saving = true
  try {
    const { data } = await wechatMpApi.saveAutoReply({
      id: k.id || undefined,
      reply_type: 'keyword',
      keyword: k.keyword.trim(),
      match_mode: k.match_mode,
      content: k.content.trim(),
      priority: k.priority || 0,
      enabled: k.enabled,
    })
    k.id = data.reply.id
    message.success('关键词回复已保存')
  } finally {
    k._saving = false
  }
}

async function removeKeyword(k: KeywordRow, i: number) {
  if (!k.id) {
    keywords.value.splice(i, 1)
    return
  }
  await wechatMpApi.deleteAutoReply(k.id)
  keywords.value.splice(i, 1)
  message.success('已删除')
}

onMounted(load)
</script>

<style scoped>
.ar__notice {
  margin-bottom: 16px;
}
.ar-block {
  margin-bottom: 22px;
}
.ar-block__title {
  font-weight: 600;
  color: var(--g-text-1, #1f1f1f);
  margin-bottom: 8px;
  display: flex;
  align-items: center;
  gap: 10px;
}
.ar-block__sub {
  font-weight: 400;
  font-size: 12px;
  color: var(--g-text-3, #8c8c8c);
}
.ar-block__add {
  margin-left: auto;
}
.ar-block__foot {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-top: 8px;
  font-size: 13px;
  color: var(--g-text-2, #595959);
}
.ar-block__foot .ant-btn {
  margin-left: auto;
}
.ar-kw {
  border: 1px solid var(--g-border-light, #e5e7eb);
  border-radius: 8px;
  padding: 10px 12px;
  margin-bottom: 10px;
}
.ar-kw__row {
  display: flex;
  align-items: center;
  gap: 10px;
  margin-bottom: 8px;
}
.ar-kw__word {
  width: 200px;
}
.ar-kw__mode {
  width: 100px;
}
.ar-kw__lbl {
  font-size: 12px;
  color: var(--g-text-3, #8c8c8c);
}
.ar-kw__ops {
  margin-left: auto;
}
@media (max-width: 620px) {
  .ar-kw__row { align-items: stretch; flex-direction: column; }
  .ar-kw__word, .ar-kw__mode { width: 100%; }
  .ar-kw__ops { margin-left: 0; align-self: flex-end; }
  .ar-block__title { align-items: flex-start; flex-wrap: wrap; }
}
</style>
