import type { AccountConfigOption, AccountConfigOptionsParams } from '@/api/selfMedia'

export const LIEJU_CASCADE_FIELDS = [
  'city_code',
  'category_code',
  'zone_id',
  'street_id',
  'leibie',
] as const

// 初始化优先恢复必填子类别，再读取可选的区域/街道，避免慢区域请求长期阻塞子类别。
export const LIEJU_INITIAL_LOAD_ORDER = [
  'city_code',
  'category_code',
  'leibie',
  'zone_id',
  'street_id',
] as const

export type LiejuCascadeField = (typeof LIEJU_CASCADE_FIELDS)[number]

export interface LiejuOptionState {
  items: AccountConfigOption[]
  applicable: boolean
  required: boolean
  loading: boolean
  loaded: boolean
  error: string
  requestId: number
}

export const LIEJU_FIELD_LABELS: Record<LiejuCascadeField, string> = {
  city_code: '城市',
  category_code: '末级栏目',
  zone_id: '区域',
  street_id: '街道',
  leibie: '子类别',
}

export const LIEJU_FIELD_DEPENDENCIES: Record<LiejuCascadeField, LiejuCascadeField[]> = {
  city_code: [],
  category_code: ['city_code'],
  zone_id: ['city_code', 'category_code'],
  street_id: ['city_code', 'category_code', 'zone_id'],
  // 街道是可选项；子类别由栏目决定，不能被缺失的 street_id 阻塞。
  leibie: ['city_code', 'category_code'],
}

const LIEJU_INVALIDATED_FIELDS: Record<LiejuCascadeField, LiejuCascadeField[]> = {
  city_code: ['category_code', 'zone_id', 'street_id', 'leibie'],
  category_code: ['zone_id', 'street_id', 'leibie'],
  zone_id: ['street_id'],
  street_id: [],
  leibie: [],
}

const LIEJU_DIRECT_DEPENDENTS: Record<LiejuCascadeField, LiejuCascadeField[]> = {
  city_code: ['category_code'],
  // 同一账号的真站发现必须串行；栏目选中后先加载必填子类别。
  category_code: ['leibie', 'zone_id'],
  zone_id: ['street_id'],
  street_id: [],
  leibie: [],
}

export function isLiejuCascadeField(key: string): key is LiejuCascadeField {
  return (LIEJU_CASCADE_FIELDS as readonly string[]).includes(key)
}

export function liejuDownstreamFields(field: LiejuCascadeField): LiejuCascadeField[] {
  return [...LIEJU_INVALIDATED_FIELDS[field]]
}

export function liejuDirectDependents(field: LiejuCascadeField): LiejuCascadeField[] {
  return [...LIEJU_DIRECT_DEPENDENTS[field]]
}

export async function loadLiejuFieldsSequentially(
  fields: readonly LiejuCascadeField[],
  canLoad: (field: LiejuCascadeField) => boolean,
  load: (field: LiejuCascadeField) => Promise<void>,
  isCurrent: () => boolean = () => true,
): Promise<void> {
  for (const field of fields) {
    if (!isCurrent()) return
    if (canLoad(field)) await load(field)
  }
}

export function clearLiejuDownstream(form: Record<string, string>, field: LiejuCascadeField): void {
  for (const key of liejuDownstreamFields(field)) form[key] = ''
}

export function canLoadLiejuField(
  form: Record<string, string>,
  field: LiejuCascadeField,
): boolean {
  return LIEJU_FIELD_DEPENDENCIES[field].every((key) => Boolean((form[key] || '').trim()))
}

export function missingLiejuDependencies(
  form: Record<string, string>,
  field: LiejuCascadeField,
): LiejuCascadeField[] {
  return LIEJU_FIELD_DEPENDENCIES[field].filter((key) => !(form[key] || '').trim())
}

/** 后端只接受这三个父级 query；未选择的父级不发送空字符串。 */
export function liejuOptionParams(
  form: Record<string, string>,
  field: LiejuCascadeField,
): AccountConfigOptionsParams {
  const params: AccountConfigOptionsParams = { field }
  for (const key of LIEJU_FIELD_DEPENDENCIES[field]) {
    const value = (form[key] || '').trim()
    if (!value) continue
    if (key === 'city_code') params.city_code = value
    if (key === 'category_code') params.category_code = value
    if (key === 'zone_id') params.zone_id = value
  }
  return params
}

export function createLiejuOptionState(): LiejuOptionState {
  return {
    items: [],
    applicable: true,
    required: false,
    loading: false,
    loaded: false,
    error: '',
    requestId: 0,
  }
}

export function liejuFieldNeedsValue(
  field: LiejuCascadeField,
  declaredRequired: boolean,
  state: LiejuOptionState,
): boolean {
  if (declaredRequired) return true
  return field === 'leibie' && state.loaded && !state.error && state.applicable && state.required
}

export function liejuEmptyStateText(field: LiejuCascadeField, applicable = true): string {
  return field === 'leibie' && !applicable
    ? '当前栏目没有子类别，无需选择'
    : `当前上级条件下暂无可选${LIEJU_FIELD_LABELS[field]}`
}
