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
import { flexRender, type Cell } from '@tanstack/react-table'
import { Eye, KeyRound } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { Dialog } from '@/components/dialog'
import { StatusBadge, type StatusVariant } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import dayjs from '@/lib/dayjs'
import {
  formatUsageLogQuota,
  formatTimestampToDate,
  formatPercent,
} from '@/lib/format'

import type { UsageLog } from '../data/schema'
import { formatModelName, logTokenName, parseLogOther } from '../lib/format'
import { logCacheHitRate, recordedSettlement } from '../lib/log-billing'
import {
  getLogTypeConfig,
  isDisplayableLogType,
  isTimingLogType,
} from '../lib/utils'
import { LogBreakdown } from './log-breakdown'
import { LogBadgeFilter } from './log-filter-value'
import { ModelBadge, ResponseModelDetails } from './model-badge'
import { StreamTpsCell, TimingMetricsCell } from './timing-metrics-cell'
import { useUsageLogsContext } from './usage-logs-provider'

type FieldName = 'model' | 'cost' | 'channel' | 'token' | 'time'
type LogField = {
  label: string
  value: string
  visible: boolean
  sensitive?: boolean
}

/**
 * 手机端点击令牌或模型直接筛选，独立图标保留触屏查看完整内容的入口。
 * 分组和倍率复用桌面分组列，避免令牌行重复显示或使用另一套倍率规则。
 * @param props Recorded log and visible cells control the fields available on mobile.
 * @return Mobile log summary with cache rate and applicable group metadata.
 */
export function CommonLogMobileCard<TData>(props: {
  log: UsageLog
  cells: Map<string, Cell<TData, unknown>>
}) {
  const { t } = useTranslation()
  const context = useUsageLogsContext()
  const [selectedField, setSelectedField] = useState<FieldName | null>(null)
  const log = props.log
  const userCell = log.user_id ? props.cells.get('user') : undefined
  const other = parseLogOther(log.other)
  const displayable = isDisplayableLogType(log.type)
  const timing = isTimingLogType(log.type)
  const model = formatModelName(log)
  const config = getLogTypeConfig(log.type, other)
  const cacheHitRate = logCacheHitRate(log, other)
  const groupCell = displayable ? props.cells.get('group') : undefined
  const fields: Record<FieldName, LogField> = {
    model: {
      label: t('Model'),
      value: model.name,
      visible: displayable && props.cells.has('model_name') && !!model.name,
    },
    cost: {
      label: t('Cost'),
      value: recordedSettlement(other) ?? formatUsageLogQuota(log.quota),
      visible: displayable && props.cells.has('quota'),
    },
    time: {
      label: t('Time'),
      value: formatTimestampToDate(log.created_at),
      visible: props.cells.has('created_at'),
    },
    channel: {
      label: t('Channel'),
      value: [log.channel_name, `#${log.channel}`].filter(Boolean).join(' '),
      visible: displayable && props.cells.has('channel'),
      sensitive: true,
    },
    token: {
      label: t('Token'),
      value: logTokenName(log, t),
      visible: displayable && props.cells.has('token_name') && !!log.token_name,
      sensitive: true,
    },
  }
  const selected = selectedField ? fields[selectedField] : undefined
  const activeField =
    selected?.visible && (!selected.sensitive || context.sensitiveVisible)
      ? selected
      : undefined
  const metadata: FieldName[] = ['channel', 'token']
  const visibleMetadata = metadata.filter((id) => fields[id].visible)
  const costCell = props.cells.get('quota')
  const contentCell = props.cells.get('content')
  const channelCell = props.cells.get('channel')
  const reasoningEffortCell = props.cells.get('reasoning_effort')
  const cacheRead = other?.cache_tokens || 0
  const cacheWrite =
    (other?.cache_creation_tokens_5m || 0) +
      (other?.cache_creation_tokens_1h || 0) ||
    other?.cache_creation_tokens ||
    0
  const showTokens =
    displayable &&
    props.cells.has('prompt_tokens') &&
    (log.prompt_tokens > 0 ||
      log.completion_tokens > 0 ||
      cacheRead > 0 ||
      cacheWrite > 0)

  return (
    <div className='relative flex min-w-0 flex-col gap-2 text-sm leading-5 has-[[data-empty-preview=true]]:[&>[data-slot=log-heading]]:pe-9'>
      <div
        data-slot='log-heading'
        className='flex min-h-8 min-w-0 flex-wrap items-center gap-x-2 gap-y-1'
      >
        {fields.model.visible && (
          <div className='min-w-0 flex-[1_1_7rem]'>
            <ModelBadge
              createdAt={log.created_at}
              modelName={model.name}
              actualModel={model.actualModel}
              responseModel={model.responseModel}
              wrapText
              onInspect={() => setSelectedField('model')}
            />
          </div>
        )}
        {fields.cost.visible && costCell && (
          <div className='ml-auto max-w-full min-w-0 self-center [overflow-wrap:anywhere] [&_.inline-flex]:h-auto [&_.inline-flex]:min-h-6 [&_.inline-flex]:max-w-full [&_.inline-flex]:flex-wrap'>
            {flexRender(costCell.column.columnDef.cell, costCell.getContext())}
          </div>
        )}
      </div>
      {displayable &&
        reasoningEffortCell &&
        typeof other?.reasoning_effort === 'string' &&
        other.reasoning_effort.trim() && (
          <div className='flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1'>
            <span className='text-muted-foreground text-xs'>
              {t('Reasoning Effort')}
            </span>
            {flexRender(
              reasoningEffortCell.column.columnDef.cell,
              reasoningEffortCell.getContext()
            )}
          </div>
        )}
      <div
        className='grid min-w-0 grid-cols-2 items-stretch gap-x-3'
        data-slot='log-time-and-timing'
      >
        {fields.time.visible && (
          <div className='flex min-w-0 flex-col items-start justify-between gap-1'>
            <StatusBadge
              label={t(config.label)}
              variant={config.color as StatusVariant}
              copyable={false}
              showDot
              className='h-5 px-0 text-xs'
            />
            <Button
              variant='ghost'
              aria-label={`${t('Time')}: ${fields.time.value}`}
              aria-haspopup='dialog'
              onClick={() => setSelectedField('time')}
              className='text-muted-foreground h-auto min-h-6 px-0 py-0 text-xs font-normal whitespace-normal tabular-nums'
            >
              {dayjs.unix(log.created_at).format('MM-DD HH:mm:ss')}
            </Button>
          </div>
        )}
        {timing &&
          (props.cells.has('use_time') || props.cells.has('is_stream')) && (
            <div className='col-start-2 flex min-w-0 flex-col items-end gap-1 [overflow-wrap:anywhere]'>
              {props.cells.has('is_stream') && (
                <StreamTpsCell
                  compact
                  className='min-h-5 max-w-full min-w-0 justify-end'
                  isStream={log.is_stream}
                  isTask={other?.is_task === true}
                  isSyncTask={other?.task_sync === true}
                  tokensPerSecond={
                    log.use_time > 0 && log.completion_tokens > 0
                      ? log.completion_tokens / log.use_time
                      : null
                  }
                  streamStatus={other?.stream_status}
                />
              )}
              {props.cells.has('use_time') && (
                <TimingMetricsCell
                  useTimeSec={log.use_time}
                  completionTokens={log.completion_tokens}
                  frtMs={other?.frt}
                  isStream={log.is_stream}
                  indicator='dot'
                  compact
                  className='min-h-6 max-w-full min-w-0 items-center justify-end [&>div]:justify-end'
                />
              )}
            </div>
          )}
      </div>
      {(userCell || groupCell) && (
        <div
          data-slot='log-identity'
          className='flex min-w-0 flex-wrap items-center gap-x-3 gap-y-0.5'
        >
          {/* Give each filter its natural width. A long name moves to the next line
              instead of losing all its space to the logo and multiplier in a half-width cell. */}
          {groupCell && (
            <div className='max-w-full min-w-0'>
              {flexRender(
                groupCell.column.columnDef.cell,
                groupCell.getContext()
              )}
            </div>
          )}
          {userCell &&
            flexRender(userCell.column.columnDef.cell, userCell.getContext())}
        </div>
      )}
      {visibleMetadata.length > 0 && (
        <div className='flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1'>
          {visibleMetadata.map((id) => {
            const field = fields[id]
            let fieldContent = <span className='min-w-0 py-1.5'>••••</span>
            // 脱敏时不能把令牌名传入按钮的标题或无障碍标签。
            if (context.sensitiveVisible) {
              const inspect = (
                <Button
                  variant='ghost'
                  aria-label={`${field.label}: ${field.value}`}
                  aria-haspopup='dialog'
                  onClick={() => setSelectedField(id)}
                  className='text-foreground h-auto min-h-8 min-w-0 shrink justify-start px-0 py-1 text-left text-sm font-normal'
                >
                  {id === 'token' ? (
                    <Eye className='text-muted-foreground mx-2 size-4' />
                  ) : (
                    <span className='truncate'>{field.value}</span>
                  )}
                </Button>
              )
              fieldContent =
                id === 'token' ? (
                  <LogBadgeFilter
                    field='token'
                    value={log.token_name}
                    createdAt={log.created_at}
                    action={inspect}
                  >
                    <StatusBadge
                      label={field.value}
                      copyable={false}
                      icon={KeyRound}
                      className='text-foreground max-w-full px-1.5 py-0.5 text-sm'
                    />
                  </LogBadgeFilter>
                ) : (
                  inspect
                )
            }
            return (
              <div
                key={id}
                className='flex max-w-full min-w-0 items-center gap-1.5'
              >
                <span className='text-muted-foreground max-w-[40%] shrink-0 text-xs [overflow-wrap:anywhere]'>
                  {field.label}
                </span>
                {fieldContent}
              </div>
            )
          })}
        </div>
      )}
      {showTokens && (
        <div className='text-muted-foreground flex flex-wrap gap-x-3 gap-y-1 text-xs [overflow-wrap:anywhere]'>
          <span>
            {t('Input')}{' '}
            <span className='text-foreground tabular-nums'>
              {log.prompt_tokens.toLocaleString()}
            </span>
          </span>
          <span>
            {t('Output')}{' '}
            <span className='text-foreground tabular-nums'>
              {log.completion_tokens.toLocaleString()}
            </span>
          </span>
          <LogBreakdown log={log} other={other} kind='tokens' />
          {cacheHitRate != null && (
            <span>
              {t('Cache hit rate')} {formatPercent(cacheHitRate)}
            </span>
          )}
          {cacheRead > 0 && (
            <span>
              {t('Cache')} ↓ {cacheRead.toLocaleString()}
            </span>
          )}
          {cacheWrite > 0 && (
            <span>
              {t('Cache')} ↑ {cacheWrite.toLocaleString()}
            </span>
          )}
        </div>
      )}
      {/* 仅收起没有摘要的底栏，仍由原按钮打开详情，避免整卡点击抢走快捷筛选。 */}
      {contentCell && (
        <div className='min-w-0 border-t pt-2 has-[[data-empty-preview]]:contents [&_[data-empty-preview]]:absolute [&_[data-empty-preview]]:end-0 [&_[data-empty-preview]]:top-0'>
          {flexRender(
            contentCell.column.columnDef.cell,
            contentCell.getContext()
          )}
        </div>
      )}
      <Dialog
        open={!!activeField}
        onOpenChange={(open) => {
          if (!open) setSelectedField(null)
        }}
        title={activeField?.label ?? t('Details')}
        contentClassName='max-sm:top-auto max-sm:bottom-0 max-sm:max-h-[85dvh] max-sm:max-w-full max-sm:translate-y-0 max-sm:rounded-b-none max-sm:rounded-t-2xl max-sm:pb-[max(1rem,env(safe-area-inset-bottom))] [&_[data-slot=dialog-close]]:size-11'
        footer={
          activeField && (
            <CopyButton
              value={activeField.value}
              variant='default'
              size='default'
              className='min-h-11 w-full'
            >
              {t('Copy')}
            </CopyButton>
          )
        }
      >
        {activeField && (
          <div className='space-y-4'>
            <p className='bg-muted rounded-lg p-4 text-base [overflow-wrap:anywhere] whitespace-pre-wrap'>
              {activeField.value}
            </p>
            {selectedField === 'model' && model.responseModel && (
              <ResponseModelDetails observation={model.responseModel} />
            )}
            {selectedField === 'model' &&
              !model.responseModel &&
              model.actualModel && (
                <div className='space-y-2'>
                  <p className='text-muted-foreground'>{t('Actual Model')}</p>
                  <p className='text-base [overflow-wrap:anywhere]'>
                    {model.actualModel}
                  </p>
                  <CopyButton value={model.actualModel} />
                </div>
              )}
            {selectedField === 'channel' && channelCell && (
              <div>
                {flexRender(
                  channelCell.column.columnDef.cell,
                  channelCell.getContext()
                )}
              </div>
            )}
          </div>
        )}
      </Dialog>
    </div>
  )
}
