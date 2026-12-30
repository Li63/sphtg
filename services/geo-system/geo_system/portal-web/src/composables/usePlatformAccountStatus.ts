// usePlatformAccountStatus
//
// 平台账号"健康度 / 自有 vs 公共池 / 是否可发"等展示规则的统一出口。
//
// 历史背景:
//   "发布到平台"弹窗(ArticleDetailView)和"自动任务模板·发布渠道"(AutomationTemplatesView)
//   都需要把账号列表渲染成下拉,过去两边各自维护一份 ACCOUNT_STATUS_LABEL 字典 +
//   各自手写过滤规则,出现过两边 label 不一致、一边把 expired 灰一边没灰这种偏差。
//   提到 composable 里统一,后续再加新入口(站点 / 批量页)也复用这一份。
//
// 过滤口径(与后端 publish.PublishNow 兜底拒绝口径一致):
//   banned / expired   禁选(disabled) — 封号 + 失效都不能发,
//                      后端发布接口也会兜底拒,避免改 JS 绕过
//   其它               可选(unchecked / unknown / healthy 发前自动跑预检)
import type { PlatformAccount } from '@/api/platformAccounts'

// 健康度展示标签。
//
// unchecked 是后端"刚导入还没跑过预检"的状态;UI 上和 unknown 统一显示"未检测",
// 避免给用户看两种听起来很像但实际同义的状态。
export const ACCOUNT_STATUS_LABEL: Record<string, string> = {
  healthy: '健康',
  expired: '已失效',
  banned: '已封号',
  unknown: '未检测',
  unchecked: '未检测',
}

// 账号下拉选项最小字段集 — 后端 /platform-accounts/available 返回的形态。
export interface AvailableAccount {
  id: number
  account_name: string
  login_name?: string
  is_public_pool?: number
  platform_code: string
  status?: string
}

export interface AccountSelectOption {
  value: number
  label: string
  platform_code: string
  disabled?: boolean
}

// statusLabel 把后端 status 翻成中文标签;未知 status 回退到 "未检测",
// 不向用户暴露 LLM/枚举原文。
export function statusLabel(status?: string | null): string {
  if (!status) return ACCOUNT_STATUS_LABEL.unknown
  return ACCOUNT_STATUS_LABEL[status] || ACCOUNT_STATUS_LABEL.unknown
}

// isAccountDisabled 是否禁选 — 与后端 publish.PublishNow 拒绝口径一致,
// 拒 banned + expired。其他状态(unchecked/unknown/healthy)允许选,发前自动跑活性预检。
export function isAccountDisabled(account: { status?: string | null }): boolean {
  return account.status === 'banned' || account.status === 'expired'
}

// formatAccountLabel 列表里每个账号的展示文案。
//
// 形如:【公共池】[wechat_official] 山西生成式搜索 · admin@xxx · 未检测
//   - 公共池前缀帮助用户立即看出"这是平台分配的、不是我自己加的"
//   - login_name(若有)让多账号同名时能区分
//   - 状态 tag 提示"未检测"账号也能发(后端会预检)
export function formatAccountLabel(account: AvailableAccount): string {
  const pool = account.is_public_pool === 1 ? '【公共池】' : ''
  const login = account.login_name ? ' · ' + account.login_name : ''
  const tag = statusLabel(account.status)
  return `${pool}[${account.platform_code}] ${account.account_name}${login} · ${tag}`
}

// toSelectOption 把 AvailableAccount → a-select option。
export function toSelectOption(account: AvailableAccount): AccountSelectOption {
  return {
    value: account.id,
    label: formatAccountLabel(account),
    platform_code: account.platform_code,
    disabled: isAccountDisabled(account),
  }
}

// formatLegacyAccountLabel 兼容 platformAccountsApi.list(publishable_only=1) 返回
// PlatformAccount 的场景(没有 is_public_pool 字段),仅文章详情旧弹窗用过,
// 改造后用 toSelectOption 即可。保留是为了渐进迁移。
export function formatLegacyAccountLabel(account: PlatformAccount): string {
  const tag = statusLabel(account.status)
  return `[${account.platform_code}] ${account.account_name} · ${tag}`
}
