import type { PublishAgentStatus } from './api'

export function manualFinalNotice(status: PublishAgentStatus | null): string {
  if (!status?.active || status.control_mode !== 'manual_final_waiting' ||
      status.record_id <= 0 || status.article_id <= 0 || status.account_id <= 0) return ''
  const article = status.article_title ? `《${status.article_title}》` : ''
  const account = status.account_name ? `（${status.account_name}）` : ''
  return `记录 #${status.record_id} · 文章 #${status.article_id}${article} · 账号 #${status.account_id}${account}：表单已填好。请先取得该记录的单次发布授权，核对后只点击平台最终按钮一次。客户端会拦截首次点击并校验；若校验未通过，请停止操作并核对记录状态，不要再次点击。`
}

export function autoFinalNotice(status: PublishAgentStatus | null): string {
  if (!status || status.final_submit_mode !== 'auto_final' || status.record_id <= 0) return ''
  if (!status.active) return ''
  if (status.control_mode === 'human_active') return `记录 #${status.record_id} 检测到人工操作，自动提交已取消；请停止操作并等待重新校验，或停止本轮。`
  return `记录 #${status.record_id} 已获本轮自动最终提交授权。填写后将核对页面内容，等待无人操作并倒计时；人工操作可取消倒计时，结果未知时不会重试。`
}

export function unknownFinalNotice(status: PublishAgentStatus | null): string {
  if (!status) return ''
  if (status.batch_unknown > 0) {
    const ids = status.batch_unknown_record_ids?.filter((id) => Number.isSafeInteger(id) && id > 0) ?? []
    const records = ids.length ? `（${ids.map((id) => `记录 #${id}`).join('、')}）` : ''
    return `本轮有 ${status.batch_unknown} 条最终提交结果未知、待核验${records}，请逐条核对平台收稿；不要再次点击最终按钮或重新发起，且不会自动重试。`
  }
  if (status.status === 'unknown' && status.record_id > 0) {
    return `记录 #${status.record_id} 的最终提交结果未知，请人工核对平台收稿；不要再次点击最终按钮或重新发起，且不会自动重试。`
  }
  return ''
}

const validationChecks: Record<string, string> = {
  page: '发布页面',
  assets: '图片素材',
  fingerprint: '文章与账号',
  manual_target: '人工最终按钮',
  unknown: '最终提交前',
}

const validationReasons: Record<string, string> = {
  closed_page: '发布页已关闭',
  extra_tab: '出现额外标签页',
  origin_changed: '页面站点已变化',
  path_changed: '页面位置已变化',
  cookies_changed: '登录 Cookie 已变化',
  storage_missing: '登录存储状态缺失',
  structure_changed: '页面结构已变化',
  editor_missing: '编辑器已不存在',
  identity_changed: '账号身份已变化',
  content_changed: '文章内容已变化',
  asset_changed: '图片素材已变化',
  target_changed: '最终按钮目标已变化',
  probe_error: '校验过程未能完成',
  unknown: '具体原因未能确认',
}

const validationActions: Record<string, string> = {
  page: '请检查发布页和标签页，并核对该记录状态。',
  assets: '请核对图片素材是否完整，并核对该记录状态。',
  fingerprint: '请核对文章内容与当前账号，并核对该记录状态。',
  manual_target: '请核对平台最终按钮和当前页面目标，并核对该记录状态。',
  unknown: '请人工核对该记录的页面与任务状态。',
}

export function finalValidationNotice(status: PublishAgentStatus | null): string {
  const failure = status?.final_validation
  if (!status || status.batch_failed <= 0 || !failure || failure.record_id <= 0) return ''
  const check = Object.hasOwn(validationChecks, failure.check) ? failure.check : 'unknown'
  const reason = Object.hasOwn(validationReasons, failure.reason) ? failure.reason : 'unknown'
  return `记录 #${failure.record_id}：最终提交前的${validationChecks[check]}校验未通过（${validationReasons[reason]}）。任务已在最终提交检查点前停止；${validationActions[check]}客户端不会自动重试。`
}
