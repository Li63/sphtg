// certGate.ts 企业认证门禁的统一前端处理。
//
// 后端对"对外发布 / 媒体广场投放"等高风险写操作挂了认证门禁:cert_status != verified 时返回
// 403 + code=cert_unverified(且服务层 EnsureCertVerified 兜底,后台任务同样拦)。
//
// 前端统一两种触发口径,二者共用同一个"去企业认证"引导 Modal,保证所有入口体验一致:
//   - 事前(state 驱动):点按钮前用 promptCertIfBlocked 拦下,避免"走完流程再被拒"。
//   - 兜底(error 驱动):请求被门禁拦回 403 时,用 runCertGated / handleCertGate 弹引导。
import { Modal, message } from 'ant-design-vue'
import type { Router } from 'vue-router'
import type { AxiosRequestConfig } from 'axios'

// SILENT_CONFIG 给"发布/投放"类请求统一带上:让全局拦截器不抢先弹通用 toast,
// 由本模块在认证未通过时弹"去认证"引导,杜绝"通用 toast 与引导 Modal 双弹/割裂"。
export const SILENT_CONFIG: AxiosRequestConfig = { headers: { 'X-Silent': '1' } }

// showCertGuideModal 弹出统一的"去企业认证"确认框(跳转认证页)。
function showCertGuideModal(router: Router) {
  Modal.confirm({
    title: '企业认证尚未通过',
    content: '完成企业认证审核后方可对外发布 / 投放。要现在去完成认证吗?',
    okText: '去企业认证',
    cancelText: '稍后再说',
    onOk: () => {
      router.push({ name: 'enterprise-cert' })
    },
  })
}

/**
 * promptCertIfBlocked 事前门控:认证未通过(cert_status 非 verified)时弹"去认证"Modal 并返回 true
 * (调用方应中止本次动作);已认证 / 状态未知时返回 false,放行。
 *
 * 用在点击"上线 / 投放"等按钮的入口,避免让用户走完整个流程才在提交时撞墙。
 */
export function promptCertIfBlocked(certStatus: string | undefined, router: Router): boolean {
  if (!certStatus || certStatus === 'verified') return false
  showCertGuideModal(router)
  return true
}

/**
 * handleCertGate 兜底门控:若 err 是"企业认证未通过"(cert_unverified),弹"去认证"Modal 并返回 true;
 * 否则返回 false,由调用方按普通错误处理(message.error 等)。
 */
export function handleCertGate(err: unknown, router: Router): boolean {
  const data = (err as { response?: { data?: { code?: string } } })?.response?.data
  if (data?.code !== 'cert_unverified') return false
  showCertGuideModal(router)
  return true
}

/**
 * runCertGated 统一封装"发布/投放"类请求,把"带 X-Silent + 命中认证门禁弹引导"收口成一处,
 * 杜绝调用方漏接 handleCertGate 导致的静默无提示 / 双弹。
 *
 * 约定:成功返回结果;失败一律返回 null —— 认证未通过已弹"去认证"Modal,其它错误已弹 message。
 * 调用方据 `if (!res) return` 中止后续成功逻辑即可,无需再自行 toast。
 */
export async function runCertGated<T>(
  call: (config: AxiosRequestConfig) => Promise<T>,
  router: Router,
  fallbackMsg = '操作失败',
): Promise<T | null> {
  try {
    return await call(SILENT_CONFIG)
  } catch (e) {
    if (!handleCertGate(e, router)) {
      const data = (e as { response?: { data?: { error?: string } } })?.response?.data
      message.error(data?.error || fallbackMsg)
    }
    return null
  }
}
