import http from './client'

// 节点授权(脱敏视图;完整 key 仅签发时返回一次)。
export interface NodeLicenseView {
  id: number
  agent_tenant_id: number
  label: string
  status: string
  key_masked: string
  node_version: string
  last_seen_at: string | null
  last_seen_ip: string
  expires_at: string | null
  created_at: string
}

export interface IssueLicenseResp {
  license_key: string
  license: NodeLicenseView
}

// 发布包构建记录。
export interface NodeRelease {
  id: number
  version: string
  filename: string
  size_bytes: number
  sha256: string
  target: string
  status: string
  distributable: boolean // 是否分发给节点(需求3):仅此为 true 的 ready 包会被节点拉取并提示更新
  error_msg: string
  notes: string // 内部备注(超管自看)
  changelog: string // 对外「更新内容/更新日志」:随 fed 下发给节点/代理展示
  built_at: string | null
  created_at: string
}

// 节点自更新(需求2):检查结果 + 进度状态。
export interface NodeUpdateCheck {
  current_version: string
  has_update: boolean
  latest_version: string
  size_bytes: number
  target: string
  changelog: string // 新版本的更新内容(节点更新页展示)
  message: string
}

export interface NodeUpdateStatus {
  phase: string // idle|downloading|verifying|staging|restarting|manual|succeeded|failed
  current_version: string
  target_version: string
  message: string
  progress: number
  error: string
  updated_at: string
}

// 代理钱包流水行(中心 wallet_transactions/credit_transactions 原样序列化)。
// 余额流水带 delta_cents/balance_after(分);算力流水带 delta/credits_after。
export interface NodeWalletTxn {
  id: number
  biz_type: string
  memo: string
  created_at: string
  delta_cents?: number
  balance_after?: number
  delta?: number
  credits_after?: number
}

// 节点代理提现记录(中心 withdrawals 原样序列化;与中心 /agent/withdrawals 同形)。
export interface NodeWithdrawal {
  id: number
  amount_cents: number
  status: string // pending 待审批 | paid 已打款 | rejected 已驳回(approved 为历史中间态)
  note: string
  created_at: string
  paid_at?: string | null
}

// Go 工具链镜像源。
export interface GoMirror {
  key: string
  name: string
  base_url: string
}

// Go 工具链自动安装进度。
export interface GoInstallState {
  status: string // idle|downloading|extracting|verifying|done|failed
  version: string
  mirror: string
  message: string
  percent: number
  downloaded_mb: number
  total_mb: number
  started_at?: string | null
  finished_at?: string | null
}

// Go 工具链总览。
export interface ToolchainInfo {
  host_os: string
  host_arch: string
  installed: boolean
  go_bin: string
  go_version: string
  managed: boolean
  required_go: string
  go_proxy: string
  mirrors: GoMirror[]
  default_mirror: string
  install: GoInstallState
}

export interface ReleaseStatusResp {
  ready: boolean
  reason: string
  target: string
  default_central_api: string
  toolchain: ToolchainInfo
}

// 节点「对客户差价」配置(本地编辑 → 回写中心 → 同步本地)。
export interface NodeCreditMarkup {
  action: string // article|image|image_annotate|metric
  wholesale: number // 你的进货价(算力值,只读参考)
  customer_price: number // 卖给客户(每次,算力值;0=未设=不加价)
}
export interface MediaTierDto {
  min_cents: number
  max_cents: number
  type: 'fixed' | 'percent'
  value: number
}
export interface NodeCustomerPricing {
  credit: NodeCreditMarkup[]
  media_tiers: MediaTierDto[]
}

export interface NodeContentReport {
  id: number
  license_id: number
  agent_tenant_id: number
  tenants: number
  articles: number
  knowledge_items: number
  images: number
  node_version: string
  reported_at: string | null
}

export const nodeApi = {
  listContentReports(params?: { page?: number; page_size?: number }) {
    return http.get<{ items: NodeContentReport[]; total: number }>('/api/v1/admin/node/content-reports', { params })
  },
  listLicenses(params?: { page?: number; page_size?: number }) {
    return http.get<{ items: NodeLicenseView[]; total: number }>('/api/v1/admin/node/licenses', { params })
  },
  issueLicense(payload: { agent_tenant_id: number; label: string; expires_at?: string }) {
    return http.post<IssueLicenseResp>('/api/v1/admin/node/licenses', payload)
  },
  // 吊销授权(置 revoked,节点随即无法再鉴权)。
  revokeLicense(id: number) {
    return http.delete(`/api/v1/admin/node/licenses/${id}`)
  },
  // 物理删除一张【已吊销】的授权(从列表移除);仅 revoked 可删。
  deleteLicense(id: number) {
    return http.delete(`/api/v1/admin/node/licenses/${id}/purge`)
  },
  releaseStatus() {
    return http.get<ReleaseStatusResp>('/api/v1/admin/node/release/status')
  },
  toolchainStatus() {
    return http.get<{ toolchain: ToolchainInfo }>('/api/v1/admin/node/release/toolchain')
  },
  installToolchain(payload: { mirror?: string; version?: string }) {
    return http.post<{ ok: boolean; toolchain: ToolchainInfo }>(
      '/api/v1/admin/node/release/toolchain/install',
      payload,
    )
  },
  listReleases(params?: { page?: number; page_size?: number }) {
    return http.get<{ items: NodeRelease[]; total: number }>('/api/v1/admin/node/release', { params })
  },
  buildRelease(payload: { version?: string; notes?: string; changelog?: string; central_api?: string }) {
    return http.post<{ release: NodeRelease }>('/api/v1/admin/node/release/build', payload)
  },
  // 构建后编辑发布包「更新内容」(对外更新日志)。
  setReleaseChangelog(version: string, changelog: string) {
    return http.put<{ ok: boolean }>(
      `/api/v1/admin/node/release/${encodeURIComponent(version)}/changelog`,
      { changelog },
    )
  },
  // 删除发布包(磁盘产物 + 记录);构建中的不可删。按 version 删除(与下载口径一致)。
  deleteRelease(version: string) {
    return http.delete(`/api/v1/admin/node/release/${encodeURIComponent(version)}`)
  },
  downloadReleaseUrl(version: string) {
    return `/api/v1/admin/node/release/${encodeURIComponent(version)}/download`
  },
  // 是否分发给节点(需求3):开启后该 ready 版本才会被节点 Latest 拉到并提示更新。
  setReleaseDistributable(version: string, distributable: boolean) {
    return http.put<{ ok: boolean; distributable: boolean }>(
      `/api/v1/admin/node/release/${encodeURIComponent(version)}/distributable`,
      { distributable },
    )
  },
  // 节点自更新(需求2,仅 node 模式可用):检查更新 / 发起更新 / 轮询进度。
  checkUpdate() {
    return http.get<NodeUpdateCheck>('/api/v1/admin/system/update/check')
  },
  applyUpdate() {
    return http.post<{ ok: boolean; status: NodeUpdateStatus }>('/api/v1/admin/system/update/apply')
  },
  updateStatus() {
    return http.get<NodeUpdateStatus>('/api/v1/admin/system/update/status')
  },
  // 节点本地:中心额度(仅 node 模式可用)
  nodeAccount() {
    return http.get<{
      credits: number
      balance_cents: number
      credits_per_yuan: number
      pool_credits: number
      pool_cents: number
    }>('/api/v1/admin/node-account')
  },
  // 节点本地:C端汇总(需求4,仅 node 模式可用)。返回名下所有客户企业的累计充值与本节点累计分成收益(分)。
  nodeFinanceSummary() {
    return http.get<{ customer_recharge_cents: number; earnings_cents: number }>(
      '/api/v1/admin/node-account/finance-summary',
    )
  },
  // 节点本地:代理钱包流水(经中心,数据在中心库按本节点代理隔离)。kind=balance 余额 / credit 算力。
  // 响应与中心代理端 /agent/wallet/transactions 同形:{items, total},服务端分页。
  nodeTransactions(kind: 'balance' | 'credit', params: { page?: number; page_size?: number }) {
    return http.get<{ items: NodeWalletTxn[]; total: number }>('/api/v1/admin/node-account/transactions', {
      params: { ...params, kind },
    })
  },
  // 节点收银台:拉中心【已开通】的支付方式(只显示中心实际启用的,不再硬编码全集)。
  nodePaymentMethods() {
    return http.get<{ items: { method: string; display_name: string; channel: string }[] }>(
      '/api/v1/admin/node-account/payment-methods',
    )
  },
  // 节点充值中心余额:形参对齐收银台组件 createRecharge(amountCents, method)。
  // 订单落中心库,返回 order_no/expire_at 供收银台轮询与倒计时。
  nodeRecharge(amountCents: number, method: string) {
    return http.post<{
      order_no: string
      pay_url: string
      form_html?: string
      expire_at?: string | null
    }>('/api/v1/admin/node-account/recharge', { amount_cents: amountCents, method })
  },
  // 节点轮询中心充值订单状态(只读)。
  nodeRechargeOrder(orderNo: string) {
    return http.get<{
      order_no: string
      status: string
      amount_cents: number
      paid_at?: string | null
      expire_at?: string | null
    }>(`/api/v1/admin/node-account/recharge-orders/${orderNo}`)
  },
  // 「我已完成支付」:经中心主动查单兜底回调丢失。
  nodeSyncRechargeOrder(orderNo: string) {
    return http.post<{
      order_no: string
      status: string
      amount_cents: number
      paid_at?: string | null
      expire_at?: string | null
    }>(`/api/v1/admin/node-account/recharge-orders/${orderNo}/sync`)
  },
  nodeBuyCredits(credits: number) {
    return http.post<{ ok: boolean }>('/api/v1/admin/node-account/buy-credits', { credits })
  },
  // 节点代理提现(经中心,中心校验可提现收益 + 平台超管审批打款):可提现收益 / 提现记录 / 发起提现。
  nodeEarnings() {
    return http.get<{ available_cents: number }>('/api/v1/admin/node-account/earnings')
  },
  nodeWithdrawals(params: { page?: number; page_size?: number }) {
    return http.get<{ items: NodeWithdrawal[]; total: number }>('/api/v1/admin/node-account/withdrawals', {
      params,
    })
  },
  nodeRequestWithdrawal(amountCents: number) {
    return http.post<{ ok: boolean }>('/api/v1/admin/node-account/withdrawals', { amount_cents: amountCents })
  },
  // 节点本地:给企业客户充值(仅 node 模式)。1:1 扣代理中心额度(经中心预扣池)+ 本地入客户账。
  // 替代节点上「手工调账」凭空加钱:必扣代理额度,代理额度不足会被中心拒绝。
  // idem_key:幂等键,每次充值意图唯一、跨重试复用,防丢响应后重试把代理重复扣费。
  grantCustomer(payload: {
    customer_id: number
    balance_cents: number
    credits: number
    idem_key: string
  }) {
    return http.post<{ ok: boolean; balance_cents: number; credits: number }>(
      '/api/v1/admin/node-account/grant-customer',
      payload,
    )
  },
  // 节点本地:运维一次性「赦免存量额度」(把存量客户余额写入预扣池,不补扣代理)。
  amnestySeed() {
    return http.post<{ ok: boolean; credits: number; cents: number }>(
      '/api/v1/admin/node-account/amnesty-seed',
      {},
    )
  },
  // 节点本地:新客自费赠送设置(经中心读写代理 org 行)。开启后节点建客户从代理预扣池扣赠送、不发平台 5000。
  getSignupGift() {
    return http.get<{
      enabled: number
      credits: number
      agent_credits: number
      platform_default: number
      max_credits: number
    }>('/api/v1/admin/node-account/signup-gift')
  },
  saveSignupGift(payload: { enabled: 0 | 1; credits: number }) {
    return http.put<{ ok: boolean }>('/api/v1/admin/node-account/signup-gift', payload)
  },
  // 节点本地:对客户差价(仅 node 模式可用)。读/存均经中心(中心为权威)。
  nodePricing() {
    return http.get<NodeCustomerPricing>('/api/v1/admin/node-pricing')
  },
  saveNodePricing(payload: { credit: { action: string; amount: number }[]; media_tiers: MediaTierDto[] }) {
    return http.put<{ ok: boolean; synced: boolean }>('/api/v1/admin/node-pricing', payload)
  },
}
