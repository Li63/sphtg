import { defineConfig, presetUno, presetAttributify, presetIcons } from 'unocss'
import { icons as mdiIcons } from '@iconify-json/mdi'

export default defineConfig({
  presets: [
    presetUno(),
    presetAttributify(),
    presetIcons({
      scale: 1.1,
      warn: true,
      collections: { mdi: () => mdiIcons },
    }),
  ],
  theme: {
    colors: {
      brand: {
        50: '#eef5ff',
        100: '#d9e7ff',
        500: '#3b82f6',
        600: '#2563eb',
        700: '#1d4ed8',
      },
    },
  },
  shortcuts: {
    'flex-center': 'flex items-center justify-center',
    'flex-between': 'flex items-center justify-between',
    'card': 'bg-white rounded-lg shadow-sm p-4',
  },
})
