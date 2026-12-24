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
import type { StatusBadgeProps } from '@/components/status-badge'
import { getCurrencyDisplay } from '@/lib/currency'
import { formatTimestampToDate } from '@/lib/format'

import { PAYMENT_TYPES } from '../constants'
import type { TopupStatus } from '../types'

// ============================================================================
// Billing Utility Functions
// ============================================================================

interface StatusConfig {
  variant: StatusBadgeProps['variant']
  label: string
}

/**
 * Status badge configuration
 */
export const STATUS_CONFIG: Record<TopupStatus, StatusConfig> = {
  success: {
    variant: 'success',
    label: 'Success',
  },
  pending: {
    variant: 'warning',
    label: 'Pending',
  },
  failed: { variant: 'danger', label: 'Failed' },
  expired: {
    variant: 'danger',
    label: 'Expired',
  },
  // 已收到付款但尚未入账的订单需人工核对，不能显示成普通待付款状态。
  paid_review: {
    variant: 'warning',
    label: 'Paid, awaiting review',
  },
}

/**
 * Preserve unrecognized historical order states rather than showing them as pending.
 */
export function getStatusConfig(status: TopupStatus): StatusConfig {
  return Object.hasOwn(STATUS_CONFIG, status)
    ? STATUS_CONFIG[status]
    : { variant: 'neutral', label: status || 'Unknown' }
}

/**
 * Payment method display names
 */
export const PAYMENT_METHOD_NAMES: Record<string, string> = {
  [PAYMENT_TYPES.VIBE]: 'Vibe Pay points',
  stripe: 'Stripe',
  alipay: 'Alipay',
  alipay_official: 'Alipay',
  wxpay: 'WeChat Pay',
  waffo: 'Waffo',
}

/**
 * 以零售钱包的人民币单位显示已记录金额，沿用充值总览的 2 到 6 位小数，不再套用当前支付汇率。
 * @param value 账本额度或支付凭证的分值；缺失时不能展示为零元。
 * @param unit 一元对应的原始单位数，钱包默认取站点配置，实付分值必须传 100。
 * @return 与充值总览一致的金额或缺失占位符。
 */
export function formatRechargeAmount(
  value: number | undefined,
  unit: number = getCurrencyDisplay().config.quotaPerUnit
): string {
  if (value == null || !(unit > 0)) return '—'
  return `¥${(value / unit).toLocaleString('zh-CN', {
    minimumFractionDigits: 2,
    maximumFractionDigits: 6,
  })}`
}

/**
 * Get payment method display name
 */
export function getPaymentMethodName(
  method: string,
  t?: (key: string) => string
): string {
  const name = PAYMENT_METHOD_NAMES[method] || method
  return t ? t(name) : name
}

/**
 * Format timestamp to readable date string
 */
export function formatTimestamp(timestamp: number): string {
  return formatTimestampToDate(timestamp)
}
