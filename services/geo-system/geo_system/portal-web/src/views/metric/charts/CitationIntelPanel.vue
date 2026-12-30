<!--
  CitationIntelPanel 信源洞察面板(真实联网搜索链接按域名聚合)。

  数据源:AICitationIntel(server citation_intel.go)。回答 GEO 最关键的问题:
  「AI 回答行业问题时到底引用了哪些具体站点?我该去哪儿铺内容才能被引用?」

  设计:沿用 .geo-report 研报体系(钴蓝 + 鎏金点缀 + 发丝线 + tabular-nums),
        SVG/CSS 自绘不引图表库。三段:结构条(自有/第三方) → 总结提示 → 域名榜(可展开样本链接)。
  不变量:链接 100% 真实可点;空态由父级 v-if 控制(本组件假定 intel 非空)。
-->
<template>
  <div class="ci-panel">
    <!-- ① 顶部:总信源数 + 自有/第三方结构条 -->
    <div class="ci-summary-head">
      <div class="ci-total">
        <span class="ci-total__num tabular-nums">{{ intel.total }}</span>
        <span class="ci-total__unit">条信源引用</span>
      </div>
      <div class="ci-struct">
        <div class="ci-struct__bar">
          <div
            class="ci-struct__seg ci-struct__seg--owned"
            :style="{ width: pct(intel.owned_share) + '%' }"
            :title="`自有内容 ${pctLabel(intel.owned_share)}`"
          />
          <div
            class="ci-struct__seg ci-struct__seg--third"
            :style="{ width: pct(intel.third_share) + '%' }"
            :title="`第三方 ${pctLabel(intel.third_share)}`"
          />
        </div>
        <div class="ci-struct__legend">
          <span class="ci-legend"><i class="dot dot--owned" />自有内容 {{ pctLabel(intel.owned_share) }}</span>
          <span class="ci-legend"><i class="dot dot--third" />第三方 {{ pctLabel(intel.third_share) }}</span>
        </div>
      </div>
    </div>

    <!-- ② AI 总结一句话 -->
    <div v-if="intel.summary" class="ci-takeaway">
      <BulbOutlined class="ci-takeaway__icon" />
      <p class="ci-takeaway__text">{{ intel.summary }}</p>
    </div>

    <!-- ③ 域名榜 -->
    <div class="ci-domains">
      <div class="ci-domains__title">信源域名榜 · AI 取材来源</div>
      <ul class="ci-domain-list">
        <li
          v-for="(d, i) in intel.domains"
          :key="d.domain"
          class="ci-domain"
          :style="{ '--ci-i': i }"
        >
          <div class="ci-domain__main">
            <span class="ci-fav">
              <img
                v-if="!favFailed[d.domain]"
                :src="faviconUrl(d.domain)"
                :alt="d.site_name"
                loading="lazy"
                @error="favFailed[d.domain] = true"
              />
              <span v-else class="ci-fav__letter" :style="{ background: letterColor(d.site_name) }">
                {{ (d.site_name || d.domain).slice(0, 1) }}
              </span>
            </span>
            <div class="ci-domain__id">
              <div class="ci-domain__name">
                {{ d.site_name }}
                <a-tag v-if="d.is_owned" color="green" class="ci-owned-tag">自有</a-tag>
              </div>
              <div class="ci-domain__host">{{ d.domain }}</div>
            </div>
            <div class="ci-domain__metric">
              <span class="ci-share tabular-nums">{{ pctLabel(d.share) }}</span>
              <span class="ci-count tabular-nums">{{ d.count }} 次</span>
            </div>
          </div>

          <div class="ci-bar">
            <div
              class="ci-bar__fill"
              :class="{ 'ci-bar__fill--owned': d.is_owned }"
              :style="{ width: barWidth(d.share) + '%' }"
            />
          </div>

          <div class="ci-domain__foot">
            <div class="ci-plats">
              <span v-for="p in d.platforms.slice(0, 4)" :key="p" class="ci-plat-chip">{{ p }}</span>
              <span v-if="d.platforms.length > 4" class="ci-plat-chip ci-plat-chip--more">
                +{{ d.platforms.length - 4 }}
              </span>
            </div>
            <button
              v-if="d.samples.length"
              type="button"
              class="ci-expand"
              @click="toggle(d.domain)"
            >
              {{ expanded[d.domain] ? '收起' : `查看 ${d.samples.length} 条引用链接` }}
              <DownOutlined :class="['ci-expand__chev', { 'is-open': expanded[d.domain] }]" />
            </button>
          </div>

          <transition name="ci-collapse">
            <ul v-if="expanded[d.domain]" class="ci-samples">
              <li v-for="(s, si) in d.samples" :key="si" class="ci-sample">
                <LinkOutlined class="ci-sample__icon" />
                <a :href="s.link" target="_blank" rel="noopener noreferrer" class="ci-sample__link">
                  {{ s.title || s.link }}
                </a>
              </li>
            </ul>
          </transition>
        </li>
      </ul>
    </div>

    <!-- ④ 行动提示 -->
    <div v-if="intel.hints.length" class="ci-hints">
      <div class="ci-hints__title">下一步行动建议</div>
      <ul class="ci-hint-list">
        <li v-for="(h, i) in intel.hints" :key="i" class="ci-hint">
          <span class="ci-hint__bullet" />
          <span class="ci-hint__text">{{ h.text }}</span>
          <a-button
            v-if="authStore.canManage && h.action && actionMeta[h.action]"
            type="link"
            size="small"
            class="ci-hint__cta"
            @click="goAction(h.action)"
          >
            {{ actionMeta[h.action].label }}
            <ArrowRightOutlined />
          </a-button>
        </li>
      </ul>
    </div>
  </div>
</template>

<script setup lang="ts">
import { reactive } from 'vue'
import { useRouter } from 'vue-router'
import { BulbOutlined, LinkOutlined, DownOutlined, ArrowRightOutlined } from '@ant-design/icons-vue'
import type { AICitationIntel } from '@/api/metric'
import { useAuthStore } from '@/stores/auth'

defineProps<{ intel: AICitationIntel }>()

const router = useRouter()
const authStore = useAuthStore()

// 行动锚点:与 portal 路由 name 对齐(见 router/index.ts)。
const actionMeta: Record<string, { label: string; name: string }> = {
  selfmedia: { label: '去自媒体发文', name: 'selfmedia-accounts' },
  media_square: { label: '去媒体广场采买', name: 'media-square' },
  site: { label: '去完善 AI 官网', name: 'sites' },
  knowledge: { label: '去补充知识库', name: 'knowledge' },
}
function goAction(action: string) {
  const m = actionMeta[action]
  if (m) router.push({ name: m.name })
}

const expanded = reactive<Record<string, boolean>>({})
const favFailed = reactive<Record<string, boolean>>({})
function toggle(domain: string) {
  expanded[domain] = !expanded[domain]
}

function pct(v: number): number {
  return Math.max(0, Math.min(100, Math.round((v || 0) * 100)))
}
function pctLabel(v: number): string {
  return pct(v) + '%'
}
// 条形宽度:相对榜首归一化(让占比小的也可见),最低 6% 兜底可读。
function barWidth(share: number): number {
  const p = pct(share)
  return Math.max(6, p)
}
function faviconUrl(domain: string): string {
  // 特殊子站(baike.baidu.com 等)用其 host 取 favicon;通用域名直接取根。
  return `https://${domain}/favicon.ico`
}
// 站点名首字母兜底头像配色(对齐设计令牌图表色板,确定性 hash)。
function letterColor(name: string): string {
  let h = 0
  for (let i = 0; i < name.length; i++) h = (h << 5) - h + name.charCodeAt(i)
  const palette = ['#1e40af', '#0d9488', '#b45309', '#7c3aed', '#be123c', '#0369a1']
  return palette[Math.abs(h) % palette.length]
}
</script>

<style scoped>
.ci-panel {
  display: flex;
  flex-direction: column;
  gap: var(--g-space-5);
}

/* ① 顶部结构条 */
.ci-summary-head {
  display: flex;
  align-items: center;
  gap: var(--g-space-6);
  flex-wrap: wrap;
}
.ci-total {
  display: flex;
  align-items: baseline;
  gap: 6px;
  flex-shrink: 0;
}
.ci-total__num {
  font-family: var(--r-serif, Georgia, serif);
  font-size: 40px;
  font-weight: 700;
  line-height: 1;
  color: var(--g-text-1);
  font-variant-numeric: lining-nums tabular-nums;
}
.ci-total__unit {
  font-size: var(--g-fs-xs);
  color: var(--g-text-3);
  letter-spacing: 0.04em;
}
.ci-struct {
  flex: 1;
  min-width: 220px;
}
.ci-struct__bar {
  display: flex;
  height: 12px;
  border-radius: var(--g-radius-pill);
  overflow: hidden;
  background: var(--g-border-light);
  box-shadow: inset 0 0 0 1px rgba(15, 23, 42, 0.04);
}
.ci-struct__seg {
  height: 100%;
  transition: width 0.9s cubic-bezier(0.4, 0, 0.2, 1);
}
.ci-struct__seg--owned {
  background: linear-gradient(90deg, var(--g-success, #0d9488), color-mix(in srgb, var(--g-success, #0d9488) 70%, #fff));
}
.ci-struct__seg--third {
  background: linear-gradient(90deg, color-mix(in srgb, var(--g-primary) 80%, #fff), color-mix(in srgb, var(--g-primary) 45%, #fff));
}
.ci-struct__legend {
  display: flex;
  gap: var(--g-space-4);
  margin-top: 6px;
}
.ci-legend {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  font-size: var(--g-fs-xs);
  color: var(--g-text-3);
}
.dot {
  width: 9px;
  height: 9px;
  border-radius: 50%;
  display: inline-block;
}
.dot--owned { background: var(--g-success, #0d9488); }
.dot--third { background: color-mix(in srgb, var(--g-primary) 60%, #fff); }

/* ② AI 总结 takeaway */
.ci-takeaway {
  display: flex;
  gap: var(--g-space-3);
  align-items: flex-start;
  padding: var(--g-space-3) var(--g-space-4);
  background: color-mix(in srgb, var(--r-gold, #c69a3f) 8%, var(--g-bg-card, #fff));
  border: 1px solid color-mix(in srgb, var(--r-gold, #c69a3f) 26%, transparent);
  border-left: 3px solid var(--r-gold, #c69a3f);
  border-radius: var(--g-radius-md);
}
.ci-takeaway__icon {
  color: var(--r-gold-deep, #9a7322);
  font-size: 16px;
  margin-top: 2px;
  flex-shrink: 0;
}
.ci-takeaway__text {
  margin: 0;
  font-size: var(--g-fs-sm);
  line-height: 1.6;
  color: var(--g-text-1);
}

/* ③ 域名榜 */
.ci-domains__title,
.ci-hints__title {
  font-size: var(--g-fs-xs);
  font-weight: 700;
  letter-spacing: 0.1em;
  color: var(--g-text-3);
  text-transform: uppercase;
  margin-bottom: var(--g-space-3);
}
.ci-domain-list {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: var(--g-space-4);
}
.ci-domain {
  padding-bottom: var(--g-space-4);
  border-bottom: 1px solid var(--g-border-light);
  animation: ci-rise 0.5s both;
  animation-delay: calc(var(--ci-i) * 60ms);
}
.ci-domain:last-child {
  border-bottom: none;
  padding-bottom: 0;
}
@keyframes ci-rise {
  from { opacity: 0; transform: translateY(6px); }
  to { opacity: 1; transform: translateY(0); }
}
.ci-domain__main {
  display: flex;
  align-items: center;
  gap: var(--g-space-3);
}
.ci-fav {
  width: 30px;
  height: 30px;
  border-radius: 8px;
  overflow: hidden;
  flex-shrink: 0;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  background: var(--g-bg-soft, #f1f5f9);
  border: 1px solid var(--g-border-light);
}
.ci-fav img {
  width: 18px;
  height: 18px;
  object-fit: contain;
}
.ci-fav__letter {
  width: 100%;
  height: 100%;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: #fff;
  font-weight: 700;
  font-size: 14px;
}
.ci-domain__id {
  flex: 1;
  min-width: 0;
}
.ci-domain__name {
  font-weight: var(--g-fw-medium, 600);
  font-size: var(--g-fs-sm);
  color: var(--g-text-1);
  display: flex;
  align-items: center;
  gap: 6px;
}
.ci-owned-tag {
  font-size: 10px !important;
  line-height: 1.4 !important;
  padding: 0 5px !important;
  margin: 0 !important;
  border-radius: 4px !important;
}
.ci-domain__host {
  font-family: var(--g-font-mono, monospace);
  font-size: 11px;
  color: var(--g-text-4, #94a3b8);
  margin-top: 1px;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.ci-domain__metric {
  text-align: right;
  flex-shrink: 0;
}
.ci-share {
  display: block;
  font-weight: 700;
  font-size: var(--g-fs-md, 15px);
  color: var(--g-primary);
  font-variant-numeric: tabular-nums;
}
.ci-count {
  font-size: 11px;
  color: var(--g-text-4, #94a3b8);
}
.ci-bar {
  height: 6px;
  border-radius: var(--g-radius-pill);
  background: var(--g-border-light);
  margin: 8px 0 6px;
  overflow: hidden;
}
.ci-bar__fill {
  height: 100%;
  border-radius: var(--g-radius-pill);
  background: linear-gradient(90deg, var(--g-primary), color-mix(in srgb, var(--g-primary) 55%, #fff));
  transition: width 0.9s cubic-bezier(0.4, 0, 0.2, 1);
}
.ci-bar__fill--owned {
  background: linear-gradient(90deg, var(--g-success, #0d9488), color-mix(in srgb, var(--g-success, #0d9488) 60%, #fff));
}
.ci-domain__foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--g-space-3);
  flex-wrap: wrap;
}
.ci-plats {
  display: flex;
  gap: 5px;
  flex-wrap: wrap;
}
.ci-plat-chip {
  font-size: 11px;
  color: var(--g-text-3);
  background: var(--g-bg-soft, #f1f5f9);
  border: 1px solid var(--g-border-light);
  border-radius: var(--g-radius-pill);
  padding: 1px 8px;
}
.ci-plat-chip--more { color: var(--g-text-4, #94a3b8); }
.ci-expand {
  border: none;
  background: none;
  cursor: pointer;
  font-size: var(--g-fs-xs);
  color: var(--g-primary);
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 0;
}
.ci-expand:hover { text-decoration: underline; }
.ci-expand__chev {
  font-size: 10px;
  transition: transform 0.25s ease;
}
.ci-expand__chev.is-open { transform: rotate(180deg); }

.ci-samples {
  list-style: none;
  margin: 10px 0 0;
  padding: 10px var(--g-space-3);
  background: var(--g-bg-soft, #f8fafc);
  border-radius: var(--g-radius-md);
  display: flex;
  flex-direction: column;
  gap: 7px;
}
.ci-sample {
  display: flex;
  align-items: baseline;
  gap: 7px;
  font-size: var(--g-fs-sm);
  min-width: 0;
}
.ci-sample__icon {
  color: var(--g-text-4, #94a3b8);
  font-size: 12px;
  flex-shrink: 0;
}
.ci-sample__link {
  color: var(--g-text-2, #334155);
  word-break: break-all;
}
.ci-sample__link:hover { color: var(--g-primary); text-decoration: underline; }

.ci-collapse-enter-active,
.ci-collapse-leave-active {
  transition: opacity 0.25s ease, max-height 0.3s ease;
  overflow: hidden;
  max-height: 400px;
}
.ci-collapse-enter-from,
.ci-collapse-leave-to {
  opacity: 0;
  max-height: 0;
}

/* ④ 行动提示 */
.ci-hints {
  padding-top: var(--g-space-4);
  border-top: 1px dashed var(--g-border);
}
.ci-hint-list {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: var(--g-space-3);
}
.ci-hint {
  display: flex;
  align-items: flex-start;
  gap: var(--g-space-2);
  font-size: var(--g-fs-sm);
  line-height: 1.6;
  color: var(--g-text-1);
}
.ci-hint__bullet {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--r-gold, #c69a3f);
  margin-top: 8px;
  flex-shrink: 0;
}
.ci-hint__text { flex: 1; }
.ci-hint__cta {
  padding: 0 !important;
  height: auto !important;
  flex-shrink: 0;
  font-size: var(--g-fs-sm) !important;
}

@media (max-width: 640px) {
  .ci-summary-head { gap: var(--g-space-3); }
  .ci-total__num { font-size: 32px; }
}
@media (prefers-reduced-motion: reduce) {
  .ci-domain,
  .ci-struct__seg,
  .ci-bar__fill,
  .ci-expand__chev { animation: none !important; transition: none !important; }
}
</style>
