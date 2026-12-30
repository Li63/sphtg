import { defineStore } from 'pinia'
import { ref, watch } from 'vue'

const LS_DENSITY = 'geo:ui:density'
const LS_TONE = 'geo:ui:tone'

export type Density = 'comfortable' | 'compact'
export type ThemeTone = 'sand' | 'mist' | 'sage' | 'lilac' | 'cloud'

export const THEME_TONES: ReadonlyArray<{ value: ThemeTone; label: string; color: string }> = [
  { value: 'sand', label: '暖砂', color: '#f8f5ee' },
  { value: 'mist', label: '雾蓝', color: '#f0f5f7' },
  { value: 'sage', label: '鼠尾草', color: '#f2f4ec' },
  { value: 'lilac', label: '柔紫', color: '#f5f2f7' },
  { value: 'cloud', label: '云灰', color: '#f2f3f3' },
]

const THEME_TONE_VALUES = new Set<ThemeTone>(THEME_TONES.map((item) => item.value))

/**
 * UI 偏好(密度、未来可放主题等)。
 *
 * 密度通过给 <body> 加 .compact 类生效——antd 表格的 .compact CSS 已在
 * tokens.css 就位,这里只切换 className 即可。
 * 持久化到 localStorage,刷新保留。
 */
export const useUiStore = defineStore('ui', () => {
  const density = ref<Density>(load())
  const tone = ref<ThemeTone>(loadTone())

  function load(): Density {
    try {
      const v = localStorage.getItem(LS_DENSITY)
      return v === 'compact' ? 'compact' : 'comfortable'
    } catch {
      return 'comfortable'
    }
  }

  function apply(v: Density) {
    if (typeof document !== 'undefined') {
      document.body.classList.toggle('compact', v === 'compact')
    }
  }
  apply(density.value)

  function loadTone(): ThemeTone {
    try {
      const value = localStorage.getItem(LS_TONE) as ThemeTone | null
      return value && THEME_TONE_VALUES.has(value) ? value : 'sand'
    } catch {
      return 'sand'
    }
  }

  function applyTone(value: ThemeTone) {
    if (typeof document !== 'undefined') document.documentElement.dataset.tone = value
  }
  applyTone(tone.value)

  watch(density, (v) => {
    apply(v)
    try { localStorage.setItem(LS_DENSITY, v) } catch { /* ignore */ }
  })

  watch(tone, (value) => {
    applyTone(value)
    try { localStorage.setItem(LS_TONE, value) } catch { /* device preference can stay in memory */ }
  })

  function toggle() {
    density.value = density.value === 'compact' ? 'comfortable' : 'compact'
  }

  function setTone(value: ThemeTone) {
    if (THEME_TONE_VALUES.has(value)) tone.value = value
  }

  return { density, toggle, tone, setTone }
})
