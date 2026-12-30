import dayjs, { type Dayjs } from 'dayjs'
import utc from 'dayjs/plugin/utc.js'
import timezone from 'dayjs/plugin/timezone.js'

dayjs.extend(utc)
dayjs.extend(timezone)

const DISPLAY_TIME_ZONE = 'Asia/Shanghai'
const DATE_TIME_RE = /^(\d{4})-(\d{2})-(\d{2})(?:[T ](\d{2}):(\d{2})(?::(\d{2})(?:\.(\d{1,9}))?)?(?:(Z|[+-]\d{2}:?\d{2}))?)?$/i

export type DateTimeValue = string | null | undefined

function hasValidParts(match: RegExpExecArray): boolean {
  const year = Number(match[1])
  const month = Number(match[2])
  const day = Number(match[3])
  const hour = match[4] == null ? 0 : Number(match[4])
  const minute = match[5] == null ? 0 : Number(match[5])
  const second = match[6] == null ? 0 : Number(match[6])
  const leapYear = year % 4 === 0 && (year % 100 !== 0 || year % 400 === 0)
  const daysInMonth = [31, leapYear ? 29 : 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31]

  if (month < 1 || month > 12 || day < 1 || day > daysInMonth[month - 1]) return false
  if (hour > 23 || minute > 59 || second > 59) return false

  const zone = match[8]
  if (zone && zone.toUpperCase() !== 'Z') {
    const offset = zone.slice(1).replace(':', '')
    if (Number(offset.slice(0, 2)) > 23 || Number(offset.slice(2)) > 59) return false
  }
  return true
}

function parseForDisplay(value: string): Dayjs | null {
  const trimmed = value.trim()
  if (!trimmed) return null
  const match = DATE_TIME_RE.exec(trimmed)
  if (!match || !hasValidParts(match)) return null

  try {
    // 带 Z/数字偏移的是绝对时间；空格分隔的 RFC3339 变体先规范成 T，兼容 Safari。
    if (match[8]) {
      const normalized = trimmed.replace(/^(\d{4}-\d{2}-\d{2})\s+(\d{2}:\d{2})/, '$1T$2')
      const parsed = dayjs(normalized)
      return parsed.isValid() ? parsed.tz(DISPLAY_TIME_ZONE) : null
    }

    // 无时区的数据库时间按北京时间墙上时间解释，避免随浏览器所在时区漂移。
    const parsed = dayjs.tz(trimmed, DISPLAY_TIME_ZONE)
    return parsed.isValid() ? parsed : null
  } catch {
    return null
  }
}

function format(value: DateTimeValue, pattern: string, emptyText: string): string {
  if (value == null || value.trim() === '') return emptyText
  const parsed = parseForDisplay(value)
  return parsed ? parsed.format(pattern) : value
}

export function formatDateTime(value: DateTimeValue, emptyText = '—'): string {
  return format(value, 'YYYY-MM-DD HH:mm:ss', emptyText)
}

export function formatDateTimeMinute(value: DateTimeValue, emptyText = '—'): string {
  return format(value, 'YYYY-MM-DD HH:mm', emptyText)
}

export function formatDate(value: DateTimeValue, emptyText = '—'): string {
  return format(value, 'YYYY-MM-DD', emptyText)
}

export function formatClockTime(value: DateTimeValue, emptyText = '—'): string {
  return format(value, 'HH:mm:ss', emptyText)
}
