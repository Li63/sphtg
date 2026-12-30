import http from './client'

export interface LatestRelease {
  available: boolean
  version?: string
  size_bytes?: number
  sha256?: string
  target?: string
  changelog?: string // 对外更新内容(平台打包时填写),下载页展示本版更新了什么
  download_url?: string
}

export const nodeApi = {
  latestRelease() {
    return http.get<LatestRelease>('/api/v1/agent/node/release/latest')
  },
  downloadUrl(version: string) {
    return `/api/v1/agent/node/release/${encodeURIComponent(version)}/download`
  },
}
