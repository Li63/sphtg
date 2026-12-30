import { onBeforeUnmount, ref, watch, type Ref, type WatchSource } from 'vue'

/**
 * useCountUp 数字滚动到位的微动效 hook。
 *
 * 用途:KPI 数字、综合评分等"关键数据"在挂载时从 0 滚动到目标值,在数据变化时
 * 平滑过渡 — 让仪表盘有"实时计算 / 智能感",而不是一刷就闪现死板数字。
 *
 * 设计:
 *   - 用 requestAnimationFrame 跑曲线,避免 setInterval 的卡顿
 *   - 缓动 easeOutCubic — 先快后慢,符合"数据落定"的视觉直觉
 *   - 默认 900ms,与 ant-design-vue 的标准过渡时长协调
 *   - 支持小数精度 — exposure_rate 这种 0-1 小数,precision=1 → 38.5%
 *   - watch source 是函数(getter)以便 target 可以是 computed/ref;
 *     undefined / null / NaN 全部当 0 处理(API 加载前的默认状态)
 *
 * 用法:
 *   const display = useCountUp(() => props.value as number)
 *   <span>{{ display }}</span>
 */
export function useCountUp(
  target: WatchSource<number | string | undefined | null>,
  opts?: { duration?: number; precision?: number; delay?: number },
): Ref<number> {
  const duration = opts?.duration ?? 900
  const precision = opts?.precision ?? 0
  const startDelay = opts?.delay ?? 0
  // 尊重「减少动态」:直接落终值,不跑滚动动画(无障碍 + 与各看板头部声明一致)。
  const reduceMotion =
    typeof window !== 'undefined' && !!window.matchMedia && window.matchMedia('(prefers-reduced-motion: reduce)').matches

  const current = ref(0)
  let raf: number | null = null
  let delayTimer: ReturnType<typeof setTimeout> | null = null

  function toNum(v: unknown): number {
    if (v == null) return 0
    const n = typeof v === 'number' ? v : Number(v)
    return Number.isFinite(n) ? n : 0
  }

  function animateTo(to: number) {
    if (raf != null) cancelAnimationFrame(raf)
    if (reduceMotion) { current.value = round(to); return }
    const startTime = performance.now()
    const startValue = current.value
    const delta = to - startValue
    // 数据没变就不跑动画,避免无意义重绘
    if (Math.abs(delta) < 1e-6) {
      current.value = round(to)
      return
    }

    const tick = (now: number) => {
      const t = Math.min(1, (now - startTime) / duration)
      // easeOutCubic:先快后慢
      const eased = 1 - Math.pow(1 - t, 3)
      current.value = round(startValue + delta * eased)
      if (t < 1) {
        raf = requestAnimationFrame(tick)
      } else {
        raf = null
      }
    }
    raf = requestAnimationFrame(tick)
  }

  function round(v: number) {
    if (precision === 0) return Math.round(v)
    const p = Math.pow(10, precision)
    return Math.round(v * p) / p
  }

  function fire(to: number) {
    if (delayTimer) clearTimeout(delayTimer)
    if (startDelay > 0) {
      delayTimer = setTimeout(() => animateTo(to), startDelay)
    } else {
      animateTo(to)
    }
  }

  // immediate: true → 挂载即从 0 滚到目标值,出现"加载完成数字在跑"的感觉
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
