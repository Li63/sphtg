export interface MatrixMenuItem {
  key: string
  label: string
  route: string
}

export interface MatrixMenuOptions {
  canManage: boolean
  canViewMediaSquare: boolean
  selfmediaEnabled?: number | null
  customSiteEnabled?: number | null
  stationGroupEnabled?: boolean | null
}

/**
 * 构建「04 内容发布」分组下的可见子菜单。
 * 企业端普通用户（org_user，即 canManage=false）不展示「发布记录」等管理类菜单。
 */
export function buildMatrixMenuChildren(options: MatrixMenuOptions): MatrixMenuItem[] {
  return [
    ...(options.canViewMediaSquare
      ? [{ key: '/media-square', label: '媒体投放', route: '/media-square' }]
      : []),
    ...(options.canManage
      ? [{ key: '/media-orders', label: '发布记录', route: '/media-orders' }]
      : []),
    // 自媒体发文:仅在 selfmedia_enabled=1 时出现(直达 URL 仍由页面内门禁兜底)
    ...(options.selfmediaEnabled === 1
      ? [{ key: '/selfmedia-accounts', label: '自媒体账号', route: '/selfmedia-accounts' }]
      : []),
    // 自定义站点:仅在 custom_site_enabled=1 时出现(发客户自有网站,迁移0169)
    ...(options.canManage && options.customSiteEnabled === 1
      ? [{ key: '/custom-sites', label: '网站发布', route: '/custom-sites' }]
      : []),
    // 站群发布:仅在 station_group_enabled=true(已被分配站群 ∧ 级联闸通过)时出现;
    // 未分配的企业不显示(直达 URL 仍由后端 Gate + 页面空态兜底,迁移0167)。
    ...(options.canManage && options.stationGroupEnabled
      ? [{ key: '/station-group', label: '站群发布', route: '/station-group' }]
      : []),
    ...(options.canManage
      ? [{ key: '/automation-templates', label: '自动发布', route: '/automation-templates' }]
      : []),
  ]
}
