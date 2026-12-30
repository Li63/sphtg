import http from './client'

export interface SettingItem {
  category: string
  category_label: string // 分类中文名(标签页标题);后端 systemsettings.CategoryLabel
  category_order: number // 分类展示顺序(越小越靠前)
  key: string
  label: string // 字段中文展示名;空则回退显示 key
  type: 'string' | 'int' | 'bool'
  default: string
  value: string
  description: string
  secret?: boolean // 敏感值(如打码 token):value 不回显,渲染为密码框
  has_value?: boolean // secret 项当前是否已配置(用于占位提示"已配置,留空不改")
}

export const settingsApi = {
  list() {
    return http.get<{ items: SettingItem[] }>('/api/v1/admin/settings')
  },
  save(items: { category: string; key: string; value: string }[]) {
    return http.put<{ ok: boolean; count: number }>('/api/v1/admin/settings', { items })
  },
  // 安全上传平台 Logo,返回可写回 site_logo_url 的 URL(节点本地 admin 同一端点自动可用)。
  uploadLogo(form: FormData) {
    return http.post<{ url: string }>('/api/v1/admin/branding/logo', form, {
      headers: { 'Content-Type': 'multipart/form-data' },
    })
  },
}
