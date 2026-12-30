import { defineStore } from 'pinia'
import { ref, watch } from 'vue'

const LS_TONE = 'geo:ui:tone'

export type ThemeTone = 'sand' | 'mist' | 'sage' | 'lilac' | 'cloud'

export const THEME_TONES: ReadonlyArray<{ value: ThemeTone; label: string; color: string }> = [
  { value: 'sand', label: '暖砂', color: '#f8f5ee' },
  { value: 'mist', label: '雾蓝', color: '#f0f5f7' },
  { value: 'sage', label: '鼠尾草', color: '#f2f4ec' },
  { value: 'lilac', label: '柔紫', color: '#f5f2f7' },
  { value: 'cloud', label: '云灰', color: '#f2f3f3' },
]

const THEME_TONE_VALUES = new Set<ThemeTone>(THEME_TONES.map((item) => item.value))

export const useUiStore = defineStore('ui', () => {
  const tone = ref<ThemeTone>(loadTone())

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

  watch(tone, (value) => {
    applyTone(value)
    try { localStorage.setItem(LS_TONE, value) } catch { /* device preference can stay in memory */ }
  })

  function setTone(value: ThemeTone) {
    if (THEME_TONE_VALUES.has(value)) tone.value = value
  }

  return { tone, setTone }
})
