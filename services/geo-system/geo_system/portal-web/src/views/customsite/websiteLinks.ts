import { onScopeDispose, ref, watch } from 'vue'
import { message } from 'ant-design-vue'
import { customSitesApi, type ArticleWebsiteLink, type CustomSiteRecord } from '@/api/customSites'

export function linkAddress(item: ArticleWebsiteLink | CustomSiteRecord) {
  if (item.status !== 'success') return ''
  const cluster = 'extra' in item ? item.extra?.cluster : undefined
  const address = (cluster?.status === 'success' && cluster.environment === 'production' && cluster.publishedUrl) || item.published_url
  if (!address || !/^https?:\/\//i.test(address)) return ''
  try {
    const url = new URL(address)
    return url.hostname && !url.username && !url.password ? address : ''
  } catch {
    return ''
  }
}

export function isPreview(item: ArticleWebsiteLink | CustomSiteRecord) {
  return 'preview' in item ? item.preview : item.extra?.cluster?.environment === 'preview'
}

export async function copyLinkText(text: string) {
  try {
    if (navigator.clipboard && window.isSecureContext) {
      await navigator.clipboard.writeText(text)
    } else {
      const field = document.createElement('textarea')
      field.value = text
      field.style.cssText = 'position:fixed;opacity:0'
      document.body.appendChild(field)
      try {
        field.select()
        if (!document.execCommand('copy')) throw new Error('copy rejected')
      } finally {
        field.remove()
      }
    }
    message.success('链接已复制')
  } catch {
    message.error('复制失败，请选中网址手动复制')
  }
}

export async function copyPublishedLinks(items: (ArticleWebsiteLink | CustomSiteRecord)[]) {
  const urls = new Set(items.filter(item => !isPreview(item)).map(linkAddress).filter(Boolean))
  if (!urls.size) {
    message.info('没有可复制的正式发布链接')
    return
  }
  await copyLinkText([...urls].join('\n'))
}

export function usePublicationRefresh(waiting: () => boolean, reload: () => Promise<void>) {
  let timer: ReturnType<typeof setTimeout> | undefined
  let stopped = false
  function schedule() {
    clearTimeout(timer)
    if (!stopped && waiting()) timer = setTimeout(async () => {
      try {
        if (!document.hidden) await reload()
      } catch {
        // A transient read error must not resubmit a publication.
      } finally {
        schedule()
      }
    }, 10000)
  }
  watch(waiting, schedule, { immediate: true })
  onScopeDispose(() => { stopped = true; clearTimeout(timer) })
}

export function useWebsiteLinks(ids: () => number[]) {
  const links = ref<Record<number, ArticleWebsiteLink[]>>({})
  const failed = ref(false)
  let request = 0
  async function reload() {
    const current = ++request
    const keys = ids()
    if (!keys.length) return
    try {
      const { data } = await customSitesApi.articleLinks(keys)
      if (current !== request) return
      const grouped: Record<number, ArticleWebsiteLink[]> = {}
      for (const item of data.items) (grouped[item.article_id] ||= []).push(item)
      links.value = grouped
      failed.value = false
    } catch {
      if (current === request) failed.value = true
    }
  }
  watch(ids, () => {
    request++
    failed.value = false
    links.value = {}
    void reload()
  }, { immediate: true })
  usePublicationRefresh(() => Object.values(links.value).some(items => items.some(isWaiting)), reload)
  return { links, failed, reload }
}

export function isWaiting(item: { status: string }) {
  return item.status === 'pending' || item.status === 'running'
}
