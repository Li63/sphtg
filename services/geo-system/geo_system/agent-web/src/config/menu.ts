import { markRaw, type Component } from 'vue'
import {
  DashboardOutlined,
  TeamOutlined,
  WalletOutlined,
  FundOutlined,
  SkinOutlined,
  CloudServerOutlined,
  UsergroupAddOutlined,
  AuditOutlined,
  BarChartOutlined,
  FileSearchOutlined,
  FileTextOutlined,
  ShoppingOutlined,
  ShopOutlined,
  NotificationOutlined,
  BookOutlined,
  FileProtectOutlined,
  SnippetsOutlined,
  GlobalOutlined,
} from '@ant-design/icons-vue'

// 代理控制台菜单单一数据源。新增页面只改这里 + 路由,避免菜单在 MainLayout 里硬编码漂移。
export interface AgentMenuItem {
  key: string
  label: string
  icon: Component
  // requiresNodeDeploy=true 的项,仅当超管为该代理开启 node_deploy_enabled 时显示。
  requiresNodeDeploy?: boolean
  // requiresGeoCheckup=true 的项,仅当超管为该代理授权 geo_checkup_enabled 时显示(迁移0158)。
  requiresGeoCheckup?: boolean
  // requiresStationGroup=true 的项,仅当超管为该代理授权 station_group_agent_enabled 时显示(迁移0166)。
  requiresStationGroup?: boolean
}

export const AGENT_MENU: AgentMenuItem[] = [
  { key: 'dashboard', label: '工作台', icon: markRaw(DashboardOutlined) },
  { key: 'customers', label: '企业管理', icon: markRaw(TeamOutlined) },
  { key: 'review', label: '审核中心', icon: markRaw(AuditOutlined) },
  { key: 'articles', label: '客户文章', icon: markRaw(FileTextOutlined) },
  { key: 'usage', label: '客户用量', icon: markRaw(BarChartOutlined) },
  // GEO 体检报告:给名下企业做严格版口碑测评(负面探针→三期定级+打法);默认不开放,超管逐代理授权。
  { key: 'geo-checkup', label: 'GEO体检报告', icon: markRaw(FileProtectOutlined), requiresGeoCheckup: true },
  // 站群运营:实例接入、企业分配、地域开站与任务诊断;默认不开放,超管逐代理授权(迁移0166)。
  { key: 'station-group', label: '站群运营', icon: markRaw(GlobalOutlined), requiresStationGroup: true },
  { key: 'pricing', label: '差价与收益', icon: markRaw(FundOutlined) },
  { key: 'media-pricing', label: '媒体价目', icon: markRaw(ShoppingOutlined) },
  { key: 'b2b-shop', label: 'B2B 店铺设置', icon: markRaw(ShopOutlined) },
  { key: 'wallet', label: '钱包', icon: markRaw(WalletOutlined) },
  { key: 'branding', label: '品牌与域名', icon: markRaw(SkinOutlined) },
  { key: 'team', label: '团队成员', icon: markRaw(UsergroupAddOutlined) },
  // 提示词模板中心(0160,对齐节点代理):自建模板给名下企业的模板中心用 + 平台模板只读浏览。
  { key: 'prompts', label: '提示词模板', icon: markRaw(SnippetsOutlined) },
  { key: 'announcements', label: '公告管理', icon: markRaw(NotificationOutlined) },
  // 商学院:运营内容下发(biz_school 公告)+ 代理公众号推送渠道,合并为一个模块。
  { key: 'biz-school', label: '商学院', icon: markRaw(BookOutlined) },
  { key: 'audit', label: '操作日志', icon: markRaw(FileSearchOutlined) },
  { key: 'deploy', label: '独立部署', icon: markRaw(CloudServerOutlined), requiresNodeDeploy: true },
]

// visibleMenu 按代理已获授权的能力位过滤出可见菜单(与后端门禁同口径,纯体验层隐藏)。
export function visibleMenu(
  nodeDeployEnabled: boolean,
  geoCheckupEnabled = false,
  stationGroupEnabled = false,
): AgentMenuItem[] {
  return AGENT_MENU.filter(
    (it) =>
      (!it.requiresNodeDeploy || nodeDeployEnabled) &&
      (!it.requiresGeoCheckup || geoCheckupEnabled) &&
      (!it.requiresStationGroup || stationGroupEnabled),
  )
}
