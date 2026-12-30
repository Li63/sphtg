import { fileURLToPath, URL } from 'node:url'
import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'
import UnoCSS from 'unocss/vite'

export default defineConfig({
  plugins: [vue(), UnoCSS()],
  resolve: {
    alias: { '@': fileURLToPath(new URL('./src', import.meta.url)) },
  },
  server: {
    port: 5174,
    proxy: {
      '/api': {
        target: 'http://localhost:8200',
        changeOrigin: true,
        cookieDomainRewrite: 'localhost',
        // ws:true 让 vite 把 /api/.../viewer 这种 WebSocket 升级请求也代理给 server。
        // 不开 dev 模式下 MetricInteractiveBrowser 连不上 — 浏览器直接连 5174 拿不到 ws 应答。
        ws: true,
      },
      '/article-share': {
        target: 'http://localhost:8200',
        changeOrigin: true,
      },
      '/mcp': {
        target: 'http://localhost:8200',
        changeOrigin: true,
      },
    },
  },
  base: '/portal/',
  build: {
    outDir: 'dist',
    emptyOutDir: true,
    sourcemap: false,
    // 关掉自动 chunk 拆分:把所有依赖+所有视图都打进一个 index.js。
    // 升级时浏览器只可能拿到全新的 index.js 或全旧的,不会出现"主 bundle 新、chunk 旧"
    // 这种中间态导致 dynamic import 失败。
    rollupOptions: {
      output: {
        manualChunks: undefined,
        inlineDynamicImports: true,
      },
    },
    chunkSizeWarningLimit: 4000,
  },
})
