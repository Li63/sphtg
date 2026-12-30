import { defineConfig, presetUno, presetAttributify, presetIcons } from 'unocss'
import { icons as mdiIcons } from '@iconify-json/mdi'

export default defineConfig({
  presets: [
    presetUno(),
    presetAttributify(),
    presetIcons({ scale: 1.1, warn: true, collections: { mdi: () => mdiIcons } }),
  ],
  shortcuts: {
    'flex-center': 'flex items-center justify-center',
    'flex-between': 'flex items-center justify-between',
  },
})
