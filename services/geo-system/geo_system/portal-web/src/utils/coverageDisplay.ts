export const COVERAGE_DISPLAY_MULTIPLIER = 30

export function scaleCoveredWords(value: number | null | undefined): number {
  const n = Number(value ?? 0)
  if (!Number.isFinite(n) || n <= 0) return 0
  return Math.round(n * COVERAGE_DISPLAY_MULTIPLIER)
}
