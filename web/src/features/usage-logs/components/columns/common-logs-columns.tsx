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
import type { ColumnDef } from '@tanstack/react-table'
import { ChevronRight, GitBranch, Sparkles, KeyRound } from 'lucide-react'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { StatusBadge, type StatusBadgeProps } from '@/components/status-badge'
import { Avatar, AvatarFallback } from '@/components/ui/avatar'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover'
import {
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { usePricingData } from '@/features/pricing/hooks/use-pricing-data'
import {
  normalizeTierLabel,
  parseTaskTiersFromExpr,
} from '@/features/pricing/lib/billing-expr'
import {
  formatTaskUsageUnitPrice,
  getTaskUsagePriceUnitLabelKey,
} from '@/features/pricing/lib/dynamic-price'
import { pluginUsageSchema } from '@/features/pricing/lib/plugin-pricing'
import { taskUsageUnitLabel } from '@/features/pricing/lib/task-price-display'
import type { BillingUsageSchema } from '@/features/pricing/types'
import { getUserAvatarFallback, getUserAvatarStyle } from '@/lib/avatar'
import { formatBillingCurrencyFromUSD } from '@/lib/currency'
import {
  formatUsageLogQuota,
  formatTimestampToDate,
  formatPercent,
} from '@/lib/format'
import { cn } from '@/lib/utils'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { LOG_TYPE_ALL_VALUE } from '../../constants'
import type { UsageLog } from '../../data/schema'
import {
  formatModelName,
  decodeBillingExprB64,
  getTieredBillingSummary,
  getReasoningEffortVariant,
  hasAnyCacheTokens,
  parseLogOther,
  isViolationFeeLog,
  logTokenName,
  renderAuditContent,
  renderLogContent,
} from '../../lib/format'
import {
  isRetailLog,
  logCacheHitRate,
  retailLogPriceEntries,
} from '../../lib/log-billing'
import {
  isDisplayableLogType,
  isTimingLogType,
  getLogTypeConfig,
  isPerCallBilling,
} from '../../lib/utils'
import type { LogOtherData } from '../../types'
import { DetailsDialog } from '../dialogs/details-dialog'
import { LogBreakdown } from '../log-breakdown'
import { LogCostDisplay } from '../log-cost-display'
import {
  LogBadgeFilter,
  LogFilterValue,
  LogMetadataFilter,
} from '../log-filter-value'
import { ModelBadge } from '../model-badge'
import { RequestPluginLogMarker } from '../request-plugin-record'
import { StudioLogArtifact } from '../studio-log-artifact'
import { TimingMetricsCell, StreamTpsCell } from '../timing-metrics-cell'
import { useUsageLogsContext } from '../usage-logs-provider'

interface DetailSegment {
  text: string
  muted?: boolean
  danger?: boolean
}

function formatRatioCompact(ratio: number | undefined): string {
  if (ratio == null || !Number.isFinite(ratio)) return '-'
  return ratio % 1 === 0
    ? String(ratio)
    : ratio.toFixed(4).replace(/\.?0+$/, '')
}

/**
 * 读取普通日志结算时使用的倍率，零售日志由分组组件单独读取销售凭据。
 * @param other 该条日志的历史计费信息。
 * @return 专属倍率优先，保留真实的零倍率和原价，缺失时不推算。
 */
function getGroupRatio(other: LogOtherData | null): number | null {
  if (isRetailLog(other)) return null
  // -1 表示未设置专属倍率，不能把 0 也当作未设置。
  const userGroupRatio = other?.user_group_ratio
  if (
    userGroupRatio != null &&
    userGroupRatio >= 0 &&
    Number.isFinite(userGroupRatio)
  ) {
    return userGroupRatio
  }

  const groupRatio = other?.group_ratio
  if (groupRatio != null && groupRatio >= 0 && Number.isFinite(groupRatio)) {
    return groupRatio
  }

  return null
}

function buildDetailSegments(
  log: UsageLog,
  other: LogOtherData | null,
  t: (key: string, opts?: Record<string, unknown>) => string,
  isAdmin: boolean,
  language: string,
  usageSchema?: BillingUsageSchema
): DetailSegment[] {
  const segments = buildTypeDetailSegments(log, other, t, language, usageSchema)
  const adminSegments: DetailSegment[] = []
  // Quota saturation is a rare, admin-only anomaly marker; surface it first
  // and in danger styling so it stands out on the related billing log. The
  // backend already strips admin_info for non-admins; gate on isAdmin too as
  // defense in depth so the marker never leaks if that changes.
  if (isAdmin && other?.admin_info?.quota_saturation) {
    adminSegments.push({ text: t('Quota clamped'), danger: true })
  }
  return [...adminSegments, ...segments]
}

/** Build a log summary from recorded billing metadata, preserving the snapshot currency.
 * @param log Historical log and usage counts used to select its price tier.
 * @param other Parsed metadata, or null for older records without details.
 * @param t Translation function for user-visible labels.
 * @param language Interface language used by existing billing previews.
 * @param usageSchema Optional task schema for dynamic billing summaries.
 * @return Summary segments shown by the details button.
 */
function buildTypeDetailSegments(
  log: UsageLog,
  other: LogOtherData | null,
  t: (key: string, opts?: Record<string, unknown>) => string,
  language: string,
  usageSchema?: BillingUsageSchema
): DetailSegment[] {
  // Top-up, audit, and login logs can carry a localized operation descriptor.
  if (log.type === 1 || log.type === 3 || log.type === 7) {
    const text =
      renderAuditContent(other, t, log.display_name) ??
      renderLogContent(other, t)
    return text ? [{ text }] : []
  }

  if (log.type === 6) {
    return [{ text: t('Async task refund') }]
  }

  if (log.type !== 2) return []

  const isViolation = isViolationFeeLog(other)
  if (isViolation) {
    const segments: DetailSegment[] = []
    segments.push({ text: t('Violation Fee'), danger: true })
    if (other?.violation_fee_code) {
      segments.push({
        text: other.violation_fee_code,
        muted: true,
      })
    }
    segments.push({
      text: `${t('Fee')}: ${formatUsageLogQuota(other?.fee_quota ?? log.quota)}`,
      muted: true,
    })
    return segments
  }

  if (!other) return []

  if (isRetailLog(other)) {
    const prices = retailLogPriceEntries(log, other)
    return prices.length > 0
      ? [
          {
            text: prices
              .slice(0, 2)
              .map((entry) => `${t(entry.label)} ${entry.value}`)
              .join(' · '),
          },
          ...prices.slice(2).map((entry) => ({
            text: `${t(entry.label)} ${entry.value}`,
            muted: true,
          })),
        ]
      : [{ text: t('Unit price not recorded'), muted: true }]
  }

  const segments: DetailSegment[] = []

  const priceOpts = { digitsLarge: 4, digitsSmall: 6, abbreviate: false }
  const formatPrice = (price: number) =>
    `${formatBillingCurrencyFromUSD(price, priceOpts)}/M`
  const formatPriceCompact = (price: number) =>
    formatBillingCurrencyFromUSD(price, priceOpts)
  const formatPriceList = (prices: string[], showUnit: boolean) => {
    const text = prices.join(' / ')
    return showUnit ? `${text}/M` : text
  }
  const isTieredExpr = other.billing_mode === 'tiered_expr'
  const tieredSummary = getTieredBillingSummary(other, log.model_name)
  if (isTieredExpr && other.is_task) {
    const tiers = parseTaskTiersFromExpr(
      decodeBillingExprB64(other.expr_b64),
      usageSchema,
      true
    )
    const tier = tiers.find(
      (entry) =>
        Boolean(other.matched_tier) &&
        normalizeTierLabel(entry.label) ===
          normalizeTierLabel(other.matched_tier)
    )
    if (tier) {
      const prices = Object.entries(tier.unitPrices).map(([field, price]) => {
        const definition = usageSchema?.[field]
        const unitKey = getTaskUsagePriceUnitLabelKey(definition?.unit)
        const unitLabel = taskUsageUnitLabel(definition, language, t(unitKey))
        return `${field} ${formatTaskUsageUnitPrice(price, { tokenUnit: 'M' })}/${unitLabel}`
      })
      if (tier.constant > 0) {
        prices.push(
          `${t('Additional charge')} ${formatTaskUsageUnitPrice(tier.constant, { tokenUnit: 'M' })}/${t('request')}`
        )
      }
      segments.push({
        text: `${tier.label || t('Default')} · ${prices.join(' · ')}`,
      })
    } else {
      segments.push({
        text: `${t('Dynamic Pricing')} · ${other.matched_tier || t('Special billing expression')}`,
        muted: true,
      })
    }
  } else if (isTieredExpr) {
    if (tieredSummary) {
      const baseEntries = tieredSummary.priceEntries
        .filter((entry) => ['inputPrice', 'outputPrice'].includes(entry.field))
        .map((entry) => formatPriceCompact(entry.price))
      if (baseEntries.length > 0) {
        const tierLabel = tieredSummary.tier.label || t('Default')
        segments.push({
          text: `${tierLabel} · ${formatPriceList(baseEntries, true)}`,
        })
      }

      const cacheEntries = tieredSummary.priceEntries
        .filter((entry) =>
          [
            'cacheReadPrice',
            'cacheCreatePrice',
            'cacheCreate1hPrice',
            'cacheCreate12hPrice',
          ].includes(entry.field)
        )
        .map((entry) => {
          return `${t(entry.shortLabel)} ${formatPrice(entry.price)}`
        })
      if (cacheEntries.length > 0) {
        segments.push({
          text: cacheEntries.join(' · '),
          muted: true,
        })
      }

      const otherEntries = tieredSummary.priceEntries
        .filter(
          (entry) =>
            ![
              'inputPrice',
              'outputPrice',
              'cacheReadPrice',
              'cacheCreatePrice',
              'cacheCreate1hPrice',
              'cacheCreate12hPrice',
            ].includes(entry.field)
        )
        .map((entry) =>
          entry.unit
            ? `${tieredSummary.tier.label || t('Default')} · ${t(entry.shortLabel)} ${formatPriceCompact(entry.price)}/${t(entry.unit)}`
            : `${t(entry.shortLabel)} ${formatPrice(entry.price)}`
        )
      if (otherEntries.length > 0) {
        segments.push({
          text: otherEntries.join(' · '),
          muted: true,
        })
      }
    } else {
      segments.push({
        text: `${t('Dynamic Pricing')} · ${other.matched_tier || t('Special billing expression')}`,
        muted: true,
      })
    }
  } else {
    const modelPrice = other.model_price
    const isPerCall = isPerCallBilling(modelPrice)
    if (isPerCall && modelPrice != null) {
      segments.push({
        text: `${t('Per-call')} · ${formatBillingCurrencyFromUSD(modelPrice, priceOpts)}`,
      })
    } else if (other.model_ratio != null) {
      const inputPriceUSD = other.model_ratio * 2.0
      const baseEntries = [formatPriceCompact(inputPriceUSD)]
      if (other.completion_ratio != null) {
        baseEntries.push(
          formatPriceCompact(inputPriceUSD * other.completion_ratio)
        )
      }
      segments.push({
        text: `${t('Standard')} · ${formatPriceList(baseEntries, true)}`,
      })

      if (hasAnyCacheTokens(other)) {
        const cacheEntries = [
          other.cache_ratio != null && other.cache_ratio !== 1
            ? formatPriceCompact(inputPriceUSD * other.cache_ratio)
            : null,
          other.cache_creation_ratio != null && other.cache_creation_ratio !== 1
            ? formatPriceCompact(inputPriceUSD * other.cache_creation_ratio)
            : null,
          other.cache_creation_ratio_1h != null &&
          other.cache_creation_ratio_1h !== 0
            ? formatPriceCompact(inputPriceUSD * other.cache_creation_ratio_1h)
            : null,
          other.cache_creation_ratio_12h != null &&
          other.cache_creation_ratio_12h !== 0
            ? formatPriceCompact(inputPriceUSD * other.cache_creation_ratio_12h)
            : null,
        ].filter(Boolean) as string[]

        if (cacheEntries.length > 0) {
          segments.push({
            text: `${t('Cache')} ${formatPriceList(cacheEntries, false)}`,
            muted: true,
          })
        }
      }
    } else {
      const userGroupRatio = other.user_group_ratio
      const groupRatio = other.group_ratio
      const isUserGroup =
        userGroupRatio != null &&
        Number.isFinite(userGroupRatio) &&
        userGroupRatio !== -1
      const effectiveRatio = isUserGroup ? userGroupRatio : groupRatio
      const ratioLabel = isUserGroup
        ? t('User Exclusive Ratio')
        : t('Group Ratio')

      if (effectiveRatio != null && Number.isFinite(effectiveRatio)) {
        segments.push({
          text: `${ratioLabel} ${formatRatioCompact(effectiveRatio)}x`,
        })
      }
    }
  }

  if (other.is_system_prompt_overwritten) {
    segments.push({
      text: t('System Prompt Override'),
      danger: true,
    })
  }

  return segments
}

/** 构建个人与管理员共用日志列，按历史日志展示缓存率与计费价格。
 * @param isAdmin 是否展示管理员可见的用户和渠道信息。
 * @param isRoot 是否展示仅根管理员可操作的内容。
 * @param showBillingSource 是否展示计费来源列。
 * @return 共用日志列，保留非零售日志的分组倍率展示。
 */
export function useCommonLogsColumns(
  isAdmin: boolean,
  isRoot: boolean,
  showBillingSource = false
): ColumnDef<UsageLog>[] {
  const { t } = useTranslation()
  const currency = useSystemConfigStore((state) => state.config.currency)
  return useMemo(() => {
    const columns: ColumnDef<UsageLog>[] = [
      {
        accessorKey: 'created_at',
        header: t('Time'),
        cell: ({ row }) => {
          const log = row.original
          const timestamp = row.getValue('created_at') as number
          const config = getLogTypeConfig(log.type, parseLogOther(log.other))

          return (
            <div className='flex min-w-0 flex-col gap-0.5'>
              <span className='truncate font-mono text-xs tabular-nums'>
                {formatTimestampToDate(timestamp)}
              </span>
              <StatusBadge
                label={t(config.label)}
                variant={config.color as StatusBadgeProps['variant']}
                size='sm'
                copyable={false}
                className='-ml-1.5 !text-xs [&_span]:!text-xs'
              />
            </div>
          )
        },
        filterFn: (row, _id, value) => {
          if (!Array.isArray(value) || value.length === 0) return true
          if (value.includes(LOG_TYPE_ALL_VALUE)) return true
          return value.includes(String(row.original.type))
        },
        enableHiding: false,
        size: 160,
      },
    ]

    columns.push({
      accessorKey: 'group',
      header: t('Group'),
      size: 112,
      /**
       * 桌面和手机共用此单元格，只有列表接口能精确查询的分组才可点击。
       * @param row 当前记录，分组优先取日志主字段。
       * @return 分组和结算倍率同排展示、脱敏，不受令牌列显隐影响。
       */
      cell: function GroupCell({ row }) {
        const { sensitiveVisible } = useUsageLogsContext()
        const log = row.original
        if (!isDisplayableLogType(log.type)) return null
        const other = parseLogOther(log.other)
        // 历史备注中的分组不参与接口筛选，也不能用来推断零售日志的分组。
        const legacyGroup = !isRetailLog(other) && other?.group
        const groupRatio = getGroupRatio(other)
        if (!log.group && !legacyGroup && groupRatio == null) {
          return <span className='text-muted-foreground'>—</span>
        }
        if (!sensitiveVisible) return <span>••••</span>
        // 桌面表格已有横向滚动区，让分组列随内容扩宽，不把倍率挤到第二行。
        return (
          <div className='flex min-w-0 items-center gap-1 sm:w-max'>
            {log.group ? (
              <LogMetadataFilter
                field='group'
                other={other}
                value={log.group}
                createdAt={log.created_at}
                visible
                inlineLabel
              />
            ) : (
              <span className='text-muted-foreground truncate text-xs'>
                {legacyGroup || '—'}
              </span>
            )}
            {groupRatio != null && (
              <Badge
                variant='secondary'
                className='h-5 rounded-md px-1.5 py-0 text-[11px] leading-none font-normal tabular-nums'
                title={
                  other?.user_group_ratio === groupRatio
                    ? t('User Exclusive Ratio')
                    : t('Group Ratio')
                }
              >
                ×{groupRatio}
              </Badge>
            )}
          </div>
        )
      },
    })

    if (isAdmin) {
      columns.push(
        {
          id: 'channel',
          header: t('Channel'),
          accessorFn: (row) => row.channel,
          cell: function ChannelCell({ row }) {
            const {
              sensitiveVisible,
              setAffinityTarget,
              setAffinityDialogOpen,
            } = useUsageLogsContext()
            const log = row.original

            if (!isDisplayableLogType(log.type)) return null

            const other = parseLogOther(log.other)
            const affinity = other?.admin_info?.channel_affinity
            const rawUseChannel = other?.admin_info?.use_channel ?? []
            const useChannel = Array.isArray(rawUseChannel)
              ? rawUseChannel.map(String).filter(Boolean)
              : []
            const hasRetryChain = useChannel.length > 1
            const channelChain = hasRetryChain
              ? useChannel.join(' → ')
              : undefined
            const channelDisplay = log.channel_name
              ? `${log.channel_name} #${log.channel}`
              : `#${log.channel}`
            const channelIdDisplay = `#${log.channel}`
            const channelName = sensitiveVisible ? log.channel_name : '••••'
            const multiKeyIndex = other?.admin_info?.multi_key_index
            const showMultiKeyIndex =
              other?.admin_info?.is_multi_key === true &&
              typeof multiKeyIndex === 'number' &&
              Number.isFinite(multiKeyIndex)

            return (
              <TooltipProvider>
                <Tooltip>
                  <TooltipTrigger
                    render={
                      <div className='flex max-w-[160px] flex-col gap-0.5' />
                    }
                  >
                    <div className='relative inline-flex w-fit items-center gap-1'>
                      <StatusBadge
                        label={channelIdDisplay}
                        autoColor={String(log.channel)}
                        copyText={String(log.channel)}
                        size='sm'
                        showDot={false}
                        className='font-mono'
                      />
                      {showMultiKeyIndex && (
                        <StatusBadge
                          label={String(multiKeyIndex)}
                          size='sm'
                          showDot={false}
                          copyable={false}
                          variant='neutral'
                          className='h-5 min-w-5 justify-center rounded-full px-1 font-mono text-xs'
                          aria-label={`${t('Key')} ${multiKeyIndex}`}
                        />
                      )}
                      {hasRetryChain && (
                        <Popover>
                          <PopoverTrigger
                            render={
                              <button
                                type='button'
                                className='text-muted-foreground hover:text-foreground focus-visible:ring-ring inline-flex size-5 shrink-0 items-center justify-center rounded-full transition-colors focus-visible:ring-2 focus-visible:outline-none'
                                aria-label={t('Retry Chain')}
                                onClick={(e) => e.stopPropagation()}
                              />
                            }
                          >
                            <GitBranch
                              className='size-3.5 text-amber-500'
                              aria-hidden='true'
                            />
                          </PopoverTrigger>
                          <PopoverContent
                            side='top'
                            align='start'
                            className='w-64 text-xs'
                          >
                            <div className='flex flex-col gap-1'>
                              <p className='font-medium'>{t('Retry Chain')}</p>
                              <p className='text-muted-foreground font-mono break-all'>
                                {channelChain}
                              </p>
                            </div>
                          </PopoverContent>
                        </Popover>
                      )}
                      {affinity && (
                        <button
                          type='button'
                          className='absolute -top-1 -right-1 leading-none text-amber-500'
                          onClick={(e) => {
                            e.stopPropagation()
                            setAffinityTarget({
                              rule_name: affinity.rule_name || '',
                              using_group:
                                affinity.using_group ||
                                affinity.selected_group ||
                                '',
                              key_hint: affinity.key_hint || '',
                              key_fp: affinity.key_fp || '',
                            })
                            setAffinityDialogOpen(true)
                          }}
                        >
                          <Sparkles className='size-3 fill-current' />
                        </button>
                      )}
                    </div>
                    {log.channel_name && (
                      <span className='text-muted-foreground/70 truncate [font-family:var(--font-body)] !text-xs'>
                        {channelName}
                      </span>
                    )}
                  </TooltipTrigger>
                  <TooltipContent>
                    <div className='space-y-1'>
                      <p>
                        {sensitiveVisible ? channelDisplay : channelIdDisplay}
                      </p>
                      {channelChain && (
                        <p className='text-muted-foreground text-xs'>
                          {t('Chain')}: {channelChain}
                        </p>
                      )}
                      {showMultiKeyIndex && (
                        <p className='text-muted-foreground text-xs'>
                          {t('Key')}: {multiKeyIndex}
                        </p>
                      )}
                      {affinity && (
                        <div className='border-t pt-1 text-xs'>
                          <p className='font-medium'>{t('Channel Affinity')}</p>
                          <p>
                            {t('Rule')}: {affinity.rule_name || '-'}
                          </p>
                          <p>
                            {t('Group')}:{' '}
                            {sensitiveVisible
                              ? affinity.using_group ||
                                affinity.selected_group ||
                                '-'
                              : '••••'}
                          </p>
                        </div>
                      )}
                    </div>
                  </TooltipContent>
                </Tooltip>
              </TooltipProvider>
            )
          },
        },
        {
          id: 'user',
          header: t('User'),
          size: 82,
          accessorFn: (row) => row.display_name,
          /**
           * 管理员可按日志中记录的登录名筛选；头像独立保留按用户 ID 打开资料的入口。
           * @param row 当前行包含历史登录名和仅用于展示的昵称。
           * @return 用户操作；脱敏模式只显示遮罩。
           */
          cell: function UserCell({ row }) {
            const {
              sensitiveVisible,
              setSelectedUserId,
              setUserInfoDialogOpen,
            } = useUsageLogsContext()
            const log = row.original
            if (!log.user_id) return null
            if (!sensitiveVisible) return <span>••••</span>
            const nick = log.display_name?.trim() || t('No nickname')
            // 百分号会被现有查询接口当成通配符，不能用它代表单个账号。
            const canFilter =
              !!log.username.trim() && !log.username.includes('%')
            return (
              <div className='flex min-w-0 items-center gap-1.5'>
                <button
                  type='button'
                  aria-label={`${t('User Information')}: ${nick}`}
                  title={t('User Information')}
                  onClick={(event) => {
                    event.stopPropagation()
                    setSelectedUserId(log.user_id)
                    setUserInfoDialogOpen(true)
                  }}
                >
                  <Avatar className='ring-border/60 size-6 ring-1'>
                    <AvatarFallback
                      className='text-[11px] font-semibold'
                      style={getUserAvatarStyle(nick)}
                    >
                      {getUserAvatarFallback(nick)}
                    </AvatarFallback>
                  </Avatar>
                </button>
                {canFilter ? (
                  <LogFilterValue
                    field='username'
                    value={log.username}
                    createdAt={log.created_at}
                    label={`${t('View usage logs')}: ${nick}`}
                    className='text-sm max-sm:min-h-9 sm:max-w-[100px]'
                  >
                    {nick}
                  </LogFilterValue>
                ) : (
                  <span className='truncate text-sm'>{nick}</span>
                )}
              </div>
            )
          },
        }
      )
    }

    columns.push({
      accessorKey: 'token_name',
      header: t('Token'),
      /** 仅明文状态允许操作，系统令牌即使显示译名也按日志原名查询。 */
      cell: function TokenNameCell({ row }) {
        const { sensitiveVisible } = useUsageLogsContext()
        const log = row.original
        if (!isDisplayableLogType(log.type)) return null

        const tokenName = logTokenName(log, t)

        return (
          <div className='flex max-w-[200px] flex-col gap-0.5'>
            {tokenName && !sensitiveVisible && <span>••••</span>}
            {tokenName && sensitiveVisible && (
              <TooltipProvider delay={300}>
                <Tooltip>
                  <TooltipTrigger render={<div className='max-w-full' />}>
                    <LogBadgeFilter
                      field='token'
                      value={log.token_name}
                      createdAt={log.created_at}
                    >
                      <StatusBadge
                        label={tokenName}
                        icon={KeyRound}
                        copyable={false}
                        size='sm'
                        showDot={false}
                        className='text-foreground h-6 max-w-full gap-1.5 overflow-hidden px-2 py-0.5 [font-family:var(--font-body)]'
                      />
                    </LogBadgeFilter>
                  </TooltipTrigger>
                  {tokenName.length > 16 && (
                    <TooltipContent side='top' className='max-w-xs break-all'>
                      {tokenName}
                    </TooltipContent>
                  )}
                </Tooltip>
              </TooltipProvider>
            )}
          </div>
        )
      },
      size: 122,
    })
    columns.push(
      {
        accessorKey: 'model_name',
        header: t('Model'),
        size: 180,
        /** 传递日志时间，确保从历史请求切换到模型筛选时仍能找到这笔请求。 */
        cell: function ModelCell({ row }) {
          const log = row.original
          if (!isDisplayableLogType(log.type)) return null

          const modelInfo = formatModelName(log)
          const requestPlugins = parseLogOther(log.other)?.request_plugins

          return (
            <div className='flex w-fit flex-col gap-0.5'>
              <ModelBadge
                createdAt={log.created_at}
                modelName={modelInfo.name}
                actualModel={modelInfo.actualModel}
                responseModel={modelInfo.responseModel}
              />
              {requestPlugins?.length ? (
                <RequestPluginLogMarker items={requestPlugins} />
              ) : null}
            </div>
          )
        },
        meta: { mobileTitle: true },
      },
      {
        id: 'reasoning_effort',
        header: t('Reasoning Effort'),
        accessorFn: (log) => {
          const effort = parseLogOther(log.other)?.reasoning_effort
          // 旧日志可能缺字段或保留非字符串值；不能把缺失误报为 none 或 medium。
          return typeof effort === 'string' ? effort.trim() : undefined
        },
        cell: ({ row, getValue }) => {
          if (!isDisplayableLogType(row.original.type)) return null
          const effort = getValue<string | undefined>()
          if (!effort) {
            return (
              <span className='text-muted-foreground'>{t('Not recorded')}</span>
            )
          }
          return (
            <StatusBadge
              label={effort}
              variant={getReasoningEffortVariant(effort)}
              size='sm'
              copyable={false}
              className='max-w-40 font-mono'
            />
          )
        },
        size: 80,
        enableSorting: false,
      },
      {
        accessorKey: 'is_stream',
        header: t('Stream'),
        size: 64,
        cell: ({ row }) => {
          const log = row.original
          if (!isTimingLogType(log.type)) return null

          const useTime = row.getValue('use_time') as number
          const other = parseLogOther(log.other)
          const tokensPerSecond =
            useTime > 0 && log.completion_tokens > 0
              ? log.completion_tokens / useTime
              : null

          return (
            <StreamTpsCell
              isStream={log.is_stream}
              isTask={other?.is_task === true}
              isSyncTask={other?.task_sync === true}
              tokensPerSecond={tokensPerSecond}
              streamStatus={other?.stream_status}
            />
          )
        },
        meta: { label: t('Stream') },
      },
      {
        accessorKey: 'prompt_tokens',
        header: t('Tokens', { context: 'usage' }),
        size: 140,
        cell: ({ row }) => {
          const log = row.original
          if (!isDisplayableLogType(log.type)) return null

          const other = parseLogOther(log.other)

          const promptTokens = log.prompt_tokens || 0
          const completionTokens = log.completion_tokens || 0
          if (
            promptTokens === 0 &&
            completionTokens === 0 &&
            !(
              (other?.cache_tokens ?? 0) > 0 ||
              (other?.cache_creation_tokens ?? 0) > 0 ||
              (other?.cache_creation_tokens_5m ?? 0) > 0 ||
              (other?.cache_creation_tokens_1h ?? 0) > 0
            )
          ) {
            return <span className='text-muted-foreground text-xs'>-</span>
          }

          const cacheHitRate = logCacheHitRate(log, other)
          const cacheReadTokens = other?.cache_tokens || 0
          const cacheWrite5m = other?.cache_creation_tokens_5m || 0
          const cacheWrite1h = other?.cache_creation_tokens_1h || 0
          const hasSplitCache = cacheWrite5m > 0 || cacheWrite1h > 0
          const cacheWriteTokens = hasSplitCache
            ? cacheWrite5m + cacheWrite1h
            : other?.cache_creation_tokens || 0

          return (
            <div className='flex flex-col gap-0.5'>
              <div className='flex items-center gap-1'>
                <span className='font-mono text-xs font-medium tabular-nums'>
                  {promptTokens.toLocaleString()} /{' '}
                  {completionTokens.toLocaleString()}
                </span>
                <LogBreakdown log={log} other={other} kind='tokens' />
              </div>
              {cacheHitRate != null && (
                <span className='text-muted-foreground text-[11px]'>
                  {t('Cache hit rate')} {formatPercent(cacheHitRate)}
                </span>
              )}
              {(cacheReadTokens > 0 || cacheWriteTokens > 0) && (
                <div className='flex items-center gap-1 text-[11px]'>
                  {cacheReadTokens > 0 && (
                    <span className='text-muted-foreground/60'>
                      {t('Cache')}↓ {cacheReadTokens.toLocaleString()}
                    </span>
                  )}
                  {cacheWriteTokens > 0 && (
                    <span className='text-muted-foreground/60'>
                      ↑ {cacheWriteTokens.toLocaleString()}
                    </span>
                  )}
                </div>
              )}
            </div>
          )
        },
      },
      {
        accessorKey: 'quota',
        header: t('Cost'),
        size: 82,
        cell: ({ row }) => {
          const log = row.original
          if (!isDisplayableLogType(log.type)) return null

          const quota = row.getValue('quota') as number
          const other = parseLogOther(log.other)
          return (
            <LogCostDisplay
              log={log}
              quota={quota}
              other={other}
              showBillingSource={showBillingSource}
            />
          )
        },
      },

      {
        accessorKey: 'use_time',
        header: t('Timing'),
        // 列宽会累加为表格最小宽度；为首字和总耗时保留空间，不靠隐藏数字压缩表格。
        size: 116,
        minSize: 110,
        cell: ({ row }) => {
          const log = row.original
          if (!isTimingLogType(log.type)) return null

          const useTime = row.getValue('use_time') as number
          const other = parseLogOther(log.other)

          return (
            <TimingMetricsCell
              // 自动表格布局会压缩列定义的宽度。内容加两侧各 8px 内边距，至少保留 110px。
              className='min-w-[94px]'
              useTimeSec={useTime}
              completionTokens={log.completion_tokens}
              frtMs={other?.frt}
              isStream={log.is_stream}
            />
          )
        },
      },

      {
        accessorKey: 'content',
        header: t('Details'),
        /**
         * 桌面只显示统一的详情箭头；手机卡片有摘要时仍可在底部展示。
         * @param row 当前日志记录；摘要不影响详情按钮是否可用。
         * @return 详情入口、弹窗和符合访问条件的附件入口。
         */
        cell: function DetailsCell({ row }) {
          const { t, i18n } = useTranslation()
          const [dialogOpen, setDialogOpen] = useState(false)
          const log = row.original
          const other = parseLogOther(log.other)

          const pricingData = usePricingData(
            log.type === 2 &&
              other?.is_task === true &&
              other.billing_mode === 'tiered_expr'
          )
          const usageSchema = pluginUsageSchema(
            pricingData.models.find(
              (model) => model.model_name === log.model_name
            ),
            other?.admin_info?.task_plugin?.key
          )
          const segments = buildDetailSegments(
            log,
            other,
            t,
            isAdmin,
            i18n.language,
            usageSchema
          )
          const primary = segments[0]
          const hasMore = segments.length > 1
          let primaryTextClass = 'text-foreground'
          if (primary?.muted) {
            primaryTextClass = 'text-muted-foreground/60'
          } else if (primary?.danger) {
            primaryTextClass = 'text-red-600 dark:text-red-400'
          }
          const emptyPreview = !primary && !log.content
          let detailPreview = null
          if (primary) {
            detailPreview = (
              <span
                className={cn(
                  'truncate leading-snug group-hover:underline',
                  primaryTextClass
                )}
              >
                {primary.text}
                {hasMore && (
                  <span className='text-muted-foreground/40 ml-0.5'>
                    +{segments.length - 1}
                  </span>
                )}
              </span>
            )
          } else if (log.content) {
            detailPreview = (
              <span className='text-muted-foreground truncate group-hover:underline'>
                {renderLogContent(other, t) ?? log.content}
              </span>
            )
          }

          return (
            <>
              <Button
                type='button'
                variant='ghost'
                size='icon'
                data-empty-preview={emptyPreview || undefined}
                aria-label={t('Click to view full details')}
                aria-haspopup='dialog'
                className={cn(
                  'group text-primary hover:bg-primary/10 hover:text-primary rounded-md',
                  !emptyPreview &&
                    'max-sm:h-auto max-sm:min-h-8 max-sm:w-full max-sm:justify-between max-sm:px-0 max-sm:text-left'
                )}
                onClick={() => setDialogOpen(true)}
                title={t('Click to view full details')}
              >
                {/* 桌面窄列不再显示会被截断的摘要；手机有空间时保留最多两行。 */}
                {detailPreview && (
                  <span className='line-clamp-2 min-w-0 [overflow-wrap:anywhere] whitespace-normal sm:hidden'>
                    {detailPreview}
                  </span>
                )}
                <ChevronRight aria-hidden='true' className='size-4' />
              </Button>
              <DetailsDialog
                log={log}
                isAdmin={isAdmin}
                isRoot={isRoot}
                open={dialogOpen}
                onOpenChange={setDialogOpen}
              />
              <StudioLogArtifact key={log.request_id} log={log} />
            </>
          )
        },
        size: 56,
        maxSize: 200,
      }
    )

    return columns
    // Log formatters read currency settings from the store.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [t, isAdmin, isRoot, showBillingSource, currency])
}
