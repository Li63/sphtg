import http from './client'

export interface StatusResp {
  installed: boolean
  version: string
  build_tag: string
  server_mode: string
  go_version: string
  writeable_ok: boolean
  config_path: string
  lock_path: string
  is_node: boolean
}

export interface DBTestReq {
  host: string
  port: number
  user: string
  password: string
  database: string
}

export interface DBTestResp {
  ok: boolean
  version?: string
  compatibility?: string // best / good / warning
  note?: string
  error?: string
}

export interface RedisTestReq {
  addr: string
  password: string
  db: number
}

export interface RedisTestResp {
  ok: boolean
  version?: string
  error?: string
}

export interface AdminReq {
  username: string
  email: string
  password: string
  display_name: string
}

export interface SiteReq {
  url: string
  name: string
}

export interface RunReq {
  database: DBTestReq
  redis: RedisTestReq
  admin: AdminReq
  site: SiteReq
  license_key?: string
}

export interface RunResp {
  ok: boolean
  steps: string[]
  super_admin_id?: number
  config_path?: string
  lock_path?: string
  will_auto_restart?: boolean
  next_step_message?: string
}

// ─── 节点 → 独立中心 升级 ───────────────────────────────────────────────────

export interface ConvertProbe {
  existing_install: boolean
  enterprise_count: number
  agent_ids: number[] | null
  encrypted_templates: number
  has_cipher_sample: boolean
  migration_version: number
  migration_dirty: boolean
}

export interface ConvertProbeResp {
  ok: boolean
  error?: string
  probe: ConvertProbe
}

export interface ConvertRunReq {
  database: DBTestReq
  redis: RedisTestReq
  site: SiteReq
  master_key: string
  agent_ids?: number[]
  force_master_key?: boolean
}

export const installApi = {
  status() {
    return http.get<StatusResp>('/api/v1/install/status')
  },
  testDB(req: DBTestReq) {
    return http.post<DBTestResp>('/api/v1/install/db/test', req)
  },
  testRedis(req: RedisTestReq) {
    return http.post<RedisTestResp>('/api/v1/install/redis/test', req)
  },
  run(req: RunReq) {
    return http.post<RunResp>('/api/v1/install/run', req)
  },
  convertProbe(req: DBTestReq) {
    return http.post<ConvertProbeResp>('/api/v1/install/convert/probe', req)
  },
  convertRun(req: ConvertRunReq) {
    return http.post<RunResp>('/api/v1/install/convert/run', req)
  },
}
