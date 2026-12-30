import { onBeforeUnmount, ref, watch, type Ref, type WatchSource } from 'vue'

/**
 * useCountUp 数字滚动到位的微动效 hook。
 *
 * 用途:超管 KPI、跨租户聚合数据等"关键数字"在挂载时从 0 滚到目标值,
 * 让仪表盘有"实时计算 / 智能感",而不是一刷就闪现死板数字。
 *
 * 设计:requestAnimationFrame + easeOutCubic + tabular-nums 显示,默认 900ms。
 *
 * 用法:
 *   const display = useCountUp(() => stats.orgs)
 *   <span>{{ display }}</span>
 */
export function useCountUp(
  target: WatchSource<number | string | undefined | null>,
  opts?: { duration?: number; precision?: number; delay?: number },
): Ref<number> {
  const duration = opts?.duration ?? 900
  const precision = opts?.precision ?? 0
  const startDelay = opts?.delay ?? 0

  const current = ref(0)
  let raf: number | null = null
  let delayTimer: ReturnType<typeof setTimeout> | null = null

  function toNum(v: unknown): number {
    if (v == null) return 0
    const n = typeof v === 'number' ? v : Number(v)
    return Number.isFinite(n) ? n : 0
  }

  function round(v: number) {
    if (precision === 0) return Math.round(v)
    const p = Math.pow(10, precision)
    return Math.round(v * p) / p
  }

  function animateTo(to: number) {
    if (raf != null) cancelAnimationFrame(raf)
    const startTime = performance.now()
    const startValue = current.value
    const delta = to - startValue
    if (Math.abs(delta) < 1e-6) {
      current.value = round(to)
      return
    }
    const tick = (now: number) => {
      const t = Math.min(1, (now - startTime) / duration)
      const eased = 1 - Math.pow(1 - t, 3)
      current.value = round(startValue + delta * eased)
      if (t < 1) raf = requestAnimationFrame(tick)
      else raf = null
    }
    raf = requestAnimationFrame(tick)
  }

  function fire(to: number) {
    if (delayTimer) clearTimeout(delayTimer)
    if (startDelay > 0) {
      delayTimer = setTimeout(() => animateTo(to), startDelay)
    } else {
      animateTo(to)
    }
  }

  watch(
    target,
    (raw) => {
      fire(toNum(raw))
    },
    { immediate: true },
  )

  onBeforeUnmount(() => {
    if (raf != null) cancelAnimationFrame(raf)
    if (delayTimer) clearTimeout(delayTimer)
  })

  return current
}
