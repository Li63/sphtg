import http from './client'

// 独立部署数据迁移(节点侧):node 超管从中心拉取本代理名下企业数据并导入本地库。
// 对应后端 handlers.MigrationNodeHandler(仅 node 模式注册的 /api/v1/admin/migration/*)。

export interface MigratableTenant {
  id: number
  name: string
}

export interface TableImportStat {
  name: string
  expected: number
  inserted: number
}

// 与后端 migration.ImportResult 对齐。
export interface ImportResult {
  tenants: MigratableTenant[]
  tables: TableImportStat[]
  storage_expected: number
  storage_written: number
  warnings: string[]
}

export const migrationApi = {
  // 列本代理名下、尚未迁出的可迁企业(经中心)。
  listTenants() {
    return http.get<MigratableTenant[]>('/api/v1/admin/migration/tenants')
  },
  // 拉取 + 导入选中企业,完成后中心标记迁出。可能较慢(大企业),前端需长 loading。
  importTenants(tenantIds: number[]) {
    return http.post<ImportResult>('/api/v1/admin/migration/import', { tenant_ids: tenantIds })
  },
}
