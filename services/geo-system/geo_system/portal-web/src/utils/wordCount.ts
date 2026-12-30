// 生成字数（单一目标值）前端工具。
//
// 后端 word_count_range 既接受「单一目标字数」也接受「min-max 区间」字符串，会统一规整为
// 合法区间并对单值按 ±10% 派生（见 server generation.normalizeWordCountRange）。因此前端
// 只需收集用户输入的单一目标字数，以字符串形式塞进 word_count_range 即可，无需自己拼区间。
//
// 边界与后端 minWordCount/maxWordCount 保持一致。

export const DEFAULT_WORD_COUNT = 1800
export const MIN_WORD_COUNT = 200
// 上限 30000(3万字):正文始终只调用模型一次,max_tokens 按目标上限留足完整收尾容量。
export const MAX_WORD_COUNT = 30000

/** 把任意数字钳制到合法字数范围并取整；非数字回落默认值。 */
export function clampWordCount(n: number): number {
  if (!Number.isFinite(n)) return DEFAULT_WORD_COUNT
  return Math.min(MAX_WORD_COUNT, Math.max(MIN_WORD_COUNT, Math.round(n)))
}

// ── 最终 Markdown 计费档位估算 ──────────────────────────────────────────
export const BILLING_UNIT_CHARS = 5000

/**
 * 按目标字数上限估算计费档位。最终以后端成稿 Markdown 非空白字符数为准，
 * 因 Markdown 语法也计费，实际档位可能比这里的预估多一档。
 */
export function estimateBillingUnits(target?: number | null): number {
  if (!target || !Number.isFinite(target)) return 1
  const hi = clampWordCount(Math.floor((clampWordCount(target) * 11) / 10))
  return Math.max(1, Math.ceil(hi / BILLING_UNIT_CHARS))
}

/**
 * 把 word_count_range 字符串解析成「单一目标字数」用于输入框回填：
 *   "1800"       → 1800
 *   "1500-2000"  → 1750（取中值，兼容老预设 / 自动模板里已存的区间）
 *   空 / 非法     → undefined
 */
export function parseWordCountTarget(raw?: string | null): number | undefined {
  const s = (raw ?? '').trim()
  if (!s) return undefined
  const norm = s.replace(/[～~–—－]/g, '-')
  const m = norm.match(/^(\d+)\s*-\s*(\d+)$/)
  if (m) {
    const lo = Number(m[1])
    const hi = Number(m[2])
    if (lo > 0 && hi > 0) return Math.round((lo + hi) / 2)
  }
  if (/^\d+$/.test(norm)) {
    const n = Number(norm)
    if (n > 0) return n
  }
  return undefined
}

/** 单一目标字数 → 提交给后端的 word_count_range 字符串（单值，后端再 ±10% 派生区间）。空值回落空串=用后端默认。 */
export function wordCountToApi(n?: number | null): string {
  if (!n || !Number.isFinite(n)) return ''
  return String(clampWordCount(n))
}

// ── 按租户隔离的「上次输入字数」本地记忆（单篇 / 批量生成共用一个习惯值）──
// 仅浏览器本地：换设备/换浏览器不保留；key 拼接 tenant_id 防同机多账号串号。
const LS_WORD_COUNT = 'geo:portal:article-word-count'

function lsKey(tenantId?: number | null): string {
  return `${LS_WORD_COUNT}:${tenantId ?? 'anon'}`
}

/** 读取该租户上次输入的字数；无记录 / 非法回落 DEFAULT_WORD_COUNT。 */
export function loadLastWordCount(tenantId?: number | null): number {
  try {
    const v = Number(localStorage.getItem(lsKey(tenantId)))
    if (Number.isFinite(v) && v >= MIN_WORD_COUNT && v <= MAX_WORD_COUNT) return v
  } catch { /* ignore */ }
  return DEFAULT_WORD_COUNT
}

/** 记住该租户本次输入的字数（提交时调用）。 */
export function saveLastWordCount(tenantId: number | null | undefined, n?: number | null) {
  if (!n || !Number.isFinite(n)) return
  try {
    localStorage.setItem(lsKey(tenantId), String(clampWordCount(n)))
  } catch { /* ignore */ }
}
