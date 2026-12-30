// 公告「目标页面」可选项:value 必须与企业门户(portal-web)的 route name 一致('' = 全部页面)。
// 代理只能给自己的客户(企业门户用户)发公告,故只取门户页面集。
export interface PageOption {
  value: string
  label: string
}

export const PORTAL_PAGES: PageOption[] = [
  { value: '', label: '全部页面' },
  { value: 'home', label: '首页' },
  { value: 'wallet', label: '钱包' },
  { value: 'enterprise-cert', label: '企业认证' },
  { value: 'knowledge', label: '企业知识库' },
  { value: 'keyword-groups', label: '关键词矩阵' },
  { value: 'keyword-targets', label: '覆盖目标' },
  { value: 'gallery', label: '媒体图库' },
  { value: 'prompts', label: '提示词模板' },
  { value: 'conversion-goals', label: '转化目标' },
  { value: 'article-categories', label: '文章分类' },
  { value: 'articles', label: '文章' },
  { value: 'media-square', label: '媒体广场' },
  { value: 'media-orders', label: '媒体分发记录' },
  { value: 'selfmedia-accounts', label: '自媒体账号' },
  { value: 'automation-templates', label: '自动任务模板' },
  { value: 'sites', label: '我的官网' },
  { value: 'leads', label: '留资' },
  { value: 'chat-settings', label: 'AI 客服' },
  { value: 'metric-dashboard', label: '效果看板' },
  { value: 'metric-automation', label: '我的自动评测' },
]
