// 超管后台「菜单单一数据源」。
//
// 侧栏渲染、⌘K 全局搜索、面包屑、document.title 全部从这一份元数据派生,
// 杜绝过去「侧栏 v-if / ⌘K 静态表 / 路由 meta.title」三处文案与可见性各自漂移的问题。
//
// 中心/节点形态:centralOnly=仅中心可见,nodeOnly=仅独立节点可见,
// 取值与 stores/server.ts 的 CENTRAL_ONLY_KEYS / NODE_ONLY_KEYS 保持一致。
import { markRaw, type Component } from 'vue'
import {
  ApiOutlined,
  AuditOutlined,
  BankOutlined,
  BookOutlined,
  ChromeOutlined,
  CloudDownloadOutlined,
  CloudServerOutlined,
  DashboardOutlined,
  DollarOutlined,
  ExperimentOutlined,
  FileTextOutlined,
  FundOutlined,
  GlobalOutlined,
  HeartOutlined,
  NotificationOutlined,
  ReadOutlined,
  RobotOutlined,
  SendOutlined,
  SettingOutlined,
  ShopOutlined,
  TeamOutlined,
  WalletOutlined,
} from '@ant-design/icons-vue'

export interface MenuItem {
  /** 路由 name,同时作为菜单 key */
  key: string
  /** 唯一展示文案:侧栏、搜索、面包屑、标题统一用它 */
  label: string
  icon: Component
  /** 仅中心(主站)可见,独立节点构建隐藏 */
  centralOnly?: boolean
  /** 仅独立节点构建可见,中心隐藏 */
  nodeOnly?: boolean
}

export interface MenuGroup {
  group: string
  items: MenuItem[]
}

// 6 组结构(消灭旧版 4 个单项分组、把自动评测审核移回测效果组)。
export const MENU_GROUPS: MenuGroup[] = [
  {
    group: '控制台',
    items: [
      // 「代理钱包」= 本节点代理在中心的额度账户。独立节点最关心的入口,置于侧栏最顶部最显眼处。
      { key: 'node-account', label: '代理钱包', icon: markRaw(WalletOutlined), nodeOnly: true },
      { key: 'dashboard', label: '仪表盘', icon: markRaw(DashboardOutlined) },
      { key: 'sys-status', label: '系统状态', icon: markRaw(HeartOutlined) },
      { key: 'browser-engine', label: '浏览器引擎', icon: markRaw(ChromeOutlined) },
    ],
  },
  {
    group: '租户与账号',
    items: [
      { key: 'orgs', label: '企业管理', icon: markRaw(BankOutlined) },
      { key: 'agents', label: '代理管理', icon: markRaw(ShopOutlined), centralOnly: true },
      { key: 'users', label: '用户管理', icon: markRaw(TeamOutlined) },
    ],
  },
  {
    group: 'AI 与内容',
    items: [
      // AI Provider 中心专属:独立节点的模型一律由中心代理提供,节点既无需也无法在此配置,故隐藏。
      { key: 'providers', label: 'AI Provider', icon: markRaw(ApiOutlined), centralOnly: true },
      // 提示词模板中心:中心超管维护系统模板;独立节点的代理也有自己的模板中心(自建模板 + 从中心拉取系统模板到本地)。
      // 故中心/节点都可见;节点上「上游拉取的副本」正文被后端屏蔽(防代理复刻),页面按形态自适应(见 PromptsView)。
      { key: 'prompts', label: '提示词模板', icon: markRaw(FileTextOutlined) },
      { key: 'article-prompts', label: '文章提示词', icon: markRaw(FileTextOutlined), centralOnly: true },
      { key: 'admin-articles', label: '全部文章', icon: markRaw(ReadOutlined) },
      // 站群运营:实例接入、企业分配、地域开站与任务/抓取诊断统一入口。
      { key: 'station-group', label: '站群运营', icon: markRaw(GlobalOutlined) },
      // 公告管理:面向客户/代理按页面发布公告(中心三类受众;独立节点简化为面向本地客户)。
      { key: 'announcements', label: '公告管理', icon: markRaw(NotificationOutlined) },
      // 商学院:运营内容下发(biz_school 公告)+ 平台公众号推送渠道。节点也可下发内容,
      // 故菜单对节点可见;仅「推送渠道(平台公众号)」Tab 中心专属(见 BizSchoolView 内 isNode 判断)。
      { key: 'biz-school', label: '商学院', icon: markRaw(BookOutlined) },
    ],
  },
  {
    group: '运营审核',
    items: [
      { key: 'automation-review', label: '自动任务审核', icon: markRaw(AuditOutlined) },
      { key: 'desktop-acceptance', label: '桌面平台验收', icon: markRaw(ExperimentOutlined), centralOnly: true },
      { key: 'media-square-review', label: '媒体广场审核', icon: markRaw(SendOutlined) },
      { key: 'media-resources', label: '媒体资源价目', icon: markRaw(FundOutlined) },
    ],
  },
  {
    group: '测效果',
    items: [
      // 平台规则 中心专属:独立节点用中心内置的默认评测规则(只读),不能自加平台规则,故隐藏。
      { key: 'metric-rules', label: '平台规则', icon: markRaw(ExperimentOutlined), centralOnly: true },
      { key: 'metric-ops-accounts', label: 'AI 账号管理', icon: markRaw(RobotOutlined) },
      { key: 'metric-automation-review', label: '自动评测审核', icon: markRaw(AuditOutlined) },
      // GEO 体检报告(售前):给还不是客户的公司做严格版口碑体检 —— 公司/行业手填,
      // 用运营方自有 AI 账号执行(负面探针→三期定级+打法),不消耗任何企业算力。
      // 中心超管/独立节点均可用;中心代理的入口在 agent 端(须超管授权能力位)。
      { key: 'geo-checkup', label: 'GEO体检报告', icon: markRaw(HeartOutlined) },
    ],
  },
  {
    group: '计费与运维',
    items: [
      { key: 'payment-config', label: '支付配置', icon: markRaw(DollarOutlined), centralOnly: true },
      { key: 'pricing', label: '差价与分账', icon: markRaw(FundOutlined), centralOnly: true },
      { key: 'b2b-shop', label: 'B2B 店铺管理', icon: markRaw(ShopOutlined), centralOnly: true },
      // 节点专属:代理对其旗下企业客户的差价配置(本地编辑→回写中心→再同步本地生效)。
      { key: 'node-pricing', label: '差价配置', icon: markRaw(FundOutlined), nodeOnly: true },
      { key: 'migration-import', label: '数据迁入', icon: markRaw(CloudDownloadOutlined), nodeOnly: true },
      { key: 'system-update', label: '系统更新', icon: markRaw(CloudDownloadOutlined), nodeOnly: true },
      { key: 'node-deploy', label: '独立部署', icon: markRaw(CloudServerOutlined), centralOnly: true },
      { key: 'audit', label: '操作审计', icon: markRaw(AuditOutlined), centralOnly: true },
      { key: 'proxies', label: '代理池', icon: markRaw(GlobalOutlined) },
      { key: 'settings', label: '系统设置', icon: markRaw(SettingOutlined) },
    ],
  },
]

/** 扁平叶子(带 group、path),供搜索/面包屑/标题使用 */
export interface FlatMenuItem extends MenuItem {
  group: string
  path: string
}

export const MENU_LEAVES: FlatMenuItem[] = MENU_GROUPS.flatMap((g) =>
  g.items.map((it) => ({ ...it, group: g.group, path: `/${it.key}` })),
)

/** 是否在当前形态(中心/节点)下可见 */
function visibleIn(isNode: boolean, it: MenuItem): boolean {
  return isNode ? !it.centralOnly : !it.nodeOnly
}

/** 当前形态下应渲染的分组(已过滤掉空组) */
export function visibleGroups(isNode: boolean): MenuGroup[] {
  return MENU_GROUPS.map((g) => ({
    group: g.group,
    items: g.items.filter((it) => visibleIn(isNode, it)),
  })).filter((g) => g.items.length > 0)
}

/** 当前形态下可见的扁平叶子(⌘K 搜索用) */
export function visibleLeaves(isNode: boolean): FlatMenuItem[] {
  return MENU_LEAVES.filter((it) => visibleIn(isNode, it))
}

/** 按路由 name 取菜单元数据(面包屑、标题用) */
export function findLeaf(key: string | null | undefined): FlatMenuItem | undefined {
  if (!key) return undefined
  return MENU_LEAVES.find((it) => it.key === key)
}

/** 同组的其它兄弟页(面包屑横向跳转用) */
export function siblingsOf(key: string | null | undefined, isNode: boolean): FlatMenuItem[] {
  const leaf = findLeaf(key)
  if (!leaf) return []
  return visibleLeaves(isNode).filter((it) => it.group === leaf.group)
}
