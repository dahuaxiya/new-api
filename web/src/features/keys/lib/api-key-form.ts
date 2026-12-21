/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import type { TFunction } from 'i18next'
import { z } from 'zod'

import type {
  RetailCatalog,
  RetailModelMapping,
} from '@/features/channels/retail-pricing-api'
import { getCurrencyDisplay } from '@/lib/currency'
import { parseQuotaFromDollars, quotaUnitsToDollars } from '@/lib/format'

import { DEFAULT_GROUP } from '../constants'
import type { ApiKey, ApiKeyFormData } from '../types'

// ============================================================================
// Form Schema
// ============================================================================

export const maxMappings = 20

/** 新建和编辑共用同一份可选目录及提交条件。原名可以是旧客户端使用的别名，目标必须在组内可售。 */
export function retailMappingDraft(
  product: RetailCatalog['products'][number] | undefined,
  rules: RetailModelMapping[],
  t: TFunction
) {
  const models = (product?.models ?? [])
    .filter((model) => !model.kind || model.kind === 'text')
    .map((model) => model.id)
  const sources = new Set<string>()
  const errors = rules.map(({ source, target }) => {
    if (source && !/^[A-Za-z0-9_.:/-]{1,100}$/.test(source)) {
      return t('Invalid model mapping format')
    }
    if (source && sources.has(source)) {
      return t('Duplicate source model mappings are not allowed')
    }
    sources.add(source)
    if (target && !models.includes(target)) return t('Model unavailable')
    if (target && target === source) {
      return t('Choose a different target model.')
    }
    return ''
  })
  // 空行是尚未完成的编辑，不能静默丢弃后保存，否则可能覆盖原有规则。
  const valid =
    rules.length <= maxMappings &&
    rules.every((rule, index) => rule.source && rule.target && !errors[index])
  return { models, rules, errors, valid }
}

/** Validate basic key settings; retail product permissions and spending limits are checked at the atomic save boundary.
 * @param t Current locale translator for field errors.
 * @param maxAutoGroups Maximum legacy Auto routes; unrelated to retail call groups.
 * @return Schema for the first creation step and existing key metadata edits.
 */
export function getApiKeyFormSchema(t: TFunction, maxAutoGroups = 5) {
  const autoGroupLimit =
    Number.isInteger(maxAutoGroups) && maxAutoGroups > 0 ? maxAutoGroups : 5

  return z
    .object({
      name: z.string().min(1, t('Please enter a name')),
      call_product_id: z.string().optional(),
      // 编辑中允许未填完的行。新建和改组使用同一套目录校验，避免两处允许的模型不同。
      model_mappings: z
        .array(z.object({ source: z.string(), target: z.string() }))
        .optional(),
      remain_quota_dollars: z.number().optional(),
      expired_time: z.date().optional(),
      unlimited_quota: z.boolean(),
      model_limits: z.array(z.string()),
      allow_ips: z.string().optional(),
      allow_user_quota_query: z.boolean(),
      hosting_seat_id: z.string().optional(),
      service_mode: z.enum(['', 'hosting', 'retail']),
      group: z.string().optional(),
      auto_groups_mode: z.enum(['inherit', 'custom']),
      auto_groups: z.array(z.string()),
      cross_group_retry: z.boolean().optional(),
      tokenCount: z.number().min(1).optional(),
    })
    .superRefine((data, ctx) => {
      if (data.service_mode !== 'retail' && data.group === 'auto') {
        if (
          data.auto_groups_mode === 'custom' &&
          data.auto_groups.length === 0
        ) {
          ctx.addIssue({
            code: 'custom',
            path: ['auto_groups'],
            message: t(
              'Select at least one Auto group or restore global Auto.'
            ),
          })
        }

        if (data.auto_groups.length > autoGroupLimit) {
          ctx.addIssue({
            code: 'custom',
            path: ['auto_groups'],
            message: t('Select at most {{max}} Auto groups', {
              max: autoGroupLimit,
            }),
          })
        }

        if (new Set(data.auto_groups).size !== data.auto_groups.length) {
          ctx.addIssue({
            code: 'custom',
            path: ['auto_groups'],
            message: t('Auto groups must not contain duplicates'),
          })
        }
      }

      if (data.unlimited_quota) {
        return
      }

      if (
        data.remain_quota_dollars === undefined ||
        data.remain_quota_dollars < 0
      ) {
        ctx.addIssue({
          code: 'custom',
          path: ['remain_quota_dollars'],
          message: t('Quota must be zero or greater'),
        })
      }
    })
}

export type ApiKeyFormValues = z.infer<ReturnType<typeof getApiKeyFormSchema>>

// ============================================================================
// Form Defaults
// ============================================================================

export const API_KEY_FORM_DEFAULT_VALUES: ApiKeyFormValues = {
  name: '',
  service_mode: '',
  remain_quota_dollars: 10,
  expired_time: undefined,
  unlimited_quota: true,
  model_limits: [],
  allow_ips: '',
  allow_user_quota_query: true,
  group: DEFAULT_GROUP,
  auto_groups_mode: 'inherit',
  auto_groups: [],
  cross_group_retry: true,
  tokenCount: 1,
}

export function getApiKeyFormDefaultValues(
  defaultUseAutoGroup: boolean
): ApiKeyFormValues {
  return {
    ...API_KEY_FORM_DEFAULT_VALUES,
    group: defaultUseAutoGroup ? 'auto' : DEFAULT_GROUP,
    auto_groups_mode: 'inherit',
    auto_groups: [],
    cross_group_retry: defaultUseAutoGroup,
  }
}

// ============================================================================
// Form Data Transformation
// ============================================================================

/**
 * Convert the retail lifetime cap in wallet yuan independently of the legacy display currency.
 * @param data Validated form values.
 * @return Token request with an explicit lifetime limit for capped retail keys.
 */
export function transformFormDataToPayload(
  data: ApiKeyFormValues
): ApiKeyFormData {
  const retail = data.service_mode === 'retail'
  const amount = data.remain_quota_dollars ?? 0
  const total = Math.round(amount * getCurrencyDisplay().config.quotaPerUnit)
  return {
    ...(retail && !data.unlimited_quota ? { retail_total_quota: total } : {}),
    name: data.name,
    remain_quota:
      data.unlimited_quota || retail
        ? 0
        : parseQuotaFromDollars(data.remain_quota_dollars || 0),
    expired_time: data.expired_time
      ? Math.floor(data.expired_time.getTime() / 1000)
      : -1,
    unlimited_quota: data.unlimited_quota,
    model_limits_enabled: data.model_limits.length > 0,
    model_limits: data.model_limits.join(','),
    allow_ips: data.allow_ips || '',
    allow_user_quota_query: data.allow_user_quota_query,
    hosting_seat_id:
      data.service_mode === 'retail'
        ? undefined
        : data.hosting_seat_id || undefined,
    service_mode: data.service_mode,
    group: data.service_mode === 'retail' ? '' : data.group || '',
    auto_groups:
      data.service_mode !== 'retail' &&
      data.group === 'auto' &&
      data.auto_groups_mode === 'custom'
        ? data.auto_groups
        : [],
    cross_group_retry:
      data.service_mode !== 'retail' && data.group === 'auto'
        ? !!data.cross_group_retry
        : false,
  }
}

/**
 * Restore the original cap including pending usage so saving unrelated edits cannot top it up.
 * @param apiKey Persisted key from the owner’s list.
 * @param availableAutoGroups Selectable legacy routes.
 * @param maxAutoGroups Maximum legacy route count.
 * @return Editable form values in the appropriate currency.
 */
export function transformApiKeyToFormDefaults(
  apiKey: ApiKey,
  availableAutoGroups: string[] = [],
  maxAutoGroups = 5
): ApiKeyFormValues {
  const availableSet = new Set(availableAutoGroups)
  const storedAutoGroups = apiKey.auto_groups ?? []
  const autoGroups = storedAutoGroups
    .filter((group) => availableSet.has(group))
    .slice(0, Math.max(0, maxAutoGroups))
  const autoGroupsMode = storedAutoGroups.length > 0 ? 'custom' : 'inherit'

  // 零售 Key 编辑的是累计额度，恢复表单时要包括已消耗和预扣的额度。
  let quotaAmount = 0
  if (!apiKey.unlimited_quota) {
    quotaAmount =
      apiKey.service_mode === 'retail'
        ? (apiKey.remain_quota + apiKey.used_quota) /
          getCurrencyDisplay().config.quotaPerUnit
        : quotaUnitsToDollars(apiKey.remain_quota)
  }
  return {
    name: apiKey.name,
    remain_quota_dollars: quotaAmount,
    expired_time:
      apiKey.expired_time > 0
        ? new Date(apiKey.expired_time * 1000)
        : undefined,
    unlimited_quota: apiKey.unlimited_quota,
    model_limits: apiKey.model_limits
      ? apiKey.model_limits.split(',').filter(Boolean)
      : [],
    allow_ips: apiKey.allow_ips || '',
    allow_user_quota_query: !!apiKey.allow_user_quota_query,
    hosting_seat_id: apiKey.hosting_seat_id || undefined,
    service_mode: apiKey.service_mode || '',
    group: apiKey.group || DEFAULT_GROUP,
    auto_groups_mode: autoGroupsMode,
    auto_groups: autoGroups,
    cross_group_retry: !!apiKey.cross_group_retry,
    tokenCount: 1,
  }
}
