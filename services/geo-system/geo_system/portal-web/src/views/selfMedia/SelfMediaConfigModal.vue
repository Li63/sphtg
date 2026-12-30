<template>
  <a-modal
    :open="open"
    :title="`${platform?.name || account?.platform_code || ''} · 发布参数`"
    ok-text="保存"
    cancel-text="取消"
    :confirm-loading="saving"
    :ok-button-props="{ disabled: !fields.length }"
    @ok="save"
    @cancel="close"
  >
    <a-alert
      v-if="account?.platform_code === 'lieju'"
      type="warning"
      show-icon
      class="mb-3"
      message="分类代码均已改为下拉选择；联系电话和业务地址仍按实际资料输入"
      description="电话和地址无法做成公共选项，会加密保存且不回显明文；已保存的敏感项留空即保持不变。"
    />
    <a-empty v-if="!fields.length" description="该平台无需额外发布参数" />
    <a-form v-else layout="vertical">
      <a-form-item
        v-for="field in fields"
        :key="field.key"
        :label="field.label"
        :required="fieldNeedsValue(field)"
        :help="field.help"
      >
        <template v-if="isLieju && isLiejuCascadeField(field.key)">
          <a-select
            v-model:value="form[field.key]"
            show-search
            allow-clear
            option-filter-prop="label"
            :disabled="!canLoadLiejuField(form, field.key) || (liejuState(field.key).loaded && !liejuState(field.key).applicable)"
            :loading="liejuState(field.key).loading"
            :placeholder="liejuPlaceholder(field.key)"
            :not-found-content="liejuNotFoundText(field.key)"
            :status="liejuState(field.key).error ? 'error' : undefined"
            @change="onLiejuFieldChange(field.key)"
          >
            <a-select-option
              v-for="option in liejuState(field.key).items"
              :key="option.value"
              :value="option.value"
              :label="option.label"
            >
              {{ option.label }}
            </a-select-option>
          </a-select>
          <div v-if="liejuState(field.key).loading" class="mt-1 text-xs text-gray-500">
            正在加载{{ LIEJU_FIELD_LABELS[field.key] }}选项…
          </div>
          <div
            v-else-if="liejuState(field.key).error"
            class="mt-1 flex items-center gap-1 text-xs text-red-500"
          >
            <span>{{ liejuState(field.key).error }}</span>
            <a-button type="link" size="small" class="h-auto p-0" @click="loadLiejuOptions(field.key)">
              重试
            </a-button>
          </div>
          <div
            v-else-if="!canLoadLiejuField(form, field.key)"
            class="mt-1 text-xs text-gray-500"
          >
            {{ liejuPrerequisiteText(field.key) }}
          </div>
          <div
            v-else-if="liejuState(field.key).loaded && !liejuState(field.key).items.length"
            class="mt-1 text-xs text-amber-600"
          >
            {{ liejuEmptyStateText(field.key, liejuState(field.key).applicable) }}
          </div>
        </template>
        <template v-else-if="field.dynamic">
          <a-select
            v-model:value="form[field.key]"
            show-search
            allow-clear
            option-filter-prop="label"
            :loading="dynamicState(field.key).loading"
            :disabled="!canLoadDynamicField(field.key) || (dynamicState(field.key).loaded && !dynamicState(field.key).applicable)"
            :placeholder="field.placeholder || `请选择或搜索${field.label}`"
            :not-found-content="dynamicNotFoundText(field)"
            :status="dynamicState(field.key).error ? 'error' : undefined"
            @dropdown-visible-change="(visible: boolean) => visible && loadDynamicOptions(field.key)"
          >
            <a-select-option
              v-for="option in dynamicState(field.key).items"
              :key="option.value"
              :value="option.value"
              :label="option.label"
            >
              {{ option.label }}
            </a-select-option>
          </a-select>
          <div v-if="dynamicState(field.key).loading" class="mt-1 text-xs text-gray-500">
            正在从平台加载{{ field.label }}…
          </div>
          <div
            v-else-if="dynamicState(field.key).error"
            class="mt-1 flex items-center gap-1 text-xs text-red-500"
          >
            <span>{{ dynamicState(field.key).error }}</span>
            <a-button type="link" size="small" class="h-auto p-0" @click="loadDynamicOptions(field.key)">
              重试
            </a-button>
          </div>
          <div
            v-else-if="dynamicState(field.key).loaded && !dynamicState(field.key).items.length"
            class="mt-1 text-xs text-amber-600"
          >
            当前账号没有可选{{ field.label }}
          </div>
        </template>
        <a-select
          v-else-if="field.type === 'select'"
          v-model:value="form[field.key]"
          :placeholder="field.placeholder || `请选择${field.label}`"
          show-search
          option-filter-prop="label"
          allow-clear
          :options="field.options || []"
          @change="onStaticFieldChange(field.key)"
        />
        <a-input
          v-else
          v-model:value="form[field.key]"
          :type="field.sensitive ? 'password' : 'text'"
          :autocomplete="field.sensitive ? 'new-password' : undefined"
          :placeholder="sensitivePlaceholder(field)"
          :maxlength="1000"
          :inputmode="field.numeric ? 'numeric' : 'text'"
        />
        <div v-if="field.sensitive && hasSensitiveValue(field.key)" class="mt-1 text-xs text-gray-500">
          已安全保存；留空不修改
        </div>
      </a-form-item>
    </a-form>
  </a-modal>
</template>

<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { message } from 'ant-design-vue'
import {
  selfMediaApi,
  type Account,
  type AccountConfigField,
  type AccountConfigOptionField,
  type Platform,
} from '@/api/selfMedia'
import {
  LIEJU_CASCADE_FIELDS,
  LIEJU_FIELD_LABELS,
  LIEJU_INITIAL_LOAD_ORDER,
  canLoadLiejuField,
  clearLiejuDownstream,
  createLiejuOptionState,
  isLiejuCascadeField,
  liejuDirectDependents,
  liejuDownstreamFields,
  liejuEmptyStateText,
  liejuFieldNeedsValue,
  loadLiejuFieldsSequentially,
  missingLiejuDependencies,
  liejuOptionParams,
  type LiejuCascadeField,
  type LiejuOptionState,
} from './liejuConfig'

const props = defineProps<{
  open: boolean
  account: Account | null
  platform: Platform | null
}>()

const emit = defineEmits<{
  (e: 'update:open', value: boolean): void
  (e: 'saved', config: Record<string, string>): void
}>()

const fields = computed(() => props.platform?.account_config_fields || [])
const isLieju = computed(
  () => (props.account?.platform_code || props.platform?.code || '') === 'lieju',
)
const form = reactive<Record<string, string>>({})
const saving = ref(false)
let liejuCascadeVersion = 0
const liejuOptions = reactive<Record<LiejuCascadeField, LiejuOptionState>>({
  city_code: createLiejuOptionState(),
  category_code: createLiejuOptionState(),
  zone_id: createLiejuOptionState(),
  street_id: createLiejuOptionState(),
  leibie: createLiejuOptionState(),
})
const dynamicOptions = reactive<Record<string, LiejuOptionState>>({})

watch(
  () => [props.open, props.account?.id, props.platform?.code] as const,
  ([open]) => {
    liejuCascadeVersion += 1
    resetLiejuOptionStates()
    resetDynamicOptionStates()
    if (!open) return
    for (const key of Object.keys(form)) delete form[key]
    const current = props.account?.extra_config || {}
    for (const field of fields.value) {
      // 敏感值永不从 API 回显；显示状态由 sensitive_config.has_value 提供。
      const saved = String(current[field.key] ?? '').trim()
      form[field.key] = field.sensitive ? '' : saved || field.default || ''
    }
    if (isLieju.value) void initializeLiejuOptions(liejuCascadeVersion)
    for (const field of fields.value) {
      if (field.dynamic && !(isLieju.value && isLiejuCascadeField(field.key))) {
        void loadDynamicOptions(field.key)
      }
    }
  },
  { immediate: true },
)

function liejuState(field: LiejuCascadeField): LiejuOptionState {
  return liejuOptions[field]
}

function resetLiejuOptionState(field: LiejuCascadeField) {
  const state = liejuOptions[field]
  state.requestId += 1
  state.items = []
  state.applicable = true
  state.required = false
  state.loading = false
  state.loaded = false
  state.error = ''
}

function resetLiejuOptionStates(fieldsToReset: readonly LiejuCascadeField[] = LIEJU_CASCADE_FIELDS) {
  for (const field of fieldsToReset) resetLiejuOptionState(field)
}

function dynamicState(key: string): LiejuOptionState {
  if (!dynamicOptions[key]) dynamicOptions[key] = createLiejuOptionState()
  return dynamicOptions[key]
}

function resetDynamicOptionStates() {
  for (const key of Object.keys(dynamicOptions)) {
    dynamicOptions[key].requestId += 1
    delete dynamicOptions[key]
  }
}

async function loadDynamicOptions(key: string) {
  const accountId = props.account?.id
  const field = fields.value.find((item) => item.key === key)
  if (
    !props.open ||
    !accountId ||
    !field?.dynamic ||
    !canLoadDynamicField(key) ||
    (isLieju.value && isLiejuCascadeField(key))
  ) return

  const state = dynamicState(key)
  if (state.loading || (state.loaded && !state.error)) return
  const requestId = state.requestId + 1
  state.requestId = requestId
  state.loading = true
  state.loaded = false
  state.error = ''
  try {
    const params = { field: key as AccountConfigOptionField } as const
    const { data } = await selfMediaApi.getAccountConfigOptions(
      accountId,
      props.account?.platform_code === 'taojianghu' && key === 'category_code'
        ? { ...params, topic_id: (form.topic_id || '').trim() }
        : params,
    )
    if (state.requestId !== requestId || props.account?.id !== accountId || !props.open) return
    const unique = new Map<string, string>()
    for (const option of data.items || []) {
      const label = String(option.label || '').trim()
      const value = String(option.value || '').trim()
      if (label && value && !unique.has(value)) unique.set(value, label)
    }
    state.items = Array.from(unique, ([value, label]) => ({ label, value }))
    state.applicable = data.applicable !== false
    state.required = data.required === true
    state.loaded = true
    const current = (form[key] || '').trim()
    if (!state.applicable || (current && !unique.has(current))) form[key] = ''
  } catch (error) {
    if (state.requestId !== requestId || props.account?.id !== accountId || !props.open) return
    state.items = []
    state.error = `加载${field.label}失败，请确认账号登录有效后重试`
    console.error(`[selfmedia] load ${props.account?.platform_code || 'platform'} ${key} options failed`, error)
  } finally {
    if (state.requestId === requestId) state.loading = false
  }
}

function dynamicNotFoundText(field: AccountConfigField): string {
  const state = dynamicState(field.key)
  if (state.loading) return `正在加载${field.label}…`
  if (state.error) return '加载失败，请点击下方重试'
  if (state.loaded && !state.applicable) return `当前条件无需选择${field.label}`
  return state.loaded ? `当前账号没有可选${field.label}` : `请选择${field.label}`
}

function canLoadDynamicField(key: string): boolean {
  if (props.account?.platform_code === 'taojianghu' && key === 'category_code') {
    return Boolean((form.topic_id || '').trim())
  }
  return true
}

function onStaticFieldChange(key: string) {
  if (props.account?.platform_code !== 'taojianghu' || key !== 'topic_id') return
  form.category_code = ''
  const state = dynamicState('category_code')
  state.requestId += 1
  state.items = []
  state.applicable = true
  state.required = false
  state.loading = false
  state.loaded = false
  state.error = ''
  void loadDynamicOptions('category_code')
}

async function initializeLiejuOptions(version: number) {
  await loadLiejuFieldsSequentially(
    LIEJU_INITIAL_LOAD_ORDER,
    (field) => canLoadLiejuField(form, field),
    loadLiejuOptions,
    () => version === liejuCascadeVersion && props.open && isLieju.value,
  )
}

async function loadLiejuOptions(field: LiejuCascadeField) {
  const accountId = props.account?.id
  if (!props.open || !accountId || !isLieju.value || !canLoadLiejuField(form, field)) return

  const state = liejuOptions[field]
  const requestId = state.requestId + 1
  state.requestId = requestId
  state.loading = true
  state.loaded = false
  state.error = ''
  try {
    const { data } = await selfMediaApi.getAccountConfigOptions(
      accountId,
      liejuOptionParams(form, field),
    )
    if (state.requestId !== requestId || props.account?.id !== accountId || !props.open) return
    const unique = new Map<string, string>()
    for (const option of data.items || []) {
      const label = String(option.label || '').trim()
      const value = String(option.value || '').trim()
      if (label && value && !unique.has(value)) unique.set(value, label)
    }
    state.items = Array.from(unique, ([value, label]) => ({ label, value }))
    state.applicable = data.applicable !== false
    state.required = data.required === true
    state.loaded = true
    const current = (form[field] || '').trim()
    if (!state.applicable || (current && !unique.has(current))) form[field] = ''
  } catch (error) {
    if (state.requestId !== requestId || props.account?.id !== accountId || !props.open) return
    state.items = []
    state.error = `加载${LIEJU_FIELD_LABELS[field]}失败，请重试`
    console.error(`[selfmedia] load lieju ${field} options failed`, error)
  } finally {
    if (state.requestId === requestId) state.loading = false
  }
}

function onLiejuFieldChange(field: LiejuCascadeField) {
  const version = ++liejuCascadeVersion
  clearLiejuDownstream(form, field)
  resetLiejuOptionStates(liejuDownstreamFields(field))
  void loadLiejuFieldsSequentially(
    liejuDirectDependents(field),
    (dependent) => canLoadLiejuField(form, dependent),
    loadLiejuOptions,
    () => version === liejuCascadeVersion && props.open && isLieju.value,
  )
}

function liejuPlaceholder(field: LiejuCascadeField): string {
  return `请选择或搜索${LIEJU_FIELD_LABELS[field]}`
}

function liejuPrerequisiteText(field: LiejuCascadeField): string {
  const missing = missingLiejuDependencies(form, field)
  return missing.length
    ? `请先选择${missing.map((key) => LIEJU_FIELD_LABELS[key]).join('、')}`
    : ''
}

function liejuNotFoundText(field: LiejuCascadeField): string {
  const state = liejuOptions[field]
  if (state.loading) return `正在加载${LIEJU_FIELD_LABELS[field]}…`
  if (state.error) return `加载失败，请点击下方重试`
  if (!canLoadLiejuField(form, field)) return liejuPrerequisiteText(field)
  return state.loaded ? liejuEmptyStateText(field) : `请选择${LIEJU_FIELD_LABELS[field]}`
}

function fieldNeedsValue(field: AccountConfigField): boolean {
  if (isLieju.value && isLiejuCascadeField(field.key)) {
    return liejuFieldNeedsValue(field.key, field.required, liejuOptions[field.key])
  }
  if (field.dynamic) {
    const state = dynamicState(field.key)
    return field.required || (state.loaded && state.applicable && state.required)
  }
  return field.required
}

function close() {
  if (!saving.value) emit('update:open', false)
}

async function save() {
  if (!props.account || !fields.value.length) return
  const missing = fields.value.find(
    (field) => fieldNeedsValue(field) && !(form[field.key] || '').trim() && !(field.sensitive && hasSensitiveValue(field.key)),
  )
  if (missing) {
    message.warning(`请填写${missing.label}`)
    return
  }
  const unresolved = fields.value.find((field) => {
    if (!field.dynamic) return false
    if (isLieju.value && isLiejuCascadeField(field.key)) {
      if (!canLoadLiejuField(form, field.key)) return false
      const state = liejuState(field.key)
      return state.loading || !state.loaded || Boolean(state.error)
    }
    if (!canLoadDynamicField(field.key)) return false
    const state = dynamicState(field.key)
    return state.loading || !state.loaded || Boolean(state.error)
  })
  if (unresolved) {
    message.warning(`请等待${unresolved.label}加载成功后再保存`)
    return
  }
  const invalid = fields.value.find((field) => {
    if (!field.dynamic) return false
    const state = isLieju.value && isLiejuCascadeField(field.key)
      ? liejuState(field.key)
      : dynamicState(field.key)
    const value = (form[field.key] || '').trim()
    return value !== '' && !state.items.some((item) => item.value === value)
  })
  if (invalid) {
    message.warning(`请从下拉列表重新选择${invalid.label}`)
    return
  }
  const payload: Record<string, string> = {}
  for (const field of fields.value) {
    const value = (form[field.key] || '').trim()
    // 敏感输入留空=保留已存值，不在请求中伪造占位符。
    if (!field.sensitive || value) payload[field.key] = value
  }
  saving.value = true
  try {
    const { data } = await selfMediaApi.setAccountPublishConfig(props.account.id, payload)
    message.success('发布参数已保存')
    emit('saved', data.config || payload)
    emit('update:open', false)
  } catch (e) {
    console.error('[selfmedia] save publish config failed', e)
  } finally {
    saving.value = false
  }
}

function hasSensitiveValue(key: string): boolean {
  return props.account?.sensitive_config?.[key]?.has_value === true
}

function sensitivePlaceholder(field: AccountConfigField): string | undefined {
  if (!field.sensitive) return field.placeholder
  return hasSensitiveValue(field.key) ? '留空保持已存值，输入新值可替换' : field.placeholder
}
</script>
