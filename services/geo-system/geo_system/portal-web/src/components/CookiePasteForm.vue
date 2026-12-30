<!--
  CookiePasteForm — 「粘贴 Cookie 文本」添加账号的共享表单(AI 测评 / 自媒体登录弹窗复用)。

  交互式浏览器登录之外的第二种添加方式。后端智能识别多种粘贴格式(见帮助面板),并按平台
  必需 cookie 校验;落库后后台自动用浏览器验证 cookie 有效性并抓真实昵称回落作备注。

  设计要点(遵循前端 6 skills:精炼 + 品牌图标平台卡片 + 清晰的格式引导):
    - 平台选择复用 PlatformChip(AI 平台有官方图标,自媒体回落品牌色块),与登录弹窗同语言。
    - 主推 Cookie-Editor JSON(可含 HttpOnly,最可靠);document.cookie/Netscape/单 token 作降级,
      帮助面板明确各自局限(HttpOnly 读不到、SPA 鉴权在 localStorage)。
-->
<template>
  <div class="cpf">
    <div class="cpf__hint">选择平台,粘贴该平台的 Cookie</div>
    <div class="cpf-plat-grid">
      <button
        v-for="p in platforms"
        :key="p.code"
        type="button"
        class="cpf-plat"
        :class="{ active: modelPlatform === p.code, disabled: p.enabled === false }"
        :disabled="p.enabled === false"
        @click="p.enabled !== false && (modelPlatform = p.code)"
      >
        <span class="cpf-plat__ic" :style="{ background: platformColor(p.code) }">
          <img v-if="platformIcon(p.code)" :src="platformIcon(p.code)" :alt="p.name" />
          <span v-else class="cpf-plat__ic-fallback">{{ p.name.charAt(0) }}</span>
        </span>
        <span class="cpf-plat__content">
          <span class="cpf-plat__name">{{ p.name }}</span>
          <span v-if="p.aiSourceLabels" class="cpf-plat__source">
            AI 信源：{{ p.aiSourceLabels.length ? p.aiSourceLabels.join('、') : '暂无明确映射' }}
          </span>
        </span>
        <a-tag v-if="p.enabled === false" color="default" :bordered="false" class="cpf-plat__tag">未接入</a-tag>
      </button>
    </div>

    <a-textarea
      v-model:value="cookieText"
      :rows="6"
      class="cpf__ta"
      placeholder="把 Cookie 粘贴到这里。推荐用浏览器扩展「Cookie-Editor」导出 JSON(可包含 HttpOnly 登录态,最可靠)。"
    />

    <a-input
      v-model:value="accountName"
      class="cpf__name"
      placeholder="账号备注名(可选,留空将自动抓取平台昵称)"
      allow-clear
    />

    <!-- 当前平台必需 cookie 提示(自媒体平台后端下发;无则不展示) -->
    <div v-if="requiredForSelected.length" class="cpf__req">
      <i class="i-mdi-key-outline" />
      <span>
        该平台必需 Cookie:
        <code v-for="n in requiredForSelected" :key="n" class="cpf__req-k">{{ n }}</code>
        —— 缺失会保存失败,请确认导出完整。
      </span>
    </div>

    <!-- 格式与局限帮助(默认折叠,降低视觉噪音) -->
    <a-collapse v-model:activeKey="helpOpen" ghost class="cpf__help">
      <a-collapse-panel key="help" header="支持哪些粘贴格式?有什么注意事项?">
        <ul class="cpf__help-list">
          <li>
            <b>推荐 · Cookie-Editor JSON</b>:浏览器装「Cookie-Editor」扩展,在目标平台已登录的标签页点扩展 →
            Export → 复制 JSON 数组粘进来。<b>能导出 HttpOnly 登录态,最可靠</b>。
          </li>
          <li><b>document.cookie 字符串</b>:控制台执行 <code>document.cookie</code> 复制(形如 <code>a=1; b=2</code>)。
            <b>注意:读不到 HttpOnly 鉴权 Cookie</b>,多数平台核心登录态是 HttpOnly,此方式常不完整。</li>
          <li><b>Netscape cookies.txt</b>:curl / 部分扩展导出的 tab 分隔格式,可直接粘贴。</li>
          <li><b>单个 token</b>:形如 <code>BDUSS=xxxx</code> 的单条关键 Cookie。</li>
        </ul>
        <div class="cpf__help-note">
          <i class="i-mdi-alert-outline" />
          部分平台(如知乎、CSDN 及多数 AI 平台)登录态存在浏览器 localStorage 里,仅粘 Cookie 可能仍判未登录 ——
          这类平台建议用「自助登录」方式。
        </div>
      </a-collapse-panel>
    </a-collapse>

    <div class="cpf__actions">
      <a-button @click="confirmClose(() => emit('cancel'))">取消</a-button>
      <a-button
        type="primary"
        :disabled="!modelPlatform || !cookieText.trim()"
        :loading="submitting"
        @click="onSubmit"
      >
        添加账号
      </a-button>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { confirmClose } from '@/plugins/guardClose'
import { platformIcon, platformColor } from '@/utils/aiPlatform'

export interface CookiePlatform {
  code: string
  name: string
  /** false = 未接入(灰显不可选);省略视为可选 */
  enabled?: boolean
  /** 该平台必需的 cookie 名(自媒体后端下发;AI 测评无则省略) */
  required_cookie_names?: string[]
  /** 只用于界面展示，不会随添加账号请求提交 */
  aiSourceLabels?: readonly string[]
}

const props = defineProps<{
  platforms: CookiePlatform[]
  submitting?: boolean
  /** 预选平台(从登录弹窗带入) */
  initialPlatform?: string
}>()

const emit = defineEmits<{
  (e: 'submit', payload: { platformCode: string; cookieText: string; accountName: string }): void
  (e: 'cancel'): void
}>()

const modelPlatform = ref(props.initialPlatform || '')
const cookieText = ref('')
const accountName = ref('')
const helpOpen = ref<string[]>([])

const requiredForSelected = computed<string[]>(() => {
  const p = props.platforms.find((x) => x.code === modelPlatform.value)
  return p?.required_cookie_names || []
})

function onSubmit() {
  if (!modelPlatform.value || !cookieText.value.trim()) return
  emit('submit', {
    platformCode: modelPlatform.value,
    cookieText: cookieText.value.trim(),
    accountName: accountName.value.trim(),
  })
}
</script>

<style scoped>
.cpf__hint {
  font-size: var(--g-fs-sm, 13px);
  color: var(--g-text-2, #595959);
  margin-bottom: 10px;
}
.cpf-plat-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(150px, 1fr));
  gap: 10px;
  margin-bottom: 14px;
}
.cpf-plat {
  position: relative;
  display: flex;
  align-items: center;
  gap: 9px;
  padding: 10px 12px;
  border: 1px solid var(--g-border-light, #e5e7eb);
  border-radius: var(--g-radius-md, 8px);
  background: var(--g-bg-card);
  cursor: pointer;
  text-align: left;
  transition: border-color 0.15s, box-shadow 0.15s, background 0.15s;
}
.cpf-plat:hover:not(.disabled) {
  border-color: var(--g-primary, #535bf2);
}
.cpf-plat.active {
  border-color: var(--g-primary, #535bf2);
  background: var(--g-primary-bg-2, #f5f6ff);
  box-shadow: 0 0 0 2px var(--g-primary-bg, #eef2ff);
}
.cpf-plat.disabled {
  cursor: not-allowed;
  background: var(--g-bg-2, #f7f8fa);
  opacity: 0.7;
}
.cpf-plat__ic {
  width: 28px;
  height: 28px;
  border-radius: 7px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  box-shadow: inset 0 0 0 1px rgba(0, 0, 0, 0.08);
}
.cpf-plat__ic img {
  width: 17px;
  height: 17px;
  object-fit: contain;
}
.cpf-plat__ic-fallback {
  color: #fff;
  font-weight: 700;
  font-size: 13px;
}
.cpf-plat__content {
  flex: 1 1 auto;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.cpf-plat__name {
  font-weight: var(--g-fw-semibold, 600);
  color: var(--g-text-1, #1f1f1f);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.cpf-plat__source {
  color: var(--g-text-3, #8c8c8c);
  font-size: 11px;
  line-height: 1.45;
  overflow-wrap: anywhere;
}
.cpf-plat__tag {
  flex-shrink: 0;
}
.cpf__ta {
  font-family: var(--g-font-mono, ui-monospace, SFMono-Regular, Menlo, monospace);
  font-size: 12px;
}
.cpf__name {
  margin-top: 10px;
}
.cpf__req {
  display: flex;
  align-items: flex-start;
  gap: 6px;
  margin-top: 12px;
  padding: 8px 10px;
  background: var(--g-warning-bg, #fdf3e6);
  border-radius: var(--g-radius-md, 8px);
  font-size: var(--g-fs-sm, 12px);
  color: var(--g-text-2, #595959);
  line-height: 1.6;
}
.cpf__req i {
  color: var(--g-warning, #d98613);
  font-size: 15px;
  margin-top: 2px;
  flex-shrink: 0;
}
.cpf__req-k {
  margin: 0 3px;
  padding: 1px 5px;
  background: rgba(0, 0, 0, 0.05);
  border-radius: 4px;
  font-family: var(--g-font-mono, ui-monospace, monospace);
  font-size: 11px;
}
.cpf__help {
  margin-top: 6px;
}
.cpf__help-list {
  margin: 0;
  padding-left: 18px;
  font-size: var(--g-fs-sm, 12px);
  color: var(--g-text-2, #595959);
  line-height: 1.7;
}
.cpf__help-list code,
.cpf__help-note code {
  padding: 1px 5px;
  background: rgba(0, 0, 0, 0.05);
  border-radius: 4px;
  font-family: var(--g-font-mono, ui-monospace, monospace);
  font-size: 11px;
}
.cpf__help-note {
  display: flex;
  align-items: flex-start;
  gap: 6px;
  margin-top: 10px;
  font-size: var(--g-fs-sm, 12px);
  color: var(--g-text-3, #8c8c8c);
  line-height: 1.6;
}
.cpf__help-note i {
  color: var(--g-warning, #d98613);
  flex-shrink: 0;
  margin-top: 2px;
}
.cpf__actions {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
  margin-top: 18px;
}
@media (max-width: 480px) {
  .cpf-plat-grid { grid-template-columns: 1fr 1fr; gap: 8px; }
  .cpf-plat { padding: 9px; }
  .cpf__actions { align-items: stretch; flex-direction: column-reverse; }
}
@media (max-width: 360px) {
  .cpf-plat-grid { grid-template-columns: 1fr; }
}
</style>
