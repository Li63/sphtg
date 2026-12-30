import http from './client'

export interface StatusResp {
  installed: boolean
  version: string
  build_tag: string
}

export const installApi = {
  status() {
    return http.get<StatusResp>('/api/v1/install/status')
  },
}
