/** Douyin Life's statistics calendar follows the merchant's Asia/Shanghai day. */
export function shanghaiDateRange(days: number, now = new Date()): { start: string; end: string } {
  if (!Number.isInteger(days) || days < 1) throw new RangeError('days must be a positive integer')
  const parts = new Intl.DateTimeFormat('en-US', {
    timeZone: 'Asia/Shanghai', year: 'numeric', month: '2-digit', day: '2-digit',
  }).formatToParts(now)
  const part = (name: string) => Number(parts.find((item) => item.type === name)?.value)
  const end = new Date(Date.UTC(part('year'), part('month') - 1, part('day') - 1))
  const start = new Date(end)
  start.setUTCDate(start.getUTCDate() - days + 1)
  return { start: start.toISOString().slice(0, 10), end: end.toISOString().slice(0, 10) }
}
