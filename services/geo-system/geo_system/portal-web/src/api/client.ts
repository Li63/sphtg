import axios, { type AxiosError, type AxiosInstance } from 'axios'
import { message } from 'ant-design-vue'

const http: AxiosInstance = axios.create({
  baseURL: '',
  timeout: 30000,
  withCredentials: true,
})

// 后端 code → 用户友好文案映射,统一登录/鉴权类报错的呈现。
const FRIENDLY_BY_CODE: Record<string, string> = {
  bad_credential: '邮箱或密码不正确',
  missing_password: '请输入邮箱和密码',
  user_disabled: '该账号已被停用,请联系管理员',
  role_mismatch: '账号类型不匹配,请确认登录入口是否正确',
  tenant_not_found: '您所在的企业账号不存在,请联系平台运营',
  tenant_suspended: '您所在的企业已被停用,请联系平台运营',
  tenant_expired: '企业服务已到期,如需续期请联系平台运营',
  no_tenant: '当前会话缺少企业上下文,请重新登录',
  cert_unverified: '企业认证尚未通过,完成认证审核后方可对外发布/投放',
  storefront_not_enabled: '「AI 官网」功能未开通,请联系平台运营开通',
  read_only_member: '当前账号是只读成员,无法执行此操作',
  platform_account_managed: 'AI 账号由平台统一托管，无需在企业端登录或维护',
  stale_record: '记录版本已变化，请刷新后重新核对。',
  risk_confirmation_required: '请先明确确认重复发文风险。',
  manual_review_unavailable: '当前记录不支持人工核验，请刷新后查看操作状态。',
  manual_retry_unavailable: '当前记录不能手动重发，请查看人工核验及审核状态。',
  manual_action_unavailable: '人工核验条件不满足，请核对记录与平台证据。',
  review_evidence_missing: '缺少与当前记录匹配的人工核验审计，重发继续受保护。',
  retry_already_used: '这轮核验的单次重发资格已使用；下一轮须重新核验。',
  acceptance_locked: '验收记录受保护，不能在此核验或重发。',
  // 数据库约束类(后端 errcode.Translate 返回的稳定码),把 MySQL 原始报错翻译成人话。
  data_too_long: '输入内容过长,请检查是否有超长文本后重试',
  data_too_long_description: '描述内容过长,请精简后再保存',
  data_too_long_name: '名称过长,请缩短后再保存',
  data_too_long_title: '标题过长,请缩短后再保存',
  data_too_long_summary: '摘要过长,请缩短后再保存',
  data_truncated: '提交的内容格式不正确,请检查后重试',
  duplicate_entry: '该数据已存在,请勿重复提交',
  name_duplicate: '已存在同名记录,请换一个名称',
}

function friendlyMessage(data: { error?: string; code?: string } | undefined, fallback: string): string {
  if (!data) return fallback
  if (data.code && FRIENDLY_BY_CODE[data.code]) return FRIENDLY_BY_CODE[data.code]
  if (data.error) return data.error
  return fallback
}

export function isInsufficientCreditsError(error: unknown): boolean {
  return (error as { response?: { data?: { code?: string } } })?.response?.data?.code === 'insufficient_credits'
}

http.interceptors.response.use(
  (resp) => resp,
  (err: AxiosError<{ error?: string; code?: string }>) => {
    const url = err.config?.url || ''
    const status = err.response?.status ?? 0
    const isLoginCall = url.includes('/public/') && url.includes('/login')
    // 静默列表:这些路径出错不弹 toast,由调用方自己处理
    const isSilent =
      url.includes('/install/status') ||
      url.includes('/portal/me') ||
      url.includes('/admin/me') ||
      err.config?.headers?.['X-Silent']

    // dim_mismatch 是知识库向量维度异常,调用方自己弹引导(带"立即重建"按钮),
    // 拦截器走 silent 不抢风头。
    const code = err.response?.data?.code
    const isDimMismatch = code === 'dim_mismatch'

    // 账号来源可能在页面打开期间被平台运营切换。旧页面发起写请求时,
    // 统一提示并通知账号页重新读取模式,立即收起所有登录/编辑入口。
    if (code === 'platform_account_managed') {
      window.dispatchEvent(new CustomEvent('geo:metric-account-source-changed'))
    }

    // 来客第三方登录过期不代表企业门户 JWT 过期；由来客页引导重新绑定。
    const isDouyinLifeExpired = url.includes('/portal/douyin-life/') && code === 'login_expired'
    if (status === 401 && isDouyinLifeExpired) {
      return Promise.reject(err)
    }
    if (status === 401) {
      if (isLoginCall) {
        message.error(friendlyMessage(err.response?.data, '登录失败,请重试'))
      } else {
        // 非登录请求 401:静默通知 UI 层跳登录
        window.dispatchEvent(new CustomEvent('geo:unauthorized'))
      }
    } else if (code === 'insufficient_credits') {
      if (!isSilent) message.warning(friendlyMessage(err.response?.data, '算力值不足，请先补充算力值'))
    } else if (status === 403) {
      // 403 通常是企业停用/到期/权限不足之类;带 X-Silent 的请求由调用方自行处理(如投放被 cert 门禁拦时弹"去认证")
      if (!isSilent) message.error(friendlyMessage(err.response?.data, '没有访问该资源的权限'))
    } else if (status === 0 || err.code === 'ECONNABORTED' || err.code === 'ERR_NETWORK') {
      if (!isSilent) message.error('网络不畅,请检查您的网络后重试')
    } else if (!isSilent && !isDimMismatch) {
      message.error(friendlyMessage(err.response?.data, err.message || '请求失败'))
    }
    return Promise.reject(err)
  },
)

export default http
