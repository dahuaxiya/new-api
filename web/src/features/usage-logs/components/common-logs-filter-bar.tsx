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
import { useQueryClient, useIsFetching, useQuery } from '@tanstack/react-query'
import { useNavigate, getRouteApi } from '@tanstack/react-router'
import type { Table } from '@tanstack/react-table'
import { Eye, EyeOff, ListFilter, X } from 'lucide-react'
import { useState, useCallback, useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { groupSaleFactor } from '@/features/channels/retail-pricing-api'
import { getGroups } from '@/features/users/api'
import { useMediaQuery } from '@/hooks'
import { getUserModels, getUserGroups } from '@/lib/api'
import { formatTimestampToDate } from '@/lib/format'
import { requireServerSuccess } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { LOG_TYPE_ALL_VALUE, LOG_TYPE_FILTERS } from '../constants'
import type { UsageLog } from '../data/schema'
import { buildSearchParams } from '../lib/filter'
import { commonLogTimeRange, getDefaultTimeRange } from '../lib/utils'
import type { CommonLogFilters } from '../types'
import { UsageCostLabel } from '../usage-cost-table'
import {
  CommonLogDirectoryFilters,
  type LogDirectoryChoice,
} from './common-log-directory-filters'
import { CommonLogsStats } from './common-logs-stats'
import { CompactDateTimeRangePicker } from './compact-date-time-range-picker'
import { ExportLogsDialog } from './dialogs/export-logs-dialog'
import { LogsFilterCombobox } from './logs-filter-combobox'
import { LogsFilterField, LogsFilterToolbar } from './logs-filter-toolbar'
import { RetailLogGroup, useRetailLogCatalog } from './retail-log-group'
import { useLogsViewScope, useUsageLogsContext } from './usage-logs-provider'

const route = getRouteApi('/_authenticated/usage-logs/$section')

type LogTypeValue = (typeof LOG_TYPE_FILTERS)[number]['value']
const logTypeValueSet = new Set<string>(
  LOG_TYPE_FILTERS.map((type) => type.value)
)

type CommonLogDraft = {
  sourceKey: string
  filters: CommonLogFilters
  logType: LogTypeValue
}

function isLogTypeValue(value: string): value is LogTypeValue {
  return logTypeValueSet.has(value)
}

function getLogTypeValue(value: unknown): LogTypeValue {
  return Array.isArray(value) &&
    value.length === 1 &&
    typeof value[0] === 'string' &&
    isLogTypeValue(value[0])
    ? value[0]
    : LOG_TYPE_ALL_VALUE
}

function buildSearchSourceKey(values: {
  startTime?: unknown
  endTime?: unknown
  channel?: unknown
  model?: unknown
  token?: unknown
  group?: unknown
  username?: unknown
  sessionId?: unknown
  requestId?: unknown
  upstreamRequestId?: unknown
  type?: unknown
}) {
  return [
    values.startTime,
    values.endTime,
    values.channel,
    values.model,
    values.token,
    values.group,
    values.username,
    values.sessionId,
    values.requestId,
    values.upstreamRequestId,
    Array.isArray(values.type) ? values.type.join(',') : values.type,
  ]
    .map((value) => String(value ?? ''))
    .join('\u001f')
}

interface CommonLogsFilterBarProps<TData> {
  table: Table<TData>
}

/** 在草稿中组合多个条件，选择候选不立即重查日志。
 * @param props 当前页日志同时提供历史名称和请求标识，不为下拉扫描全量日志。
 * @return 桌面工具栏和移动抽屉共用的筛选控件。
 */
export function CommonLogsFilterBar<TData>(
  props: CommonLogsFilterBarProps<TData>
) {
  const { t } = useTranslation()
  const isMobile = useMediaQuery('(max-width: 640px)')
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const searchParams = route.useSearch()
  const { isAdminView: isAdmin } = useLogsViewScope()
  const viewer = useAuthStore((state) => state.auth.user?.id)
  const identity = useAuthStore(
    (state) => `${state.auth.user?.id}:${state.auth.session?.sid}:${isAdmin}`
  )
  const { retail, catalog } = useRetailLogCatalog()
  const { sensitiveVisible, setSensitiveVisible } = useUsageLogsContext()
  const fetchingLogs = useIsFetching({ queryKey: ['logs'] })
  const { data: adminGroups, isFetching: loadingAdminGroups } = useQuery({
    queryKey: ['groups'],
    queryFn: async () => requireServerSuccess(await getGroups()),
    enabled: isAdmin && !retail,
  })
  const { data: userGroups, isFetching: loadingUserGroups } = useQuery({
    queryKey: ['user-groups'],
    queryFn: async () => requireServerSuccess(await getUserGroups()),
    enabled: !isAdmin && !retail,
  })
  const { data: models, isFetching: loadingModels } = useQuery({
    queryKey: ['usage-log-model-options'],
    queryFn: async () => requireServerSuccess(await getUserModels()),
    staleTime: 60_000,
  })
  // Include models on the current page so retired models can still be chosen from historical logs.
  const modelRows = props.table.getCoreRowModel().rows
  const logs = useMemo(
    () => modelRows.map((row) => row.original as Partial<UsageLog>),
    [modelRows]
  )
  const modelOptions = useMemo(() => {
    const modelNames = logs
      .map((log) => log.model_name)
      .filter(
        (name): name is string => typeof name === 'string' && name.length > 0
      )
    return [
      ...new Set([
        ...modelNames.sort(),
        ...(Array.isArray(models?.data) ? [...models.data].sort() : []),
      ]),
    ]
  }, [models, logs])
  const groupOptions = useMemo(() => {
    if (retail) {
      // The catalog lists available choices; receipts also cover withdrawn groups.
      const historical = logs
        .map((log) => log.group)
        .filter((name): name is string => !!name)
      return [
        ...new Set([
          ...historical,
          ...(catalog.data?.products ?? []).map((product) => product.name),
        ]),
      ].sort()
    }
    const groups = isAdmin
      ? (adminGroups?.data ?? [])
      : Object.keys(userGroups?.data ?? {})
    return groups.filter((group) => group !== 'auto').sort()
  }, [retail, catalog.data, logs, isAdmin, adminGroups, userGroups])

  const searchState = useMemo<CommonLogDraft>(() => {
    const sourceValues = {
      startTime: searchParams.startTime,
      endTime: searchParams.endTime,
      channel: searchParams.channel,
      model: searchParams.model,
      token: searchParams.token,
      group: searchParams.group,
      username: searchParams.username,
      sessionId: searchParams.sessionId,
      requestId: searchParams.requestId,
      upstreamRequestId: searchParams.upstreamRequestId,
      type: searchParams.type,
    }
    const { start, end } = commonLogTimeRange(sourceValues)
    const filters: CommonLogFilters = {
      startTime: start,
      endTime: end,
      channel: isAdmin ? searchParams.channel || undefined : undefined,
      model: searchParams.model || undefined,
      token: searchParams.token || undefined,
      group: searchParams.group || undefined,
      username: isAdmin ? searchParams.username || undefined : undefined,
      sessionId: searchParams.sessionId || undefined,
      requestId: searchParams.requestId || undefined,
      upstreamRequestId: searchParams.upstreamRequestId || undefined,
    }
    return {
      sourceKey: identity + buildSearchSourceKey(sourceValues),
      filters,
      logType: getLogTypeValue(searchParams.type),
    }
  }, [
    identity,
    isAdmin,
    searchParams.startTime,
    searchParams.endTime,
    searchParams.channel,
    searchParams.model,
    searchParams.token,
    searchParams.group,
    searchParams.username,
    searchParams.sessionId,
    searchParams.requestId,
    searchParams.upstreamRequestId,
    searchParams.type,
  ])
  const [drawerOpen, setDrawerOpen] = useState(false)
  // 收起高级条件或关闭移动抽屉会卸载输入框；保留本次会话的显示名，不把昵称写入 URL。
  const [selection, setSelection] = useState<{
    identity: string
    username?: LogDirectoryChoice
    channel?: LogDirectoryChoice
  }>({ identity })
  const selected = selection.identity === identity ? selection : { identity }
  const [draft, setDraft] = useState<CommonLogDraft>(() => searchState)
  const activeDraft =
    draft.sourceKey === searchState.sourceKey ? draft : searchState
  const filters = activeDraft.filters
  const logType = activeDraft.logType
  // 非数字渠道名会被日志 API 转为 0（不限渠道），必须先选中候选或输入合法编号。
  const invalidChannel = Boolean(
    filters.channel &&
    (!/^[1-9]\d*$/.test(filters.channel) ||
      !Number.isSafeInteger(Number(filters.channel)))
  )

  const handleChange = useCallback(
    (field: keyof CommonLogFilters, value: Date | string | undefined) => {
      setDraft((current) => {
        const base =
          current.sourceKey === searchState.sourceKey ? current : searchState
        return {
          sourceKey: searchState.sourceKey,
          filters: { ...base.filters, [field]: value },
          logType: base.logType,
        }
      })
    },
    [searchState]
  )

  const handleApply = useCallback(
    (nextFilters: CommonLogFilters = filters) => {
      if (invalidChannel) return
      setDrawerOpen(false)
      const filterParams = buildSearchParams(nextFilters, 'common')
      navigate({
        to: '/usage-logs/$section',
        params: { section: 'common' },
        search: {
          ...filterParams,
          type: [logType],
          page: 1,
        },
      })
      queryClient.invalidateQueries({ queryKey: ['logs'] })
      queryClient.invalidateQueries({ queryKey: ['usage-logs-stats'] })
    },
    [filters, invalidChannel, logType, navigate, queryClient]
  )

  const handleReset = useCallback(() => {
    setSelection({ identity })
    const { start, end } = getDefaultTimeRange()
    const resetFilters: CommonLogFilters = { startTime: start, endTime: end }
    const resetSearch = {
      type: [LOG_TYPE_ALL_VALUE],
      startTime: start.getTime(),
      endTime: end.getTime(),
    }
    setDraft({
      sourceKey: identity + buildSearchSourceKey(resetSearch),
      filters: resetFilters,
      logType: LOG_TYPE_ALL_VALUE,
    })

    navigate({
      to: '/usage-logs/$section',
      params: { section: 'common' },
      search: {
        page: 1,
        ...resetSearch,
      },
    })
    queryClient.invalidateQueries({ queryKey: ['logs'] })
    queryClient.invalidateQueries({ queryKey: ['usage-logs-stats'] })
  }, [identity, navigate, queryClient])

  const hasExpandedFilters =
    !!filters.token ||
    !!filters.username ||
    !!filters.channel ||
    !!filters.requestId ||
    !!filters.upstreamRequestId

  const hasTypeFilter = logType !== LOG_TYPE_ALL_VALUE
  const hasAdditionalFilters =
    !!filters.model ||
    !!filters.group ||
    !!filters.sessionId ||
    hasTypeFilter ||
    hasExpandedFilters

  const expandedFilterCount = [
    filters.token,
    isAdmin ? filters.username : undefined,
    isAdmin ? filters.channel : undefined,
    filters.requestId,
    filters.upstreamRequestId,
  ].filter(Boolean).length
  const logTypeItems = useMemo(
    () =>
      LOG_TYPE_FILTERS.map((type) => ({
        value: type.value,
        label: t(type.label),
        deprecated: type.deprecated,
      })),
    [t]
  )
  const selectedLogType = logTypeItems.find((type) => type.value === logType)
  const deprecatedTypeDescription = t(
    'Only used to find historical logs. New records are available in Audit Logs.'
  )

  const statsBar = <CommonLogsStats />
  const sensitiveToggle = (
    <Tooltip>
      <TooltipTrigger
        render={
          <Button
            variant='ghost'
            size='icon'
            onClick={() => setSensitiveVisible(!sensitiveVisible)}
            aria-label={sensitiveVisible ? t('Hide') : t('Show')}
            className='text-muted-foreground hover:text-foreground size-7 max-sm:size-11'
          />
        }
      >
        {sensitiveVisible ? <Eye /> : <EyeOff />}
      </TooltipTrigger>
      <TooltipContent>
        {sensitiveVisible ? t('Hide') : t('Show')}
      </TooltipContent>
    </Tooltip>
  )

  const dateRangeFilter = (
    <LogsFilterField wide>
      <CompactDateTimeRangePicker
        compactDesktop={retail}
        start={filters.startTime}
        end={filters.endTime}
        onChange={({ start, end }) => {
          handleChange('startTime', start)
          handleChange('endTime', end)
          if (isMobile) {
            handleApply({ ...filters, startTime: start, endTime: end })
          }
        }}
      />
    </LogsFilterField>
  )
  const modelFilter = (
    <LogsFilterField>
      <LogsFilterCombobox
        options={modelOptions}
        renderOption={(name) => <UsageCostLabel field='model' name={name} />}
        label={t('Model Name')}
        emptyText={t(
          'No model found. Enter a model name to search historical logs.'
        )}
        value={filters.model ?? ''}
        loading={loadingModels}
        onChange={(value) => handleChange('model', value)}
        onSearch={(model) => handleApply({ ...filters, model })}
      />
    </LogsFilterField>
  )
  const loadingGroups = isAdmin ? loadingAdminGroups : loadingUserGroups
  const groupFilter = (
    <LogsFilterField>
      <LogsFilterCombobox
        options={groupOptions}
        renderOption={
          retail
            ? (name) => {
                const product = catalog.data?.products.find(
                  (entry) => entry.name === name
                )
                return (
                  <RetailLogGroup
                    name={name}
                    product={product}
                    factor={
                      product?.models?.length
                        ? groupSaleFactor(product)
                        : undefined
                    }
                  />
                )
              }
            : undefined
        }
        label={t('Group')}
        emptyText={t('No group found.')}
        value={filters.group ?? ''}
        loading={retail ? catalog.isFetching : loadingGroups}
        masked={!sensitiveVisible}
        onChange={(value) => handleChange('group', value)}
        onSearch={(group) => handleApply({ ...filters, group })}
      />
    </LogsFilterField>
  )
  const typeFilter = (
    <LogsFilterField>
      <Select
        items={logTypeItems}
        value={logType}
        onValueChange={(value) => {
          const nextLogType =
            value !== null && isLogTypeValue(value) ? value : LOG_TYPE_ALL_VALUE
          setDraft((current) => {
            const base =
              current.sourceKey === searchState.sourceKey
                ? current
                : searchState
            return {
              sourceKey: searchState.sourceKey,
              filters: base.filters,
              logType: nextLogType,
            }
          })
        }}
      >
        <SelectTrigger
          aria-label={t('Type')}
          aria-description={
            selectedLogType?.deprecated ? deprecatedTypeDescription : undefined
          }
        >
          <SelectValue className='min-w-0'>
            <span className='truncate'>
              {selectedLogType?.label ?? t('All Types')}
            </span>
            {selectedLogType?.deprecated && (
              <Badge
                variant='secondary'
                className='h-4 px-1.5 text-[10px] font-normal'
                title={deprecatedTypeDescription}
              >
                {t('Deprecated')}
              </Badge>
            )}
          </SelectValue>
        </SelectTrigger>
        <SelectContent
          alignItemWithTrigger={false}
          className='max-w-[calc(100vw-2rem)] min-w-52'
        >
          <SelectGroup>
            {LOG_TYPE_FILTERS.map((type) => (
              <SelectItem
                key={type.value}
                value={type.value}
                className='[&_[data-slot=select-item-text]]:items-center'
                aria-description={
                  type.deprecated ? deprecatedTypeDescription : undefined
                }
              >
                {t(type.label)}
                {type.deprecated && (
                  <Badge
                    variant='secondary'
                    className='h-4 px-1.5 text-[10px] font-normal'
                    title={deprecatedTypeDescription}
                  >
                    {t('Deprecated')}
                  </Badge>
                )}
              </SelectItem>
            ))}
          </SelectGroup>
        </SelectContent>
      </Select>
    </LogsFilterField>
  )
  /** 同一会话只展示一次，附带时间和模型，便于不用背 ID 也能辨认请求。 */
  function idFilter(field: 'sessionId' | 'requestId' | 'upstreamRequestId') {
    const [column, label] = (
      {
        sessionId: ['session_id', t('Session ID')],
        requestId: ['request_id', t('Request ID')],
        upstreamRequestId: ['upstream_request_id', t('Upstream Request ID')],
      } as const
    )[field]
    const entries = new Map<string, Partial<UsageLog>>()
    for (const log of logs) {
      const value = log[column]
      if (typeof value === 'string' && value && !entries.has(value)) {
        entries.set(value, log)
      }
    }
    return (
      <LogsFilterField>
        <LogsFilterCombobox
          label={label}
          value={filters[field] ?? ''}
          masked={!sensitiveVisible}
          options={[...entries.keys()]}
          emptyText={t('No suggestions. You can still type a value.')}
          renderOption={(value) => {
            const log = entries.get(value)
            return (
              <span className='grid min-w-0 gap-0.5'>
                <span className='text-muted-foreground truncate text-xs'>
                  {log?.created_at && formatTimestampToDate(log.created_at)}{' '}
                  {log?.model_name}
                </span>
                <span className='font-mono text-xs [overflow-wrap:anywhere]'>
                  {value}
                </span>
              </span>
            )
          }}
          onChange={(value) => handleChange(field, value)}
          onSearch={(value) => handleApply({ ...filters, [field]: value })}
        />
      </LogsFilterField>
    )
  }
  const sessionFilter = idFilter('sessionId')
  const advancedFilters = (
    <>
      <CommonLogDirectoryFilters
        key={identity}
        identity={identity}
        viewer={viewer}
        selected={selected}
        admin={isAdmin}
        masked={!sensitiveVisible}
        logs={logs}
        filters={filters}
        invalidChannel={invalidChannel}
        onChange={(field, value, choice) => {
          if (field !== 'token') setSelection({ ...selected, [field]: choice })
          handleChange(field, value)
        }}
        onSearch={() => handleApply()}
      />
      {idFilter('requestId')}
      {idFilter('upstreamRequestId')}
    </>
  )

  const appliedFilters = (
    [
      'model',
      'username',
      'group',
      'sessionId',
      'token',
      'channel',
      'requestId',
      'upstreamRequestId',
    ] as const
  ).map((field) => {
    const value = searchParams[field]
    if (!value || (!isAdmin && (field === 'username' || field === 'channel'))) {
      return null
    }
    const choice =
      field === 'username' || field === 'channel' ? selected[field] : undefined
    const name = choice?.value === value ? choice.label : value
    const displayValue = sensitiveVisible || field === 'model' ? name : '••••'
    const label = {
      model: t('Model Name'),
      username: t('Username'),
      group: t('Group'),
      sessionId: t('Session ID'),
      token: t('Token Name'),
      channel: t('Channel ID'),
      requestId: t('Request ID'),
      upstreamRequestId: t('Upstream Request ID'),
    }[field]
    return (
      <Button
        key={field}
        type='button'
        variant='outline'
        size='sm'
        className='border-primary/40 bg-primary/8 text-primary hover:border-primary/60 hover:bg-primary/15 hover:text-primary group h-auto min-h-7 max-w-full gap-1.5 rounded-full py-1 ps-2.5 pe-1.5 text-xs max-sm:min-h-8'
        title={`${t('Clear')}: ${label}: ${displayValue}`}
        aria-label={`${t('Clear')}: ${label}`}
        onClick={() => {
          void navigate({
            from: '/usage-logs/$section',
            search: (previous) => ({
              ...previous,
              page: 1,
              [field]: undefined,
            }),
          })
        }}
      >
        <span className='text-muted-foreground font-normal'>{label}</span>
        <span
          className={
            field === 'sessionId'
              ? 'max-w-48 truncate font-mono'
              : 'max-w-48 truncate font-medium'
          }
        >
          {displayValue}
        </span>
        <X aria-hidden='true' className='size-3' />
      </Button>
    )
  })

  return (
    <>
      <LogsFilterToolbar
        table={props.table}
        inlineActions={retail}
        defaultAdvancedOpen={!retail}
        searchDisabled={invalidChannel}
        compactMobile
        mobileDrawer={{ open: drawerOpen, onOpenChange: setDrawerOpen }}
        stats={isMobile ? statsBar : undefined}
        actionStart={sensitiveToggle}
        actionEnd={<ExportLogsDialog />}
        primaryFilters={
          <>
            {dateRangeFilter}
            {modelFilter}
            {groupFilter}
            {typeFilter}
            {sessionFilter}
          </>
        }
        advancedFilters={advancedFilters}
        mobilePinnedFilters={dateRangeFilter}
        mobileFilters={
          <>
            {modelFilter}
            {groupFilter}
            {typeFilter}
            {sessionFilter}
            {advancedFilters}
          </>
        }
        mobileFilterCount={
          [
            filters.model,
            filters.group,
            filters.sessionId,
            hasTypeFilter,
          ].filter(Boolean).length + expandedFilterCount
        }
        hasAdvancedActiveFilters={hasExpandedFilters}
        advancedFilterCount={expandedFilterCount}
        hasActiveFilters={hasAdditionalFilters}
        onSearch={() => handleApply()}
        searchLoading={fetchingLogs > 0}
        onReset={handleReset}
      />
      {/* 汇总和标签反映已提交的查询，不与上方尚未提交的输入混在一起。 */}
      <div className='flex flex-wrap items-center justify-between gap-x-4 gap-y-2 empty:hidden'>
        {appliedFilters.some(Boolean) && (
          <div
            role='group'
            aria-label={t('Filters')}
            className='flex min-w-0 flex-wrap items-center gap-1.5'
          >
            <ListFilter className='text-primary size-4' aria-hidden='true' />
            {appliedFilters}
          </div>
        )}
        {!isMobile && !retail && statsBar}
      </div>
    </>
  )
}
