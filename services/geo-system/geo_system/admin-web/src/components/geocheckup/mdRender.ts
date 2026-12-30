// 体检报告的轻量渲染工具:品牌名高亮 + 极简 markdown → HTML。
// 全程先转义再拼装,杜绝把 AI 回答里的原始 HTML 注入页面。
// (思路对齐 sale 版 GeoAnalysis.vue 的 renderMd/splitWithHighlight;
//  提及与否的权威判定在后端,这里的高亮只是视觉辅助,用简版品牌针即可。)

function escapeHtml(s: string): string {
  return s
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;')
}

// 简版品牌针:原名 + 去括号注记 + 去常见组织/品类后缀(≥2 字才算针)。
export function brandNeedles(brand: string): string[] {
  const name = (brand || '').trim()
  if (!name) return []
  const set = new Set<string>()
  const add = (s: string) => {
    const v = s.trim()
    if (v.length >= 2) set.add(v)
  }
  add(name)
  const noParen = name.replace(/[（(][^）)]*[）)]/g, '')
  add(noParen)
  const tail = noParen.replace(
    /(股份有限公司|有限责任公司|有限公司|集团|公司|旗舰店|专卖店|工作室|事务所|科技|网络科技|传媒|餐厅|饭店|烧烤|火锅|奶茶|医院|诊所|门诊|学校|培训|教育|酒店|民宿|超市|商行|商贸|贸易)$/,
    '',
  )
  add(tail)
  return Array.from(set)
}

/** 把纯文本转义并将品牌名包 <mark class="gc-hl">(按命中区间合并,不嵌套不丢字)。 */
export function highlightBrand(text: string, brand: string): string {
  if (!text) return ''
  const needles = brandNeedles(brand)
  if (!needles.length) return escapeHtml(text)
  type Hit = { start: number; end: number }
  const hits: Hit[] = []
  for (const n of needles) {
    let from = 0
    while (from < text.length) {
      const idx = text.indexOf(n, from)
      if (idx < 0) break
      hits.push({ start: idx, end: idx + n.length })
      from = idx + n.length
    }
  }
  if (!hits.length) return escapeHtml(text)
  hits.sort((a, b) => a.start - b.start)
  const merged: Hit[] = []
  for (const h of hits) {
    const last = merged[merged.length - 1]
    if (last && h.start <= last.end) last.end = Math.max(last.end, h.end)
    else merged.push({ ...h })
  }
  let out = ''
  let cursor = 0
  for (const h of merged) {
    if (h.start > cursor) out += escapeHtml(text.slice(cursor, h.start))
    out += `<mark class="gc-hl">${escapeHtml(text.slice(h.start, h.end))}</mark>`
    cursor = h.end
  }
  if (cursor < text.length) out += escapeHtml(text.slice(cursor))
  return out
}

/** 多行纯文本 → 高亮后的 <p> 段落序列(AI 回答正文展示用,不解析 markdown)。 */
export function highlightBrandBlocks(text: string, brand: string): string {
  if (!text) return ''
  return text
    .split(/\r?\n/)
    .map((l) => l.trim())
    .filter((l) => l)
    .map((l) => `<p>${highlightBrand(l, brand)}</p>`)
    .join('')
}

/** 行内 markdown:**粗体**;其余转义 + 品牌高亮。 */
function inlineMd(line: string, brand: string): string {
  let out = ''
  let rest = line
  for (;;) {
    const start = rest.indexOf('**')
    if (start < 0) {
      out += highlightBrand(rest, brand)
      break
    }
    const end = rest.indexOf('**', start + 2)
    if (end < 0) {
      out += highlightBrand(rest, brand)
      break
    }
    out += highlightBrand(rest.slice(0, start), brand)
    out += `<strong>${highlightBrand(rest.slice(start + 2, end), brand)}</strong>`
    rest = rest.slice(end + 2)
  }
  return out
}

/** 极简 markdown → HTML:#标题 / - 无序 / 1. 有序 / **粗体** / 段落;全转义+品牌高亮。 */
export function renderMd(md: string, brand: string): string {
  if (!md || !md.trim()) return ''
  let out = ''
  let inUl = false
  let inOl = false
  const closeList = () => {
    if (inUl) {
      out += '</ul>'
      inUl = false
    }
    if (inOl) {
      out += '</ol>'
      inOl = false
    }
  }
  for (const raw of md.split(/\r?\n/)) {
    const line = raw.trim()
    if (!line) {
      closeList()
      continue
    }
    const h = /^(#{1,6})\s+(.+)$/.exec(line)
    if (h) {
      closeList()
      const tag = h[1].length <= 2 ? 'h4' : 'h5'
      out += `<${tag}>${inlineMd(h[2], brand)}</${tag}>`
      continue
    }
    const ul = /^[-*]\s+(.+)$/.exec(line)
    if (ul) {
      if (inOl) {
        out += '</ol>'
        inOl = false
      }
      if (!inUl) {
        out += '<ul>'
        inUl = true
      }
      out += `<li>${inlineMd(ul[1], brand)}</li>`
      continue
    }
    const ol = /^\d+[.、)]\s*(.+)$/.exec(line)
    if (ol) {
      if (inUl) {
        out += '</ul>'
        inUl = false
      }
      if (!inOl) {
        out += '<ol>'
        inOl = true
      }
      out += `<li>${inlineMd(ol[1], brand)}</li>`
      continue
    }
    closeList()
    out += `<p>${inlineMd(line, brand)}</p>`
  }
  closeList()
  return out
}
