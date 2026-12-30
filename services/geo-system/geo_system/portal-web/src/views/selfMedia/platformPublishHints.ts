const PLATFORM_PUBLISH_HINTS: Record<string, string> = {
  taojianghu: '支持立即/定时发布；同一账号由系统保证至少间隔 5 分 30 秒',
  lieju: '每天最多发布 1 篇；触发人机验证后请改为手动发布',
}

export function platformPublishHint(code: string): string {
  return PLATFORM_PUBLISH_HINTS[code] || ''
}
