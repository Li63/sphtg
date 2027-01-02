/** Original Canvas renderer shared by live preview, thumbnails and 1080px exports. */
export type GraphicTheme = 'warm_cafe' | 'red_promo' | 'clean_editorial' | 'dark_luxury'
export type AspectRatio = '3:4' | '1:1'
export interface GraphicPage {
  id: string; layout: 'cover' | 'cards' | 'comparison' | 'cta'
  title: string; subtitle: string; bullets: string[]; footer: string
  bg_color: string; accent_color: string; text_color: string
  image_url: string; image_asset_id: number | null
  title_size?: number; body_size?: number; text_align?: CanvasTextAlign
  title_pos?: { x: number; y: number } | null
  body_pos?: { x: number; y: number } | null
}
export interface GraphicDraft {
  aspect_ratio: AspectRatio; theme: GraphicTheme; pages: GraphicPage[]; exported_asset_ids: number[]
}
export const themes: Record<GraphicTheme, { name: string; bg: string; accent: string; ink: string }> = {
  warm_cafe: { name: '暖金咖啡', bg: '#F6EFE3', accent: '#925B29', ink: '#30251E' },
  red_promo: { name: '爆款大促红', bg: '#FFF3EF', accent: '#BD242A', ink: '#3D1719' },
  clean_editorial: { name: '杂志极简白', bg: '#FFFFFF', accent: '#245C51', ink: '#192523' },
  dark_luxury: { name: '高定黑金', bg: '#171A20', accent: '#DEC086', ink: '#FAF4E8' },
}
export const layouts = { cover: '封面大图', cards: '干货卡片', comparison: '卖点对比', cta: '行动转化' }
export function createPage(theme: GraphicTheme): GraphicPage {
  const palette = themes[theme]
  return { id: crypto.randomUUID(), layout: 'cards', title: '写下这一页的重点', subtitle: '用真实细节，把产品讲清楚',
    bullets: ['补充顾客关心的一个细节'], footer: '欢迎到店咨询', bg_color: palette.bg, accent_color: palette.accent,
    text_color: palette.ink, image_url: '', image_asset_id: null, title_size: 76, body_size: 36, text_align: 'left' }
}

const imageCache = new Map<string, Promise<HTMLImageElement>>()
function loadImage(url: string): Promise<HTMLImageElement> {
  if (!imageCache.has(url)) {
    const pending = new Promise<HTMLImageElement>((resolve, reject) => {
      const image = new Image()
      image.crossOrigin = 'anonymous'
      image.onload = () => resolve(image)
      image.onerror = () => { imageCache.delete(url); reject(new Error('配图加载失败，请从素材库重新选择图片')) }
      image.src = url
    })
    imageCache.set(url, pending)
    if (imageCache.size > 24) imageCache.delete(imageCache.keys().next().value!)
  }
  return imageCache.get(url)!
}

function wrap(ctx: CanvasRenderingContext2D, text: string, width: number): string[] {
  const lines: string[] = []
  for (const paragraph of text.split('\n')) {
    let line = ''
    for (const char of Array.from(paragraph)) {
      if (line && ctx.measureText(line + char).width > width) { lines.push(line); line = char }
      else line += char
    }
    lines.push(line)
  }
  return lines
}

function textBox(ctx: CanvasRenderingContext2D, text: string, x: number, y: number, w: number, h: number,
  size: number, color: string, align: CanvasTextAlign = 'left', bold = false) {
  if (!text) return
  if (w <= 0 || h <= 0) throw new Error('文字超出页面，请减少要点或新增一页')
  let lines: string[] = []
  let fontSize = size
  do {
    ctx.font = `${bold ? 700 : 400} ${fontSize}px "Microsoft YaHei", "PingFang SC", sans-serif`
    lines = wrap(ctx, text, w)
    if (lines.length * fontSize * 1.35 <= h || fontSize <= 16) break
    fontSize -= 1
  } while (fontSize > 0)
  if (lines.length * fontSize * 1.35 > h) throw new Error('文字超出页面，请缩短文案、减少要点或新增一页')
  ctx.save(); ctx.beginPath(); ctx.rect(x, y, w, h); ctx.clip()
  ctx.fillStyle = color; ctx.textAlign = align; ctx.textBaseline = 'top'
  const tx = align === 'center' ? x + w / 2 : align === 'right' ? x + w : x
  lines.forEach((line, i) => ctx.fillText(line, tx, y + i * fontSize * 1.35))
  ctx.restore()
}

function photograph(ctx: CanvasRenderingContext2D, image: HTMLImageElement, x: number, y: number, w: number, h: number) {
  const iw = image.naturalWidth || image.width, ih = image.naturalHeight || image.height
  const scale = Math.max(w / iw, h / ih)
  const sw = w / scale, sh = h / scale
  ctx.drawImage(image, (iw - sw) / 2, (ih - sh) / 2, sw, sh, x, y, w, h)
}

export async function renderPage(page: GraphicPage, ratio: AspectRatio): Promise<HTMLCanvasElement> {
  await document.fonts?.ready
  const image = page.image_url ? await loadImage(page.image_url) : null
  const canvas = document.createElement('canvas')
  canvas.width = 1080; canvas.height = ratio === '3:4' ? 1440 : 1080
  const ctx = canvas.getContext('2d')
  if (!ctx) throw new Error('当前浏览器无法创建画布，请更换现代浏览器')
  const h = canvas.height, padding = 64, width = 952
  ctx.fillStyle = page.bg_color; ctx.fillRect(0, 0, 1080, h)
  ctx.fillStyle = page.accent_color; ctx.fillRect(padding, 52, 72, 8)
  const align = page.text_align || 'left'
  const tx = Math.min(600, Math.max(32, page.title_pos?.x ?? padding))
  const ty = Math.min(h - 500, Math.max(80, page.title_pos?.y ?? 104))
  const titleHeight = page.layout === 'cover' ? 230 : 200
  textBox(ctx, page.title, tx, ty, 1080 - tx - padding, titleHeight, page.title_size || 76, page.text_color, align, true)
  textBox(ctx, page.subtitle, padding, ty + titleHeight + 12, width, 110, 32, page.text_color, align)
  const top = ty + titleHeight + 140
  const count = page.bullets.length
  const columns = page.layout === 'comparison' || count > 4 ? 2 : 1
  const rows = Math.max(1, Math.ceil(count / columns))
  const minBody = rows * 68 + (rows - 1) * 16
  let bodyTop = top, bodyBottom = h - 170
  if (image) {
    if (page.layout === 'cover') {
      const photoHeight = Math.max(60, Math.min(h * .36, bodyBottom - top - minBody - 24))
      photograph(ctx, image, padding, bodyBottom - photoHeight, width, photoHeight)
      bodyBottom -= photoHeight + 24
    } else {
      const photoHeight = Math.min(h * .22, bodyBottom - top - minBody - 24)
      photograph(ctx, image, padding, top, width, Math.max(80, photoHeight))
      bodyTop += Math.max(80, photoHeight) + 24
    }
  }
  const bx = Math.min(400, Math.max(32, page.body_pos?.x ?? padding))
  const by = Math.min(bodyBottom - 80, Math.max(80, page.body_pos?.y ?? bodyTop))
  const bw = 1080 - bx - padding, bh = Math.max(80, bodyBottom - by)
  const gap = 16, cellWidth = (bw - (columns - 1) * gap) / columns
  const cellHeight = (bh - (rows - 1) * gap) / rows
  page.bullets.forEach((line, i) => {
    const x = bx + (i % columns) * (cellWidth + gap), y = by + Math.floor(i / columns) * (cellHeight + gap)
    ctx.save(); ctx.globalAlpha = .09; ctx.fillStyle = page.accent_color
    ctx.fillRect(x, y, cellWidth, cellHeight); ctx.restore()
    textBox(ctx, `${i + 1}`.padStart(2, '0'), x + 20, y + 15, 52, Math.min(48, cellHeight - 10), 25, page.accent_color, 'left', true)
    textBox(ctx, line, x + 82, y + 15, cellWidth - 102, cellHeight - 28, page.body_size || 36, page.text_color, align)
  })
  if (page.layout === 'cta') {
    ctx.strokeStyle = page.accent_color; ctx.lineWidth = 2
    ctx.strokeRect(padding - 12, 80, width + 24, h - 218)
  }
  ctx.fillStyle = page.accent_color; ctx.fillRect(0, h - 124, 1080, 124)
  // Palette accents can be customized; calculate a readable footer ink.
  const channels = page.accent_color.match(/[a-f\d]{2}/gi)!.map(v => parseInt(v, 16) / 255)
  const linear = channels.map(v => v <= .04045 ? v / 12.92 : ((v + .055) / 1.055) ** 2.4)
  const luminance = .2126 * linear[0] + .7152 * linear[1] + .0722 * linear[2]
  textBox(ctx, page.footer, padding, h - 94, width, 76, 30, luminance > .179 ? '#111111' : '#FFFFFF', 'center', true)
  return canvas
}
