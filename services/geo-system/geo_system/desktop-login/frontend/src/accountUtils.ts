import type { AccountView, DesktopSessionStatus } from './api'

export const PAGE_SIZE = 20

export const AI_SOURCE_LABELS = ['豆包', 'DeepSeek', '通义千问', '文心一言', '腾讯元宝'] as const

export type AiSourceLabel = typeof AI_SOURCE_LABELS[number]

export const SELFMEDIA_AI_SOURCE_LABELS = {
  douyin: ['豆包'],
  douyin_article: ['豆包'],
  csdn: ['豆包'],
  baijiahao: ['DeepSeek', '通义千问', '文心一言'],
  toutiao: ['豆包', 'DeepSeek', '通义千问', '文心一言', '腾讯元宝'],
  sohu: ['豆包', 'DeepSeek', '通义千问', '文心一言', '腾讯元宝'],
  netease: ['豆包', 'DeepSeek', '通义千问', '文心一言', '腾讯元宝'],
  zhihu: ['豆包', 'DeepSeek', '通义千问', '文心一言', '腾讯元宝'],
  qiehao: ['DeepSeek', '通义千问', '腾讯元宝'],
  taojianghu: ['DeepSeek', '通义千问'],
  yidian: ['DeepSeek', '通义千问', '文心一言'],
  bilibili: ['通义千问', '文心一言'],
  weixin_mp: ['腾讯元宝'],
} as const satisfies Record<string, readonly AiSourceLabel[]>

export type AiSourcePlatformCode = keyof typeof SELFMEDIA_AI_SOURCE_LABELS

export function aiSourceLabels(platformCode: string): readonly AiSourceLabel[] {
  return SELFMEDIA_AI_SOURCE_LABELS[platformCode as AiSourcePlatformCode] || []
}

export function formatAiSourceLabels(platformCode: string, fallback = '—'): string {
  const labels = aiSourceLabels(platformCode)
  return labels.length ? labels.join('、') : fallback
}

const terminalSessionStatuses: DesktopSessionStatus[] = [
  'success', 'failed', 'action_required', 'expired', 'cancelled', 'rejected', 'conflict',
]

export function isTerminalSessionStatus(status?: DesktopSessionStatus): boolean {
  return status ? terminalSessionStatuses.includes(status) : false
}

export function requiresCandidateConfirmation(status?: DesktopSessionStatus): boolean {
  return status === 'confirmation_required'
}

export function filterAccounts(
  accounts: AccountView[],
  kind: string,
  platformCode: string,
  status: string,
  keyword: string,
): AccountView[] {
  const query = keyword.trim().toLocaleLowerCase()
  return accounts.filter((account) => (
    account.kind === kind
    && (!platformCode || account.platform_code === platformCode)
    && (!status || account.status === status)
    && (!query || account.account_name.toLocaleLowerCase().includes(query))
  ))
}

export function pageCount(total: number, pageSize = PAGE_SIZE): number {
  return Math.max(1, Math.ceil(total / pageSize))
}

export function pageRows<T>(rows: T[], page: number, pageSize = PAGE_SIZE): T[] {
  const safePage = Math.min(Math.max(1, page), pageCount(rows.length, pageSize))
  return rows.slice((safePage - 1) * pageSize, safePage * pageSize)
}

export function statusLabel(status: string): string {
  return ({
    healthy: '有效',
    expired: '登录失效',
    banned: '账号异常',
    unknown: '尚未检测',
  } as Record<string, string>)[status] || status || '尚未检测'
}
