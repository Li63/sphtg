export interface MetricFailureKind {
  level: 'warning' | 'error' | 'info'
  title: string
  hint: string
  rescannable: boolean
}

// Keep user-facing recovery advice tied to evidence in the error. In particular,
// send_outcome=unconfirmed means that the single send attempt could not be
// verified; it is not proof that a selector changed.
export function metricFailureKind(error: unknown, failureReason = '', accountSource = ''): MetricFailureKind {
  const text = typeof error === 'string' ? error : ''

  if (failureReason === 'python_unavailable') {
    return {
      level: 'warning',
      title: '验证码处理引擎不可用',
      hint: '本次测评尚未发送问题，请管理员检查 Python 浏览器服务。',
      rescannable: false,
    }
  }

  const captchaHints: Record<string, string> = {
    captcha_unsupported: '检测到人机验证，但当前页面形态尚无可靠的自动操作规则。',
    captcha_solver_unavailable: '检测到人机验证，但识别模型或打码服务当前不可用。',
    captcha_recognition_failed: '检测到人机验证，图片识别未得到可用结果。',
    captcha_action_failed: '识别已返回结果，但页面点选或拖拽未能完成。',
    captcha_not_cleared: '已操作验证控件，但平台仍显示人机验证。',
  }
  if (failureReason in captchaHints) {
    return {
      level: 'warning',
      title: '人机验证未通过',
      hint: `${captchaHints[failureReason]}本次测评已停止，请管理员检查平台验证规则。`,
      rescannable: false,
    }
  }

  if (failureReason === 'no_eligible_replacement') {
    return {
      level: 'warning',
      title: '无可用的同平台替代账号',
      hint: '自动换号未找到符合条件的同平台账号，本次已停止。这不能证明该平台所有账号都已失效，请管理员检查账号池。',
      rescannable: accountSource === 'enterprise',
    }
  }
  if (failureReason === 'replacement_lookup_failed') {
    return {
      level: 'warning',
      title: '暂无法核对替代账号',
      hint: '系统读取同平台账号池时出错，已停止自动换号。请管理员稍后检查账号池状态。',
      rescannable: false,
    }
  }
  if (failureReason === 'account_switch_disabled') {
    return {
      level: 'warning',
      title: '自动换号已关闭',
      hint: '当前设置为每次询问只尝试一个账号，因此本次没有切换账号。',
      rescannable: accountSource === 'enterprise',
    }
  }
  if (failureReason === 'replacement_limit_reached') {
    return {
      level: 'warning',
      title: '已达到换号上限',
      hint: '本次已切换一次同平台账号，替代账号仍未完成询问；系统不会继续换号重发。',
      rescannable: accountSource === 'enterprise',
    }
  }
  if (failureReason === 'login_required') {
    return {
      level: 'warning',
      title: '平台要求重新登录',
      hint: accountSource === 'platform'
        ? '执行器确认该平台账号登录不可用，请平台管理员检查该平台账号池。'
        : '执行器确认账号登录不可用，请管理员检查账号并重新登录。',
      rescannable: accountSource === 'enterprise',
    }
  }
  if (failureReason === 'account_banned') {
    return {
      level: 'warning',
      title: '平台账号受限',
      hint: '执行器确认该账号受到平台限制，请管理员检查同平台账号池。',
      rescannable: false,
    }
  }

  if (/captcha|人机验证|滑块/i.test(text)) {
    return {
      level: 'warning',
      title: '触发人机验证',
      hint: '平台要求人机验证，本次测评未能自动通过。请管理员检查平台验证规则。',
      rescannable: false,
    }
  }
  if (/login.?required|account.+expired|账号.*过期|重新扫码|未登录/i.test(text)) {
    return {
      level: 'warning',
      title: '登录状态待确认',
      hint: '历史错误文本提示登录可能不可用，但缺少明确的执行器诊断；请管理员核对账号状态。',
      rescannable: false,
    }
  }
  if (/send_outcome\s*=\s*unconfirmed|发送未确认|send unconfirmed/i.test(text)) {
    return {
      level: 'warning',
      title: '发送结果无法确认',
      hint: '系统无法确认本轮提问是否已被平台接收,也未取得完整新回复。为避免重复提问,本次没有自动重发;这不代表 selector 一定失效,重新登录通常也无法解决。如持续出现,请联系客服排查平台规则或网络响应。',
      rescannable: false,
    }
  }
  if (/输入框|input.*not.*found|selector|未在.*出现|四级兜底|可能改版/i.test(text)) {
    return {
      level: 'error',
      title: '平台页面结构变化',
      hint: '平台改版后输入框或发送按钮 selector 可能失效。请联系客服更新平台规则,重新登录无法救援。',
      rescannable: false,
    }
  }
  if (/proxy|代理|ERR_PROXY|require_proxy/i.test(text)) {
    return {
      level: 'error',
      title: '代理 IP 异常',
      hint: '当前代理不可用或未分配。请联系超管补充代理池。',
      rescannable: false,
    }
  }
  if (/发送失败/i.test(text)) {
    return {
      level: 'error',
      title: '平台发送失败',
      hint: '本次提问未能完成发送。该错误不足以判定是登录态或 selector 问题;如持续出现,请联系客服排查。',
      rescannable: false,
    }
  }
  if (/timeout|超时|context deadline/i.test(text)) {
    return {
      level: 'warning',
      title: '请求超时',
      hint: '平台响应过慢或网络不稳。可能是临时问题,稍后重试任务即可。',
      rescannable: false,
    }
  }
  return {
    level: 'error',
    title: '执行失败',
    hint: '原始错误见下方。如果反复出现,请联系客服。',
    rescannable: false,
  }
}
