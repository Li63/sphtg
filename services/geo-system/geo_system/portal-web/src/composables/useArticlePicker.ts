import { ref } from 'vue'
import { articlesApi, type Article } from '@/api/articles'

// useArticlePicker — 给「选文发布」类下拉提供服务端远程搜索 + 分页(触底加载)。
//
// 解决的问题:客户常一次生成上百篇文章后慢慢挑,而旧实现的选文 a-select 固定只拉
// 第 1 页 20 条且叠了客户端二次过滤,导致旧文根本选不到、关键词搜不出全集。
// 这里改为:
//   - 远程搜索(关键词防抖 300ms,reset 拉第 1 页)
//   - 触底分页(@popupScroll 接近底部加载下一页,按 id 去重合并)
//   - 状态切换(已审批 / 已发布),由后端按精确 status 过滤
//   - seq 令牌:关键词/状态快速切换时丢弃在途旧请求结果,防止旧结果覆盖新结果
//
// 单选(SelfMediaPublishModal)与多选(PlaceOrderModal)共用本逻辑;UI(a-select +
// dropdownRender 底部计数)由各自模板接线。:filter-option 必须设 false 关掉客户端二次过滤,
// 否则触底加载进来的项会被已键入的关键词再次裁掉。
export interface ArticleOption {
  value: number
  label: string
}

export interface ArticlePickerStatusOption {
  value: string
  label: string
}

export const ARTICLE_PICK_STATUS_OPTIONS: ArticlePickerStatusOption[] = [
  { value: 'approved', label: '已审批' },
  { value: 'published', label: '已发布' },
]

export function useArticlePicker(opts?: { pageSize?: number; defaultStatus?: string }) {
  const pageSize = opts?.pageSize ?? 30
  const options = ref<ArticleOption[]>([])
  const loading = ref(false)
  const total = ref(0)
  const status = ref(opts?.defaultStatus ?? 'approved')
  const keyword = ref('')
  // 预选/已选项:始终保留在候选里,保证已选文章的 label 不因翻页被冲掉。
  const pinned = ref<ArticleOption[]>([])

  let page = 1
  let seq = 0
  let debounceTimer: ReturnType<typeof setTimeout> | undefined

  function toOption(a: Article): ArticleOption {
    return { value: a.id, label: a.title }
  }

  function mergeById(base: ArticleOption[], incoming: ArticleOption[]): ArticleOption[] {
    const byId = new Map<number, ArticleOption>()
    for (const o of base) byId.set(o.value, o)
    for (const o of incoming) byId.set(o.value, o)
    return Array.from(byId.values())
  }

  // reset=true 拉第 1 页(关键词/状态变化或打开时);否则拉下一页追加。
  async function fetchPage(reset: boolean) {
    // 只对【分页(reset=false)】保留 loading 守卫;reset/changeStatus 必须放行,否则在途分页期间切状态/重开
    // 会被静默吞掉(seq 令牌也被架空),导致下拉显示新状态、列表却还是旧状态数据。放行后靠 mySeq!==seq 丢弃旧结果。
    if (!reset && loading.value) return
    if (!reset && total.value > 0 && options.value.length >= total.value) return // 已全部加载
    const mySeq = ++seq
    loading.value = true
    try {
      const { data } = await articlesApi.list({
        status: status.value || undefined,
        keyword: keyword.value || undefined,
        page: reset ? 1 : page + 1,
        page_size: pageSize,
      })
      if (mySeq !== seq) return // 期间又发起了更新的请求,丢弃这次结果
      const incoming = (data.items || []).map(toOption)
      total.value = data.total ?? incoming.length
      if (reset) {
        page = 1
        options.value = mergeById(pinned.value, incoming)
      } else {
        page += 1
        options.value = mergeById(options.value, incoming)
      }
    } catch (e) {
      console.error('[article-picker] load failed', e)
    } finally {
      if (mySeq === seq) loading.value = false
    }
  }

  function search(kw: string) {
    keyword.value = kw
    if (debounceTimer) clearTimeout(debounceTimer)
    debounceTimer = setTimeout(() => {
      void fetchPage(true)
    }, 300)
  }

  function changeStatus(s: string) {
    status.value = s
    void fetchPage(true)
  }

  // a-select @popupScroll:滚动到接近底部时加载下一页。
  function onPopupScroll(e: Event) {
    const t = e.target as HTMLElement
    if (!t) return
    if (t.scrollTop + t.offsetHeight >= t.scrollHeight - 24) {
      if (!loading.value && total.value > 0 && options.value.length < total.value) {
        void fetchPage(false)
      }
    }
  }

  // 打开弹窗时调:pinnedOpts 为已选/预选文章(保证其 label 始终可见)。
  async function reset(pinnedOpts?: ArticleOption[]) {
    if (debounceTimer) clearTimeout(debounceTimer)
    keyword.value = ''
    page = 1
    total.value = 0
    pinned.value = pinnedOpts ? [...pinnedOpts] : []
    options.value = [...pinned.value]
    await fetchPage(true)
  }

  // 把一项加入 pinned(多选场景:选中某篇后即便翻页/搜索也保留其 label)。
  function pin(opt: ArticleOption) {
    pinned.value = mergeById(pinned.value, [opt])
    options.value = mergeById(options.value, [opt])
  }

  return { options, loading, total, status, keyword, search, changeStatus, onPopupScroll, reset, pin, fetchPage }
}
