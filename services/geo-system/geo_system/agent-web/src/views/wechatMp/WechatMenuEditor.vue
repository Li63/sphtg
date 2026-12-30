<!--
  WechatMenuEditor — 微信公众号自定义菜单可视化编辑器(需求4)。

  约束(微信):最多 3 个一级菜单;每个一级菜单最多 5 个二级菜单。
  叶子按钮类型:click(点击触发,带 key,可对应同名关键词自动回复)/ view(跳转网页,带 url)。
  一级菜单若含二级,则一级仅作展开菜单(无 type);否则一级本身是叶子(需 type+值)。

  保存=存草稿(menu_json);发布=下发到微信(cgi-bin/menu/create)。
-->
<template>
  <div class="wm">
    <div class="wm__bar">
      <span class="wm__status">
        当前状态:
        <a-tag :color="statusColor">{{ statusLabel }}</a-tag>
        <span v-if="menu?.last_error" class="wm__err">{{ menu.last_error }}</span>
      </span>
      <a-space wrap>
        <a-button :disabled="buttons.length >= 3" @click="addTop">+ 一级菜单</a-button>
        <a-popconfirm title="将用公众号「当前生效」的菜单覆盖此处编辑内容,继续?" @confirm="onPull">
          <a-button :loading="pulling">从微信拉取</a-button>
        </a-popconfirm>
        <a-button :loading="saving" @click="onSave">保存草稿</a-button>
        <a-button type="primary" :loading="publishing" @click="onPublish">同步到微信</a-button>
        <a-popconfirm title="确定删除菜单?会同时清空微信侧菜单。" @confirm="onDelete">
          <a-button danger>删除菜单</a-button>
        </a-popconfirm>
      </a-space>
    </div>

    <a-alert
      v-if="syncBanner"
      :type="syncBanner.type"
      :message="syncBanner.text"
      show-icon
      class="wm__sync"
    >
      <template v-if="syncBanner.action" #action>
        <a-button size="small" type="primary" :loading="publishing" @click="onPublish">同步到微信</a-button>
      </template>
    </a-alert>

    <a-empty v-if="!buttons.length" description="还没有菜单,点「+ 一级菜单」开始搭建" />

    <div v-for="(b, bi) in buttons" :key="bi" class="wm-top">
      <div class="wm-top__head">
        <a-input v-model:value="b.name" placeholder="一级菜单名称(≤16字节/约5个汉字)" class="wm-top__name" :maxlength="8" />
        <span class="wm-top__hint">{{ b.sub.length ? '展开菜单(含二级)' : '点击/跳转(叶子)' }}</span>
        <a-space>
          <a-button size="small" :disabled="b.sub.length >= 5" @click="addSub(bi)">+ 二级</a-button>
          <a-button size="small" danger @click="removeTop(bi)">删除</a-button>
        </a-space>
      </div>

      <!-- 一级本身是叶子(无二级):需类型+值 -->
      <div v-if="!b.sub.length" class="wm-leaf">
        <a-select v-model:value="b.type" class="wm-leaf__type" :options="leafTypeOptions" />
        <a-input
          v-if="b.type === 'click'"
          v-model:value="b.key"
          class="wm-leaf__val"
          placeholder="菜单 Key(如 latest_report)"
        />
        <a-input v-else v-model:value="b.url" class="wm-leaf__val" placeholder="跳转网址 https://…" />
      </div>

      <!-- 二级菜单 -->
      <div v-for="(s, si) in b.sub" :key="si" class="wm-sub">
        <a-input v-model:value="s.name" placeholder="二级菜单名称" class="wm-sub__name" :maxlength="16" />
        <a-select v-model:value="s.type" class="wm-leaf__type" :options="leafTypeOptions" />
        <a-input
          v-if="s.type === 'click'"
          v-model:value="s.key"
          class="wm-leaf__val"
          placeholder="菜单 Key"
        />
        <a-input v-else v-model:value="s.url" class="wm-leaf__val" placeholder="跳转网址 https://…" />
        <a-button size="small" danger @click="removeSub(bi, si)">删除</a-button>
      </div>
    </div>

    <div class="wm__tip">
      提示:click 类型的「Key」可与「自动回复 → 关键词回复」里同名的关键词联动 —— 用户点菜单即触发该关键词回复。
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { message } from 'ant-design-vue'
import { wechatMpApi, type WechatMpMenu } from '@/api/wechatMp'

const leafTypeOptions = [
  { label: '点击(click)', value: 'click' },
  { label: '跳转(view)', value: 'view' },
]

interface Leaf {
  name: string
  type: 'click' | 'view'
  key: string
  url: string
}
interface TopButton extends Leaf {
  sub: Leaf[]
}

const menu = ref<WechatMpMenu | null>(null)
const buttons = ref<TopButton[]>([])
const saving = ref(false)
const publishing = ref(false)
const pulling = ref(false)
// baseline:最近一次「与已保存草稿/微信一致」的前端序列化快照,用于判定本地是否有未保存改动。
const baseline = ref('')

const statusLabel = computed(() => {
  const m: Record<string, string> = { draft: '未发布(草稿)', published: '已发布', failed: '发布失败' }
  return menu.value ? m[menu.value.status] || menu.value.status : '未创建'
})
const statusColor = computed(() => {
  const m: Record<string, string> = { draft: 'default', published: 'green', failed: 'red' }
  return menu.value ? m[menu.value.status] || 'default' : 'default'
})

// 本地编辑内容相对「已保存草稿」是否有改动(同一前端序列化算法对比,规避前后端 JSON 键序差异)。
const localDirty = computed(() => toMenuJSON() !== baseline.value)

// 校验未通过(如从微信拉取来的占位按钮缺 Key)时根本无法同步 → 单列 needfix 态,优先级高于 dirty/unsynced。
const invalidReason = computed(() => (buttons.value.length ? validate() : ''))

type SyncState = 'none' | 'needfix' | 'dirty' | 'unsynced' | 'failed' | 'synced'
const syncState = computed<SyncState>(() => {
  if (!menu.value && !buttons.value.length) return 'none'
  if (invalidReason.value) return 'needfix'
  if (localDirty.value) return 'dirty'
  if (menu.value?.status === 'failed') return 'failed'
  if (menu.value?.status === 'published') return 'synced'
  return 'unsynced'
})

// 醒目同步横幅:草稿未下发 / 有本地改动 / 上次失败时强提示,并提供一键「同步到微信」。
const syncBanner = computed(() => {
  switch (syncState.value) {
    case 'needfix':
      return { type: 'warning' as const, text: `部分菜单项尚未填写完整:${invalidReason.value} —— 补全后才能同步到微信。`, action: false }
    case 'dirty':
      return { type: 'warning' as const, text: '编辑内容有改动尚未同步到微信。点「同步到微信」会先保存草稿再下发,使其在公众号生效。', action: true }
    case 'unsynced':
      return { type: 'warning' as const, text: '菜单已保存为草稿,但尚未同步到微信,用户在公众号里暂时看不到。点「同步到微信」即可生效。', action: true }
    case 'failed':
      return { type: 'error' as const, text: `上次同步到微信失败:${menu.value?.last_error || '未知错误'}。修正后请重新同步。`, action: true }
    case 'synced':
      return { type: 'success' as const, text: '当前菜单已同步到微信,与公众号一致。', action: false }
    default:
      return null
  }
})

function emptyLeaf(): Leaf {
  return { name: '', type: 'click', key: '', url: '' }
}
function addTop() {
  if (buttons.value.length >= 3) return
  buttons.value.push({ ...emptyLeaf(), sub: [] })
}
function removeTop(i: number) {
  buttons.value.splice(i, 1)
}
function addSub(bi: number) {
  const b = buttons.value[bi]
  if (b.sub.length >= 5) return
  b.sub.push(emptyLeaf())
}
function removeSub(bi: number, si: number) {
  buttons.value[bi].sub.splice(si, 1)
}

// 把编辑模型序列化成微信 {"button":[...]} 结构。
function toMenuJSON(): string {
  const button = buttons.value.map((b) => {
    if (b.sub.length) {
      return { name: b.name, sub_button: b.sub.map(leafToWx) }
    }
    return leafToWx(b)
  })
  return JSON.stringify({ button })
}
function leafToWx(l: Leaf) {
  if (l.type === 'view') {
    return { type: 'view', name: l.name, url: l.url }
  }
  return { type: 'click', name: l.name, key: l.key }
}

// 从微信 menu_json 反解成编辑模型。
function fromMenuJSON(raw: string) {
  buttons.value = []
  if (!raw) return
  try {
    const doc = JSON.parse(raw) as { button?: any[] }
    for (const b of doc.button || []) {
      const top: TopButton = { ...emptyLeaf(), name: b.name || '', sub: [] }
      if (Array.isArray(b.sub_button) && b.sub_button.length) {
        top.sub = b.sub_button.map(wxToLeaf)
      } else {
        Object.assign(top, wxToLeaf(b))
        top.sub = []
      }
      buttons.value.push(top)
    }
  } catch {
    /* 脏数据忽略,留空让用户重建 */
  }
}
function wxToLeaf(b: any): Leaf {
  return {
    name: b.name || '',
    type: b.type === 'view' ? 'view' : 'click',
    key: b.key || '',
    url: b.url || '',
  }
}

// 按 UTF-8 字节算长度(微信菜单名硬限按字节:一级≤16 字节、二级≤60 字节,一个汉字=3 字节)。
function byteLen(s: string): number {
  return new TextEncoder().encode(s).length
}

function validate(): string {
  if (!buttons.value.length) return '至少要有一个一级菜单'
  for (const b of buttons.value) {
    if (!b.name.trim()) return '一级菜单名称不能为空'
    if (byteLen(b.name) > 16) return `「${b.name}」一级菜单名过长(微信限 16 字节 ≈ 5 个汉字)`
    if (b.sub.length) {
      for (const s of b.sub) {
        if (!s.name.trim()) return `「${b.name}」下有二级菜单未填名称`
        if (byteLen(s.name) > 60) return `「${s.name}」二级菜单名过长(微信限 60 字节)`
        const v = s.type === 'view' ? s.url : s.key
        if (!v.trim()) return `「${s.name}」未填${s.type === 'view' ? '跳转网址' : 'Key'}`
      }
    } else {
      const v = b.type === 'view' ? b.url : b.key
      if (!v.trim()) return `「${b.name}」未填${b.type === 'view' ? '跳转网址' : 'Key'}`
    }
  }
  return ''
}

async function onSave() {
  const err = validate()
  if (err) {
    message.warning(err)
    return
  }
  saving.value = true
  try {
    const json = toMenuJSON()
    const { data } = await wechatMpApi.saveMenu(json)
    menu.value = data.menu
    baseline.value = json // 与发往后端的 payload 同一份,避免 await 期间继续编辑导致基线偏离
    message.success('菜单草稿已保存')
  } finally {
    saving.value = false
  }
}
async function onPublish() {
  const err = validate()
  if (err) {
    message.warning(err)
    return
  }
  publishing.value = true
  try {
    const json = toMenuJSON()
    await wechatMpApi.saveMenu(json) // 先存最新草稿再同步(与下发/基线同一份)
    const { data } = await wechatMpApi.publishMenu()
    menu.value = data.menu
    baseline.value = json
    message.success('菜单已同步到微信(用户重新进入公众号可见)')
  } finally {
    publishing.value = false
  }
}
async function onPull() {
  pulling.value = true
  try {
    const { data } = await wechatMpApi.pullMenu()
    menu.value = data.menu
    fromMenuJSON(data.menu?.menu_json || '')
    baseline.value = toMenuJSON()
    if (data.need_fix > 0) {
      message.warning(
        `已从微信拉取 ${data.imported} 个按钮;另有 ${data.need_fix} 个按钮类型(如图文/小程序等)本编辑器不支持,已转为占位,请补全 Key 或改为跳转后再「同步到微信」。`,
      )
    } else {
      message.success(`已从微信拉取菜单(${data.imported} 个按钮),核对后点「同步到微信」即可。`)
    }
  } finally {
    pulling.value = false
  }
}
async function onDelete() {
  await wechatMpApi.deleteMenu()
  menu.value = null
  buttons.value = []
  baseline.value = toMenuJSON()
  message.success('菜单已删除')
}

async function load() {
  try {
    const { data } = await wechatMpApi.getMenu()
    menu.value = data.menu
    fromMenuJSON(data.menu?.menu_json || '')
    baseline.value = toMenuJSON()
  } catch {
    /* 未配置/无权限 */
  }
}
onMounted(load)
</script>

<style scoped>
.wm__bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
  margin-bottom: 16px;
}
.wm__status {
  font-size: 13px;
  color: var(--g-text-2, #595959);
}
.wm__err {
  color: var(--g-error, #d03050);
  margin-left: 6px;
}
.wm__sync {
  margin-bottom: 16px;
}
.wm-top {
  border: 1px solid var(--g-border-light, #e5e7eb);
  border-radius: 8px;
  padding: 12px;
  margin-bottom: 12px;
}
.wm-top__head {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
}
.wm-top__name {
  width: 200px;
}
.wm-top__hint {
  flex: 1 1 auto;
  font-size: 12px;
  color: var(--g-text-3, #8c8c8c);
}
.wm-leaf {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-top: 10px;
}
.wm-sub {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-top: 10px;
  padding-left: 16px;
  border-left: 2px solid var(--g-border-light, #eee);
}
.wm-sub__name {
  width: 160px;
}
.wm-leaf__type {
  width: 130px;
}
.wm-leaf__val {
  width: 260px;
}
.wm__tip {
  margin-top: 8px;
  font-size: 12px;
  color: var(--g-text-3, #8c8c8c);
  line-height: 1.6;
}
@media (max-width: 620px) {
  .wm-leaf, .wm-sub { align-items: stretch; flex-direction: column; }
  .wm-sub { padding-left: 10px; }
  .wm-top__name, .wm-sub__name, .wm-leaf__type, .wm-leaf__val { width: 100%; }
  .wm-leaf :deep(.ant-btn), .wm-sub :deep(.ant-btn) { align-self: flex-end; }
}
</style>
